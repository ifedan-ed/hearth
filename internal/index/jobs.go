package index

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/pdfpage"
)

// The index's background work (AGENTS.md, "Background work"): one lane,
// "index", two jobs at a time across instances. What a person just saved
// goes in at PriorityNormal and is never held back; the backlog (the
// backfill, vectors for a new model, reconciling) goes in at PriorityBulk,
// which the lane pauses while the server is busy and caps at the admin's
// rate a minute (higher in the night window).

// Lane is the index's job lane.
const Lane = "index"

// laneWidth is how many index jobs run at once on the whole system: two
// readers (an Office file or a PDF can take a processor for seconds)
// beside everything else the server does.
const laneWidth = 2

// Job kinds.
const (
	kindDoc       = "index.doc"       // one document
	kindBackfill  = "index.backfill"  // queue every source's documents
	kindReconcile = "index.reconcile" // what the change wiring missed
	kindEmbed     = "index.embed"     // vectors for documents waiting for them, batched
	kindEmbedTick = "index.embed-due" // queues index.embed when documents wait
)

// docJob is an index.doc job's payload.
type docJob struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	// Priority it was queued at: what follows from it (its embedding)
	// goes in at the same.
	Priority int `json:"priority"`
}

// reconcileEvery is how often the reconcile runs.
const reconcileEvery = 6 * time.Hour

// Register adds the lane and the job kinds, and each source's wiring.
// Call once at start-up, after AddSource, before the runner runs.
func (s *Service) Register() {
	s.Jobs.AddLane(jobs.Lane{Name: Lane, Width: laneWidth, Rate: s.rate})
	// A document that cannot be fetched (its mail server or its storage is
	// away) is tried for about a day: nothing else would bring one never
	// indexed back. One that is fetched and cannot be read is no failure
	// of its job: its text says so.
	s.Jobs.Register(jobs.Kind{Name: kindDoc, Lane: Lane, Forget: true, MaxAttempts: jobs.MailAttempts, Timeout: docMost + time.Minute,
		Handler: s.runDoc, OnFail: s.docFailed})
	s.Jobs.Register(jobs.Kind{Name: kindBackfill, Handler: s.backfill})
	s.Jobs.Register(jobs.Kind{Name: kindReconcile, Every: reconcileEvery, Timeout: time.Hour, Handler: s.runReconcile})
	s.Jobs.Register(jobs.Kind{Name: kindEmbed, Lane: Lane, Forget: true, Timeout: time.Hour, Handler: s.runEmbed})
	s.Jobs.Register(jobs.Kind{Name: kindEmbedTick, Every: embedTick, Handler: s.embedDue})
	s.Jobs.Register(jobs.Kind{Name: kindTidy, Every: tidyEvery, Timeout: time.Hour, Handler: s.runTidy})
	s.registerOCR()
	for _, src := range s.sources {
		src.Register(s)
	}
}

// rate is the lane's backlog rate now (jobs a minute).
func (s *Service) rate(now time.Time) int {
	set, err := s.settings(context.Background())
	if err != nil {
		return 1
	}
	if s.Night.Contains(now) {
		return int(set.RateNight)
	}
	return int(set.RateDay)
}

// Priorities a source queues with.
const (
	// Now: a person changed it (an upload, a save).
	Now = jobs.PriorityNormal
	// Later: the backlog.
	Later = jobs.PriorityBulk
)

// Ref names one document of a source.
type Ref struct{ Kind, Ref string }

// Queue asks for documents to be indexed (again): a source calls it when
// they changed. Repeats collapse into one job per document.
func (s *Service) Queue(ctx context.Context, refs []Ref, priority int) error {
	if len(refs) == 0 {
		return nil
	}
	items := make([]jobs.Batch, len(refs))
	for i, r := range refs {
		items[i] = jobs.Batch{Key: r.Kind + ":" + r.Ref, Payload: docJob{Kind: r.Kind, Ref: r.Ref, Priority: priority}}
	}
	return s.Jobs.EnqueueMany(ctx, kindDoc, priority, items)
}

func (s *Service) runDoc(ctx context.Context, raw json.RawMessage) error {
	var j docJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	p := newPace()
	ctx, stop := p.within(ctx)
	defer stop()
	err := s.indexNow(ctx, j.Kind, j.Ref, j.Priority)
	if err != nil && p.over() {
		// Its time ran out (a shutdown cancels instead, and the runner
		// gives such a job back uncounted): reading it again would take
		// the same time and end the same way, so it fails now, once. A
		// file made to read without end (sec-8) then costs one worker
		// one time limit, not three.
		s.timedOut(ctx, j)
		return jobs.Permanent(errTimeLimit)
	}
	return err
}

// The time one document's reading gets. Ten minutes (docTime) is enough
// for everything but a long book: 46 million characters took 572 s on
// the live server, and three books cut before paged documents were kept
// whole ran out of time on their re-reading (2026-12-10). A fixed limit
// long enough for them would give a file made to waste time the same,
// so the limit follows what the reading has to show for itself: each
// page with text it stores adds pageTime and each megabyte of text
// textTime, up to docMost. A reading that stores nothing ends at
// docTime as before; one that keeps storing ends at the bound on a
// document's text (BookChars) or its pages, or at docMost. Variables
// for the tests.
var (
	docTime  = 10 * time.Minute
	pageTime = 100 * time.Millisecond
	textTime = 5 * time.Second
	docMost  = time.Hour
)

// errTimeLimit is the reason a document shows when its reading ran out
// of time (Administration, Search: the problems list).
var errTimeLimit = errors.New("not read within the time limit for one document; it is read again when the file changes or the index is rebuilt")

// pace is one document job's time: docTime, more as the reading stores
// pages (read) and for the time it stood aside for a busy server
// (waited). It ends the job's context when the time is up.
type pace struct {
	mu      sync.Mutex
	start   time.Time
	limit   time.Duration
	timer   *time.Timer
	expired bool
}

type paceKey struct{}

func newPace() *pace { return &pace{start: time.Now(), limit: docTime} }

// within is ctx ended when the pace's time is up, carrying the pace for
// the reading to report to (paceOf).
func (p *pace) within(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithValue(ctx, paceKey{}, p))
	p.mu.Lock()
	p.timer = time.AfterFunc(p.limit, func() {
		p.mu.Lock()
		// Run early by a Reset that lost the race: not over yet.
		if left := time.Until(p.start.Add(p.limit)); left > 0 {
			p.timer.Reset(left)
			p.mu.Unlock()
			return
		}
		p.expired = true
		p.mu.Unlock()
		cancel()
	})
	p.mu.Unlock()
	return ctx, func() {
		p.mu.Lock()
		p.timer.Stop()
		p.mu.Unlock()
		cancel()
	}
}

// paceOf is the pace of the job ctx belongs to; nil outside a job (a
// test's IndexNow), which every method takes.
func paceOf(ctx context.Context) *pace {
	p, _ := ctx.Value(paceKey{}).(*pace)
	return p
}

// more adds to the limit, never past docMost.
func (p *pace) more(d time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.expired || p.timer == nil {
		return
	}
	p.limit = min(p.limit+d, max(docMost, docTime))
	p.timer.Reset(time.Until(p.start.Add(p.limit)))
}

// read reports pages with text stored, and their characters.
func (p *pace) read(pages, chars int) {
	p.more(time.Duration(pages)*pageTime + time.Duration(float64(chars)/(1<<20)*float64(textTime)))
}

// waited reports time the reading stood aside (stream.go, between).
func (p *pace) waited(d time.Duration) { p.more(d) }

// over says whether the time ran out.
func (p *pace) over() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.expired
}

// timedOut records a document whose reading ran out of time.
//
// A text it had stays: a book read before (cut at MaxChars) whose
// reading again did not finish keeps its row ready and its old text
// searchable, and is tried again at the next start (queueCutBooks). The
// same file must never become harder to find because Hearth tried to
// read more of it.
//
// Otherwise it is failed under the file's version as it is now, with
// the reason, in the admin's list of problems. docFailed alone would
// not do: it changes a row that is there, and a file never read before
// has none (it would be missing from the index with nothing said),
// while a row of an earlier version would keep that version's mark and
// the reconcile would queue the file again every six hours. With the
// version recorded, it is read again only when the file changes or an
// admin rebuilds the index. The job's own time is over, so this takes a
// little of its own.
func (s *Service) timedOut(job context.Context, j docJob) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(job), 30*time.Second)
	defer cancel()
	src := s.byKind[j.Kind]
	if src == nil {
		return
	}
	ld, err := src.Load(ctx, j.Kind, j.Ref)
	if err != nil {
		return // gone meanwhile: nothing to say
	}
	old, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: j.Kind, Ref: j.Ref})
	had := err == nil
	if had && old.Etag == ld.Doc.Etag && old.Hash != nil {
		if t, err := s.q.IndexText(ctx, old.Hash); err == nil && t.State == "ready" {
			s.Log.WarnContext(ctx, "index: a document's reading again ran out of time; its earlier text stays", "kind", j.Kind, "ref", j.Ref)
			if old.State != StateReady {
				if err := s.q.SetIndexDocState(ctx, store.SetIndexDocStateParams{Kind: j.Kind, Ref: j.Ref, State: StateReady, Reason: ""}); err != nil {
					s.Log.WarnContext(ctx, "index: earlier text not put back", "kind", j.Kind, "ref", j.Ref, "err", err)
				}
			}
			return
		}
	}
	d := ld.Doc
	row, err := s.q.PutIndexDoc(ctx, store.PutIndexDocParams{Kind: j.Kind, Ref: j.Ref, Scope: d.Scope, Dirs: nonNil(d.Dirs), Title: d.Title,
		Path: d.Path, Mime: d.Mime, People: nonNilS(d.People), DocDate: d.Date, Size: d.Size, Etag: d.Etag, Hash: nil,
		State: StateFailed, Reason: errTimeLimit.Error(), TitleWords: titleWords(d.Title)})
	if err != nil {
		s.Log.WarnContext(ctx, "index: failure not recorded", "kind", j.Kind, "ref", j.Ref, "err", err)
		return
	}
	// No text now: an earlier version's vectors go.
	if err := s.vectorsOf(ctx, row.ID, row.VecModel, nil, StateFailed, d, false, had && old.Hash != nil, j.Priority); err != nil {
		s.Log.WarnContext(ctx, "index: vectors of a document not read in time", "kind", j.Kind, "ref", j.Ref, "err", err)
	}
}

// IndexNow indexes one document in the caller's goroutine (the job's
// work; tests). A document saved again while it was being read is read
// again before this returns: the job queue merges a change into a job of
// the same key that is already running, so the running job is the one
// that must notice.
func (s *Service) IndexNow(ctx context.Context, kind, ref string) error {
	return s.indexNow(ctx, kind, ref, Now)
}

func (s *Service) indexNow(ctx context.Context, kind, ref string, prio int) error {
	src := s.byKind[kind]
	if src == nil {
		return jobs.Permanent(errors.New("index: no source for kind " + kind))
	}
	for attempt := range 3 {
		if err := s.indexDoc(ctx, kind, ref, prio); err != nil {
			// A sweep won the race to an unclaimed text. Reload once in
			// this job, checking the source again in case it changed or
			// went away. A second failure goes to the queue as usual.
			if attempt == 0 && errors.Is(err, errTextCollected) && ctx.Err() == nil {
				continue
			}
			return err
		}
		ld, err := src.Load(ctx, kind, ref)
		if errors.Is(err, ErrGone) {
			// Gone while it was read: what forgot it came before its row.
			return s.Forget(ctx, sameRefs(src, kind), []string{ref})
		}
		if err != nil {
			return nil // its next change says so
		}
		row, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: ld.Doc.Kind, Ref: ref})
		if err != nil || row.Etag == ld.Doc.Etag && !s.recognised(ctx, row) {
			return nil
		}
	}
	return nil
}

// recognised says whether a document still waits though its text was
// recognised meanwhile: what recognition asked for at its end was merged
// into the job that is running now.
func (s *Service) recognised(ctx context.Context, d store.IndexDocRow) bool {
	if d.State != StateWaiting || d.Hash == nil {
		return false
	}
	t, err := s.q.IndexText(ctx, d.Hash)
	return err == nil && !t.OcrWanted
}

// docFailed records a document whose job failed for good, so the admin
// view says why and the reconcile does not try it every six hours.
func (s *Service) docFailed(ctx context.Context, raw json.RawMessage, err error) {
	var j docJob
	if json.Unmarshal(raw, &j) != nil {
		return
	}
	if errors.Is(err, errTimeLimit) {
		return // recorded already, and not always as failed (timedOut)
	}
	if e := s.q.SetIndexDocState(ctx, store.SetIndexDocStateParams{Kind: j.Kind, Ref: j.Ref, State: StateFailed, Reason: shortReason(err)}); e != nil {
		s.Log.WarnContext(ctx, "index: failure not recorded", "kind", j.Kind, "ref", j.Ref, "err", e)
	}
}

// backfillJob is an index.backfill job's payload.
type backfillJob struct {
	FromStart bool `json:"fromStart"`
}

// Backfill queues the first pass over every source, or the catching up
// after a restart (serving does it once at start). The work itself is in
// the lane.
func (s *Service) Backfill(ctx context.Context) error {
	_, err := s.Jobs.Enqueue(ctx, kindBackfill, kindBackfill, backfillJob{}, time.Now())
	return err
}

// Rebuild reads everything again (an admin's choice): every document is
// queued in the backlog; unchanged content keeps its text and vectors.
func (s *Service) Rebuild(ctx context.Context) error {
	_, err := s.Jobs.Enqueue(ctx, kindBackfill, kindBackfill+":again", backfillJob{FromStart: true}, time.Now())
	return err
}

func (s *Service) backfill(ctx context.Context, raw json.RawMessage) error {
	var j backfillJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	set, err := s.settings(ctx)
	if err != nil || !set.Enabled {
		return err
	}
	// First, so that the documents the sources queue below find their
	// texts' reader settled and are not read again for nothing.
	if err := s.queueOldReads(ctx); err != nil {
		return err
	}
	for _, src := range s.sources {
		if err := src.Backfill(ctx, j.FromStart); err != nil {
			return err
		}
	}
	return s.queueCutBooks(ctx)
}

// queueOldReads sees to the PDFs whose text an older reader of pages
// stored (index_texts.reader under pdfpage.Version), at each start; after
// the first there are none left but those still waiting to be read.
//
// The change from reader 1 to 2 (a page's text is the text it shows,
// 2026-12-10) only matters to files whose pages draw more than they
// show, and the shape that does harm (pages showing slices of one form
// or one content stream) leaves a plain mark in the text stored: the
// same parts over and over, every page holding its whole chapter. So:
//
//  1. A text of which more than half the parts are distinct is not of
//     that kind: its reader is raised without reading the file. (On the
//     live index, 2026-12-10: of 4,589 PDF texts, 3 had a quarter of
//     their parts distinct or fewer; every other had over four fifths.
//     An ordinary book repeats a few parts: blank pages, a form printed
//     twice.) One pass over the PDFs' parts, 41 s there, once.
//  2. The others' documents are queued in the backlog (Later: read while
//     the server is not busy). indexDoc reads each again though its file
//     is unchanged (staleText) and stores it as this reader's; the old
//     text stays searchable until then, and when the reading fails.
//
// Only files are read in place and so read again; a PDF another source
// holds whole (a mail attachment) keeps its text until it changes.
func (s *Service) queueOldReads(ctx context.Context) error {
	refs, settled, err := s.oldReads(ctx)
	if err != nil {
		return err
	}
	if settled > 0 || len(refs) > 0 {
		s.Log.InfoContext(ctx, "index: PDFs read by an older reader of pages", "reader", pdfpage.Version,
			"texts unchanged by it", settled, "documents to read again", len(refs))
	}
	return s.Queue(ctx, refs, Later)
}

// oldReads does queueOldReads' first step and gives the documents of its
// second, with how many texts the first settled.
func (s *Service) oldReads(ctx context.Context) ([]Ref, int64, error) {
	const old = `t.reader < $1 AND t.state = 'ready' AND NOT t.ocr AND (d.mime = 'application/pdf' OR lower(d.title) LIKE '%.pdf')`
	settled, err := s.Pool.Exec(ctx, `
		WITH old AS (
			SELECT DISTINCT t.hash FROM index_texts t JOIN index_docs d ON d.hash = t.hash WHERE `+old+`
		), multiplied AS (
			SELECT p.hash FROM index_parts p JOIN old ON old.hash = p.hash
			GROUP BY p.hash HAVING count(DISTINCT md5(p.body)) * 2 <= count(*)
		)
		UPDATE index_texts t SET reader = $1 FROM old
		WHERE t.hash = old.hash AND NOT EXISTS (SELECT 1 FROM multiplied m WHERE m.hash = t.hash)`, pdfpage.Version)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT d.kind, d.ref FROM index_docs d JOIN index_texts t ON t.hash = d.hash
		WHERE `+old+` AND d.state IN ('ready', 'failed')
		ORDER BY d.id`, pdfpage.Version)
	if err != nil {
		return nil, 0, err
	}
	refs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Ref, error) {
		var r Ref
		return r, row.Scan(&r.Kind, &r.Ref)
	})
	return refs, settled.RowsAffected(), err
}

// queueCutBooks queues, at the normal priority, the PDFs whose text was
// stored cut at MaxChars before paged documents were kept whole
// (2026-12-09): each is read again, every page (indexDoc: cutBook), and
// is then no longer cut, so the backfill at the next start finds none.
// One whose reading again failed (it ran out of time three times under
// the fixed ten minutes, 2026-12-10, and was left failed with its cut
// text hidden) is queued too.
func (s *Service) queueCutBooks(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT d.kind, d.ref FROM index_docs d JOIN index_texts t ON t.hash = d.hash
		WHERE t.cut AND t.state = 'ready' AND d.state IN ('ready', 'failed')
		  AND (d.mime = 'application/pdf' OR lower(d.title) LIKE '%.pdf')
		ORDER BY d.id`)
	if err != nil {
		return err
	}
	var refs []Ref
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.Kind, &r.Ref); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(refs) > 0 {
		s.Log.InfoContext(ctx, "index: PDFs stored cut are read again whole", "documents", len(refs))
	}
	return s.Queue(ctx, refs, Now)
}

// runReconcile asks each source for what its wiring missed and drops
// texts no document holds any more.
func (s *Service) runReconcile(ctx context.Context, _ json.RawMessage) error {
	for _, src := range s.sources {
		if err := src.Reconcile(ctx); err != nil {
			return err
		}
	}
	n, err := s.q.ForgetOrphanTexts(ctx)
	if err == nil && n > 0 {
		s.Log.InfoContext(ctx, "index: texts no document holds dropped", "texts", n)
	}
	return err
}

func sortStrings(v []string) []string {
	sort.Strings(v)
	return v
}
