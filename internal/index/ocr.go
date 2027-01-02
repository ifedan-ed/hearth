package index

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
)

// Text recognition (docs/copilot-v2.md, step S2b; Maintainer, 2026-11-27:
// "OCR in background slowly, unless requested in the PDF area").
//
// A text whose file had too little to read (a scan, a picture) is marked
// ocr_wanted by indexDoc. Recognition reads it a page a job in a lane of
// its own, "ocr", one job at a time across instances:
//
//   - The backlog (the sweep, the backfill's finds) is PriorityBulk, so
//     the lane holds it back while the server is busy (memory at 80 %,
//     processors at 90 %, as loadwait) and to the admin's pages a minute,
//     more in the night window. A file a person just saved goes in at
//     PriorityNormal and one they are waiting for (attached to a question)
//     at PriorityInteractive: the lane runs those first, under load too,
//     so a new scan is read within a minute however long the backlog
//     (decisions.md, "Text recognition in the background").
//   - The engines it runs are the background copies (internal/ocrtext):
//     a slot of their own and the idle priority, so a page being read
//     never takes a person's processor or place in the PDF tools. The
//     words come from the recognition helper (internal/ocrengine,
//     PP-OCRv6), read by its small model, or by tiny while the jobs
//     container is loaded (Recogniser.Choose); each page keeps the model
//     that read it.
//   - Reading again (decisions.md, "Text recognition on PP-OCR"): texts
//     read by another reader than small (ocrs, before 2026-11-28; tiny
//     under load) are read again, a page a job like the rest, but only
//     when no text waits for its first reading and the container has
//     room for small, at PriorityRework, below the backlog. Their old text
//     stays findable until the new one replaces it in one transaction.
//     Busy or failing, a reading again is given up and waits a day.
//   - A page's words are kept (index_ocr_pages) and the job queues the
//     next page; after the last, the whole text is cut into parts like
//     any other and its documents are indexed again, which makes them
//     findable and embeds them. A deploy or a pause loses one page.
//   - Nothing is written to the person's file: that is the PDF
//     workspace's "Recognise text", which runs at once when asked and
//     whose new file the index then reads like any saved file.

// Recogniser reads one page of a scan or a picture (internal/ocrtext).
type Recogniser interface {
	// Choose is the model to read with now ("small", or "tiny" while the
	// container is loaded, with why).
	Choose() (model, why string)
	// Recognise reads page n (1-based; a picture has one page) with the
	// model.
	Recognise(ctx context.Context, name, mime string, data []byte, n int, model string) (Reading, error)
}

// Reading is one page's recognition: its text, the file's page count and
// the model that read it. An alias of the plain struct, so a recogniser
// (internal/ocrtext) answers it without importing the index.
type Reading = struct {
	Text  string
	Pages int
	Model string
}

// bestModel is the model a page is read again until it was read by.
const bestModel = "small"

// againBatch is how many texts are read again at once: enough to keep
// the lane busy between sweeps, few enough that a person's attached scan
// never waits behind them (they are below the backlog anyway).
const againBatch = 50

// OCRLane is the recognition's job lane.
const OCRLane = "ocr"

// Job kinds.
const (
	kindOCR    = "index.ocr"     // one page of one text
	kindOCRDue = "index.ocr-due" // queues the texts that wait with no job
)

// ocrSweepEvery is how often the texts waiting with no job are queued
// (after a restart, a failure, the admin's switch turned on).
const ocrSweepEvery = 10 * time.Minute

// fewTries is how often a document that was fetched is tried when reading
// it fails; one that cannot be fetched gets jobs.MailAttempts.
const fewTries = 3

// maxOCRPages is the most pages of one file read: a 2 000-page scan
// would hold the lane for days, and its first pages say what it is.
const maxOCRPages = 500

// ocrJob is an index.ocr job's payload: the text, the page to read and
// the priority it was queued at (its next pages go in at the same;
// jobs.PriorityRework for a text read again).
type ocrJob struct {
	Hash     string `json:"hash"`
	Page     int    `json:"page"`
	Priority int    `json:"priority,omitempty"`
}

// registerOCR adds the lane and its kinds (Register calls it).
func (s *Service) registerOCR() {
	s.Jobs.AddLane(jobs.Lane{Name: OCRLane, Width: 1, Rate: s.ocrRate})
	s.Jobs.Register(jobs.Kind{Name: kindOCR, Lane: OCRLane, Forget: true, MaxAttempts: jobs.MailAttempts, Timeout: 15 * time.Minute,
		Handler: s.runOCR, OnFail: s.ocrFailed})
	s.Jobs.Register(jobs.Kind{Name: kindOCRDue, Every: ocrSweepEvery, Handler: s.ocrDue})
}

// ocrRate is the lane's pages a minute now.
func (s *Service) ocrRate(now time.Time) int {
	set, err := s.settings(context.Background())
	if err != nil {
		return 1
	}
	if s.Night.Contains(now) {
		return int(set.OcrRateNight)
	}
	return int(set.OcrRateDay)
}

// kindMail is mail's kind (mailsrc.Kind): its attachments' recognition
// has a switch of its own.
const kindMail = "mail"

// ocrOn says whether any recognition runs now: the server can, the index
// is on, and recognition is, for mail's attachments or for the rest.
func (s *Service) ocrOn(set store.IndexSetting) bool {
	return s.OCR != nil && set.Enabled && (set.Ocr || set.OcrMail)
}

// ocrFor says whether documents of a kind are recognised now.
func (s *Service) ocrFor(set store.IndexSetting, kind string) bool {
	if kind == kindMail {
		return s.ocrOn(set) && set.OcrMail
	}
	return s.ocrOn(set) && set.Ocr
}

// OCRPossible says whether this server can recognise text (the
// recognition helper with its models).
func (s *Service) OCRPossible() bool { return s.OCR != nil }

// queueOCR asks for page n of a text at a priority (Later for the
// backlog, Now for a file just saved). A job already waiting for that
// page keeps the higher of the two (jobs.EnqueueAt).
func (s *Service) queueOCR(ctx context.Context, hash []byte, page, prio int) error {
	key := hex.EncodeToString(hash) + ":" + strconv.Itoa(page)
	_, err := s.Jobs.EnqueueAt(ctx, kindOCR, key, ocrJob{Hash: hex.EncodeToString(hash), Page: page, Priority: prio}, time.Now(), prio)
	return err
}

// HurryOCR moves a document's recognition ahead of the backlog: a
// person is waiting for its text (they attached the scan to a
// question). False when its text is not waiting for recognition.
func (s *Service) HurryOCR(ctx context.Context, kind, ref string) (bool, error) {
	set, err := s.settings(ctx)
	if err != nil || !s.ocrFor(set, kind) {
		return false, err
	}
	d, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: kind, Ref: ref})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && d.Hash == nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	t, err := s.q.IndexText(ctx, d.Hash)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !t.OcrWanted {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.queueOCR(ctx, d.Hash, int(t.OcrDone)+1, jobs.PriorityInteractive)
}

// ocrDue queues every text that waits with no job for its next page.
func (s *Service) ocrDue(ctx context.Context, _ json.RawMessage) error {
	set, err := s.settings(ctx)
	if err != nil || !s.ocrOn(set) {
		return err
	}
	// What waits says so (rows written while recognition was off, or
	// before it was built, said otherwise).
	if err := s.q.SetIndexDocsWaitReason(ctx, store.SetIndexDocsWaitReasonParams{Reason: reasonNoText, Mail: set.OcrMail, Others: set.Ocr}); err != nil {
		return err
	}
	if set.OcrMail {
		if err := s.queueMailPictures(ctx); err != nil {
			return err
		}
	}
	if err := s.queueRecognised(ctx); err != nil {
		return err
	}
	if err := s.markAgain(ctx, set); err != nil {
		return err
	}
	rows, err := s.q.IndexOCRDue(ctx, store.IndexOCRDueParams{Mail: set.OcrMail, Others: set.Ocr, Lim: 10000})
	if err != nil || len(rows) == 0 {
		return err
	}
	var first, again []jobs.Batch
	for _, r := range rows {
		h, page := hex.EncodeToString(r.Hash), int(r.OcrDone)+1
		b := jobs.Batch{Key: h + ":" + strconv.Itoa(page), Payload: ocrJob{Hash: h, Page: page, Priority: Later}}
		if r.OcrAgain {
			b.Payload = ocrJob{Hash: h, Page: page, Priority: jobs.PriorityRework}
			again = append(again, b)
		} else {
			first = append(first, b)
		}
	}
	if err := s.Jobs.EnqueueMany(ctx, kindOCR, Later, first); err != nil {
		return err
	}
	return s.Jobs.EnqueueMany(ctx, kindOCR, jobs.PriorityRework, again)
}

// queueMailPictures queues the pictures in mail that were left where they
// are while their words were not to be read: indexing one now fetches it
// and queues its page. One that cannot be read is failed by its job, so
// none comes back here for ever.
func (s *Service) queueMailPictures(ctx context.Context) error {
	waiting, err := s.q.IndexMailPicturesWaiting(ctx)
	if err != nil {
		return err
	}
	refs := make([]Ref, len(waiting))
	for i, r := range waiting {
		refs[i] = Ref{Kind: kindMail, Ref: r}
	}
	return s.Queue(ctx, refs, Later)
}

// queueRecognised queues the documents left waiting though their text was
// recognised: until 2 January 2027 a recognition that ended while the
// document's own job was running left it so.
func (s *Service) queueRecognised(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT d.kind, d.ref FROM index_docs d JOIN index_texts t ON t.hash = d.hash
		WHERE d.state = 'waiting' AND NOT t.ocr_wanted`)
	if err != nil {
		return err
	}
	refs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Ref])
	if err != nil {
		return err
	}
	return s.Queue(ctx, refs, Later)
}

// markAgain starts reading texts again (up to againBatch at once) when
// no text waits for its first reading and the container has room for
// the small model.
func (s *Service) markAgain(ctx context.Context, set store.IndexSetting) error {
	if model, _ := s.OCR.Choose(); model != bestModel {
		return nil
	}
	waiting, err := s.q.IndexOCRFirstWaiting(ctx)
	if err != nil || waiting {
		return err
	}
	n, err := s.q.CountIndexOCRAgain(ctx)
	if err != nil || n >= againBatch {
		return err
	}
	_, err = s.q.MarkIndexOCRAgain(ctx, store.MarkIndexOCRAgainParams{Mail: set.OcrMail, Others: set.Ocr, Lim: int32(againBatch - n)})
	return err
}

// RetryFailedOCR reads again, from their first page, the texts whose
// recognition failed for good (`hearth index ocr-retry`, after the cause
// of the failures is fixed and deployed): their documents wait again and
// their first pages are queued as a saved file's are. A text too large to read
// stays failed. It answers how many texts wait again.
func (s *Service) RetryFailedOCR(ctx context.Context) (int, error) {
	set, err := s.settings(ctx)
	if err != nil {
		return 0, err
	}
	if !s.ocrOn(set) {
		return 0, errors.New("index: text recognition is off on this server")
	}
	hashes, err := s.q.RetryFailedIndexOCR(ctx, reasonTooBig)
	if err != nil {
		return 0, err
	}
	for _, h := range hashes {
		// Indexing the documents again marks them waiting and queues
		// page 1 (indexDoc: a text of state none that wants recognition).
		if err := s.requeueHolders(ctx, h); err != nil {
			return 0, err
		}
	}
	return len(hashes), nil
}

// SweepOCR queues the texts waiting for recognition now (the admin
// switched it on; tests), instead of at the next sweep.
func (s *Service) SweepOCR(ctx context.Context) error { return s.ocrDue(ctx, nil) }

func (s *Service) runOCR(ctx context.Context, raw json.RawMessage) error {
	var j ocrJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	hash, err := hex.DecodeString(j.Hash)
	if err != nil || len(hash) != 32 {
		return jobs.Permanent(fmt.Errorf("index: ocr job: bad hash %q", j.Hash))
	}
	return s.recognisePage(ctx, hash, j.Priority)
}

// RecognisePage reads the next page of a text waiting for recognition
// and queues the page after it, or finishes the text after its last
// page. The job's work (and the tests'): it does whatever page is next,
// so a job queued twice for a page, or late, reads nothing twice.
func (s *Service) RecognisePage(ctx context.Context, hash []byte) error {
	return s.recognisePage(ctx, hash, Later)
}

// recognisePage is RecognisePage with the priority the next page goes in
// at.
func (s *Service) recognisePage(ctx context.Context, hash []byte, prio int) error {
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if !s.ocrOn(set) {
		return nil // switched off: the sweep queues it again when on
	}
	t, err := s.q.IndexText(ctx, hash)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil // no document holds it any more
	case err != nil:
		return err
	case !t.OcrWanted:
		return nil // finished meanwhile
	}
	if may, err := s.q.IndexOCRMayRead(ctx, store.IndexOCRMayReadParams{Hash: hash, Mail: set.OcrMail, Others: set.Ocr}); err != nil || !may {
		return err // its switch was turned off since it was queued
	}
	model, _ := s.OCR.Choose()
	if t.OcrAgain && model != bestModel {
		// Reading again is for the small model only: with the container
		// loaded it is given up, and the text keeps what it has.
		_, err := s.q.GiveUpIndexOCRAgain(ctx, hash)
		return err
	}
	page := int(t.OcrDone) + 1
	in, found, err := s.ocrInput(ctx, hash, page)
	if err != nil || !found {
		return err
	}
	start := time.Now()
	rd, err := s.OCR.Recognise(ctx, in.ld.Name, in.ld.Doc.Mime, in.data, in.page, model)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// The page was there: the pages after it do not wait a day for it.
		return jobs.AtMost(fewTries, err)
	}
	pages := rd.Pages
	if in.pages > 0 {
		// The engine saw one page cut out of the file; the file's own
		// count is PDFium's.
		pages = in.pages
	}
	pages = max(pages, 1)
	if err := s.q.AddIndexOCRPage(ctx, store.AddIndexOCRPageParams{Hash: hash, Page: int32(page), Text: rd.Text, Model: rd.Model,
		Pages: int32(pages), ReadMs: int32(time.Since(start).Milliseconds())}); err != nil {
		return err
	}
	last := min(pages, maxOCRPages)
	if page < last {
		if pages > 1 {
			reason := "text recognition: page " + itoa(page) + " of " + itoa(last)
			if err := s.q.SetIndexDocsReason(ctx, store.SetIndexDocsReasonParams{Hash: hash, Reason: reason}); err != nil {
				return err
			}
		}
		return s.queueOCR(ctx, hash, page+1, prio)
	}
	return s.finishOCR(ctx, hash, pages > last, t.OcrAgain)
}

// ocrPage is what recognition hands the engine for one page: the
// document it was read from, the bytes, which of their pages to read, and
// the file's page count when the bytes are that page alone (0: the
// engine counts).
type ocrPage struct {
	ld    Loaded
	data  []byte
	page  int
	pages int
}

// ocrInput reads page n of a text for recognition from one of the
// documents holding it, checked against the hash (a document changed
// since is indexed again by its own job, and another is tried). A PDF up
// to MaxRead goes to the engine whole; a larger one that its source reads
// in place goes as that page alone (Reader.PageAlone), so the engine and
// this process hold a page's worth, never the file. found is false when
// no document holds these bytes now.
func (s *Service) ocrInput(ctx context.Context, hash []byte, n int) (in ocrPage, found bool, err error) {
	docs, err := s.q.IndexOCRDocs(ctx, hash)
	if err != nil {
		return ocrPage{}, false, err
	}
	for _, d := range docs {
		src := s.byKind[d.Kind]
		if src == nil {
			continue
		}
		ld, err := src.Load(ctx, d.Kind, d.Ref)
		if errors.Is(err, ErrGone) {
			continue
		}
		if err != nil {
			return ocrPage{}, false, err
		}
		if ld.Hash != nil && !bytes.Equal(ld.Hash, hash) {
			continue
		}
		if ld.Doc.Size > MaxRead && s.streamed(ld) {
			if ld.Hash == nil {
				// No hash from the source: one pass over the bytes says
				// whether these are still the text's.
				sum, err := hashOf(ctx, ld)
				if err != nil {
					return ocrPage{}, false, err
				}
				if !bytes.Equal(sum, hash) {
					continue
				}
			}
			data, pages, err := s.Reader.PageAlone(ctx, ld.Name, ld.Doc.Mime, ld.Seek, n)
			if err != nil {
				return ocrPage{}, false, jobs.AtMost(fewTries, err)
			}
			return ocrPage{ld: ld, data: data, page: 1, pages: pages}, true, nil
		}
		if ld.Doc.Size > MaxRead {
			// Too large to hold for the engine, and not a PDF read in
			// place (pictures are not held to it on the way in): the text
			// is failed with the reason, so the sweep does not queue it
			// again.
			n, err := s.q.FinishIndexOCR(ctx, store.FinishIndexOCRParams{Hash: hash, State: "failed", Reason: "text recognition: " + reasonTooBig})
			if err == nil && n > 0 {
				err = s.requeueHolders(ctx, hash)
			}
			return ocrPage{}, false, err
		}
		data, sum, _, err := s.readBytes(ctx, ld)
		if err != nil {
			return ocrPage{}, false, err
		}
		if bytes.Equal(sum, hash) {
			return ocrPage{ld: ld, data: data, page: n}, true, nil
		}
	}
	return ocrPage{}, false, nil
}

// finishOCR joins a text's pages into its text, cuts it into parts and
// marks it ready (or "none" when no page had words), in one transaction,
// then indexes its documents again, which makes them findable and
// queues their vectors. A text read again (again) has its old parts
// replaced and its documents' vectors made anew in the same transaction,
// so a search finds the old text or the new, never neither.
func (s *Service) finishOCR(ctx context.Context, hash []byte, cut, again bool) error {
	pages, err := s.q.IndexOCRPages(ctx, hash)
	if err != nil {
		return err
	}
	var b strings.Builder
	words := false
	for _, p := range pages {
		if strings.TrimSpace(p.Text) == "" {
			continue
		}
		words = true
		if len(pages) > 1 {
			b.WriteString("--- Page " + itoa(int(p.Page)) + " ---\n")
		}
		b.WriteString(p.Text)
		b.WriteString("\n\n")
	}
	// A recognised text is a paged document's: kept whole, every page.
	text := strings.TrimSpace(b.String())
	fin := store.FinishIndexOCRParams{Hash: hash, State: "none"}
	if words {
		fin.State, fin.Chars, fin.Cut = "ready", int32(min(len(text), math.MaxInt32)), cut
	}
	if err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		n, err := q.FinishIndexOCR(ctx, fin)
		if err != nil || n == 0 {
			return err
		}
		if again {
			if err := q.DeleteIndexParts(ctx, hash); err != nil {
				return err
			}
			if err := q.ForgetIndexTextVectors(ctx, hash); err != nil {
				return err
			}
		}
		if !words {
			return nil
		}
		parts := Cut(text)
		heads, bodies := make([]string, len(parts)), make([]string, len(parts))
		for i, p := range parts {
			heads[i], bodies[i] = p.Heading, p.Body
		}
		return q.AddIndexParts(ctx, store.AddIndexPartsParams{Hash: hash, Headings: heads, Bodies: bodies})
	}); err != nil {
		return err
	}
	return s.requeueHolders(ctx, hash)
}

// requeueHolders indexes the documents of a text again (its state
// changed): at PriorityNormal, as the text is new and a person may be
// looking for it; there are as many as there are copies of one file.
func (s *Service) requeueHolders(ctx context.Context, hash []byte) error {
	docs, err := s.q.IndexOCRDocs(ctx, hash)
	if err != nil {
		return err
	}
	refs := make([]Ref, len(docs))
	for i, d := range docs {
		refs[i] = Ref{Kind: d.Kind, Ref: d.Ref}
	}
	return s.Queue(ctx, refs, Now)
}

// ocrFailed hears of a page whose job failed for good. The first page
// failing means the file cannot be opened or read at all: its text is
// failed, with the reason, and its documents say so. A later page is
// left without words and the rest are read.
func (s *Service) ocrFailed(ctx context.Context, raw json.RawMessage, cause error) {
	var j ocrJob
	if json.Unmarshal(raw, &j) != nil {
		return
	}
	hash, err := hex.DecodeString(j.Hash)
	if err != nil {
		return
	}
	t, err := s.q.IndexText(ctx, hash)
	if err != nil || !t.OcrWanted {
		return
	}
	if t.OcrAgain {
		// A text read again keeps what it had; it is tried again a day
		// later.
		if _, err := s.q.GiveUpIndexOCRAgain(ctx, hash); err != nil {
			s.Log.WarnContext(ctx, "index: a reading again not given up", "hash", j.Hash, "err", err)
		}
		return
	}
	if t.OcrPages == 0 {
		err = func() error {
			n, err := s.q.FinishIndexOCR(ctx, store.FinishIndexOCRParams{Hash: hash, State: "failed", Reason: "text recognition: " + shortReason(cause)})
			if err != nil || n == 0 {
				return err
			}
			return s.requeueHolders(ctx, hash)
		}()
	} else {
		page := int(t.OcrDone) + 1
		// No model read it: the text is read again later, this page
		// with it.
		err = s.q.AddIndexOCRPage(ctx, store.AddIndexOCRPageParams{Hash: hash, Page: int32(page), Pages: t.OcrPages, Model: "failed"})
		if err == nil {
			if page < min(int(t.OcrPages), maxOCRPages) {
				err = s.queueOCR(ctx, hash, page+1, j.Priority)
			} else {
				err = s.finishOCR(ctx, hash, int(t.OcrPages) > maxOCRPages, false)
			}
		}
	}
	if err != nil {
		s.Log.WarnContext(ctx, "index: a failed recognition not recorded", "hash", j.Hash, "err", err)
	}
}
