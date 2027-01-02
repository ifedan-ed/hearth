package index

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/pdfpage"
)

// PDFs of any size, read where they live (decisions.md, 2026-11-28,
// "PDFs of any size, page by page"). A Reader that Streams a file is
// handed the source's Seekable (files: OpenEntry) instead of the bytes,
// so a 300 MB book costs the jobs process its text and PDFium's blocks
// (16 MB), never the file. The rules are those of every other document:
// words on every page read (up to extract.BookPages), meaning for the
// first EmbedPages (embed.go), a scan left to recognition (ocr.go, which
// takes one page of a large scan at a time through PageAlone).

// streamed says whether a loaded document is read in place.
func (s *Service) streamed(ld Loaded) bool {
	return ld.Seek != nil && s.Reader.Streams(ld.Name, ld.Doc.Mime)
}

// errChangedWhileRead: the file was saved again between its hash and
// its reading, so the text read may not be the hash's. The job fails
// this attempt; the save has queued the file again anyway.
var errChangedWhileRead = errors.New("index: the file changed while it was read")

// streamText is textOf for a document read in place: its hash from one
// pass over the bytes (kept nowhere), then, unless a copy of it was read
// already, its text from the reader, every page, stored as it is read
// (partWriter). reread reads it again even so when the text stored is
// one this Hearth would read otherwise (staleText: cut at MaxChars, or
// read by an older reader of pages); its parts are replaced in the same
// transaction, so a search finds the old text or the new, never
// neither.
func (s *Service) streamText(ctx context.Context, ld Loaded, prio int, reread bool) ([]byte, error) {
	start := time.Now()
	sum, err := hashOf(ctx, ld)
	if err != nil {
		return nil, err
	}
	if t, err := s.q.IndexText(ctx, sum); err == nil {
		if !reread || !staleText(t) {
			return sum, nil // a copy: read once already (or read again since)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	} else {
		reread = false
	}
	w := &partWriter{s: s, hash: sum, reread: reread, max: bookChars}
	defer w.rollback(ctx)
	pages, readErr := s.Reader.ReadStream(ctx, ld.Name, ld.Doc.Mime, ld.Seek, s.between(prio), func(n int, text string) error {
		return w.page(ctx, n, text)
	})
	if errors.Is(readErr, errBookFull) {
		// The bound, not a failure: what was read is kept, up to its
		// last whole page.
		pages, readErr = w.last, nil
	}
	if readErr != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if changed, err := s.changedSince(ctx, ld); err != nil || changed {
		if err == nil {
			err = errChangedWhileRead
		}
		return nil, err
	}
	return sum, w.finish(ctx, pages, readErr, start)
}

// chunkChars is how much of a book's text is gathered before it is cut
// into parts and written (at a page's end): what reading a book holds in
// memory, whatever its length (a 4,534-page textbook is 28 million
// characters). A part never runs from one chunk into the next.
const chunkChars = 4 << 20

// bookChars is BookChars, the most text kept of one paged document (a
// variable for the tests, which could not read 256 MB each run).
var bookChars = BookChars

// errBookFull ends a reading at the bound: the page handed over would
// take the text past bookChars.
var errBookFull = errors.New("index: the document's text is past the bound kept")

// partWriter stores a paged document's text as its pages are read: in
// chunks of whole pages, each cut into parts and written in one
// transaction, which commits with the text's row once every page is
// read (a text is never "ready" without all its parts). A scan (too few
// characters a page), an empty text or a failed reading is rolled back
// and stored as storeText stores it; a text read again keeps its old
// parts until the commit.
type partWriter struct {
	s      *Service
	hash   []byte
	reread bool
	tx     pgx.Tx
	chunk  strings.Builder
	// parts written so far, chars of text read, pages with text, and
	// whether a chunk was written (a one-page text has no page line).
	parts, chars, pages int
	flushed             bool
	// max is the most text taken (bookChars); last, the last page taken.
	max, last int
}

// begin opens the transaction: the text's row first (its parts refer to
// it), or, for a text read again, its old parts deleted and its holders'
// vectors to be made again (their parts may be numbered anew).
func (w *partWriter) begin(ctx context.Context) error {
	if w.tx != nil {
		return nil
	}
	tx, err := w.s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	w.tx = tx
	q := store.New(tx)
	if w.reread {
		if err := q.DeleteIndexParts(ctx, w.hash); err != nil {
			return err
		}
		return q.ForgetIndexTextVectors(ctx, w.hash)
	}
	return q.AddIndexText(ctx, store.AddIndexTextParams{Hash: w.hash, State: "ready"})
}

// page adds one page's text; a full chunk is written. The page that
// would take the text past the bound (max) is refused with errBookFull,
// which ends the reading there.
func (w *partWriter) page(ctx context.Context, n int, text string) error {
	if w.max > 0 && w.chars+w.chunk.Len()+len(text) > w.max {
		return errBookFull
	}
	w.pages++
	w.last = n
	// A page stored earns the job its time (jobs.go, pace).
	paceOf(ctx).read(1, len(text))
	w.chunk.WriteString("--- Page " + strconv.Itoa(n) + " ---\n")
	w.chunk.WriteString(text)
	w.chunk.WriteString("\n\n")
	if w.chunk.Len() >= chunkChars {
		return w.flush(ctx)
	}
	return nil
}

// flush cuts the gathered pages into parts and writes them.
func (w *partWriter) flush(ctx context.Context) error {
	text := w.chunk.String()
	w.chunk.Reset()
	if !w.flushed {
		text = strings.TrimLeft(text, "\n")
	}
	w.flushed = true
	w.chars += len(text)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if err := w.begin(ctx); err != nil {
		return err
	}
	parts := Cut(text)
	heads, bodies := make([]string, len(parts)), make([]string, len(parts))
	for i, p := range parts {
		heads[i], bodies[i] = p.Heading, p.Body
	}
	_, err := w.tx.Exec(ctx, `
		INSERT INTO index_parts (hash, n, heading, body)
		SELECT $1::bytea, $2::int + i - 1, ($3::text[])[i], ($4::text[])[i]
		FROM generate_series(1, cardinality($4::text[])) AS i
		ON CONFLICT (hash, n) DO NOTHING`, w.hash, w.parts, heads, bodies)
	w.parts += len(parts)
	return err
}

// finish stores the text: every part written and the row ready, or, for
// a scan, an empty text or a failed reading, what storeText stores.
func (w *partWriter) finish(ctx context.Context, pages int, readErr error, start time.Time) error {
	if readErr == nil && !w.flushed && w.pages == 1 && pages == 1 {
		// One page reads as Read gives it: no page line.
		text := strings.TrimSpace(w.chunk.String())
		_, body, _ := strings.Cut(text, "\n")
		w.chunk.Reset()
		w.chunk.WriteString(body)
	}
	pending := len(strings.TrimSpace(w.chunk.String()))
	chars := w.chars + w.chunk.Len()
	words := w.chars + pending
	if readErr != nil || words == 0 || pages > 0 && words < scanChars*pages {
		w.rollback(ctx)
		if w.reread {
			// Read before and not now: the old text stays. When the
			// reading did not fail (this reader finds no text worth the
			// name in the file), it is this reader's word on the file,
			// and the text is not read again for its version.
			if readErr == nil {
				return w.s.q.SetIndexTextReader(ctx, store.SetIndexTextReaderParams{Hash: w.hash, Reader: pdfpage.Version})
			}
			return jobs.AtMost(fewTries, readErr)
		}
		// A scan waits for recognition, an empty text is "none", a
		// failure says why: storeText's rules, with no text to keep.
		return w.s.storeText(ctx, Loaded{}, w.hash, Extracted{Pages: pages}, readErr, false, start)
	}
	if err := w.flush(ctx); err != nil {
		return err
	}
	if _, err := w.tx.Exec(ctx, `UPDATE index_texts SET state = 'ready', reason = '', chars = $2, cut = false, read_ms = $3, read_at = now(), reader = $4
		WHERE hash = $1`, w.hash, int32(min(chars, math.MaxInt32)), int32(time.Since(start).Milliseconds()), pdfpage.Version); err != nil {
		return err
	}
	err := w.tx.Commit(ctx)
	w.tx = nil
	return err
}

// rollback ends the transaction unwritten (nothing when there is none).
func (w *partWriter) rollback(ctx context.Context) {
	if w.tx != nil {
		_ = w.tx.Rollback(ctx)
		w.tx = nil
	}
}

// hashOf is the SHA-256 of a document's bytes, read once in order and
// kept nowhere.
func hashOf(ctx context.Context, ld Loaded) ([]byte, error) {
	rc, err := ld.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// changedSince says whether a document is no longer as it was loaded
// (saved again, or gone): its source's word now against the etag read.
func (s *Service) changedSince(ctx context.Context, ld Loaded) (bool, error) {
	src := s.byKind[ld.Doc.Kind]
	if src == nil {
		return true, nil
	}
	now, err := src.Load(ctx, ld.Doc.Kind, ld.Doc.Ref)
	if errors.Is(err, ErrGone) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return now.Doc.Etag != ld.Doc.Etag || now.Doc.Size != ld.Doc.Size, nil
}

// Waiting for the server between rounds of a long read of the backlog:
// a second at a time, at most busyWaitMax for one document, so a book
// read during a busy hour still ends well inside its job's time.
const (
	busyWaitStep = time.Second
	busyWaitMax  = 2 * time.Minute
)

// between is what a streamed read runs between its rounds. The backlog's
// reads (Later) wait while the server is busy, as the lane makes the
// backlog wait before a job starts; a file a person just saved is read
// straight through, as its job would have started under load too.
func (s *Service) between(prio int) func(context.Context) error {
	if prio > Later || s.Jobs == nil {
		return nil
	}
	waited := time.Duration(0)
	return func(ctx context.Context) error {
		for waited < busyWaitMax {
			if busy, _ := s.Jobs.Busy(); !busy {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(busyWaitStep):
				waited += busyWaitStep
				// Not the document's own time (jobs.go, pace).
				paceOf(ctx).waited(busyWaitStep)
			}
		}
		return nil
	}
}

// storeText stores what reading a document gave under its hash: its
// parts when it has text, "none" waiting for recognition when it is a
// scan, the reason when it could not be read.
func (s *Service) storeText(ctx context.Context, ld Loaded, sum []byte, x Extracted, readErr error, cut bool, start time.Time) error {
	t := store.AddIndexTextParams{Hash: sum, State: "none"}
	if readErr != nil {
		t.State, t.Reason = "failed", shortReason(readErr)
	} else {
		text := stripFrontMatter(ld.Name, x.Text)
		capped := false
		if x.Pages == 0 {
			// A paged document (a PDF) is kept whole, every page; other
			// documents are cut at MaxChars.
			text, capped = keep(text)
		}
		words := len(strings.TrimSpace(text))
		switch {
		case x.Pages > 0 && words < scanChars*x.Pages:
			// A scan: whatever little text there is waits with the rest
			// for recognition.
			t.OcrWanted = true
		case words == 0:
		default:
			t.State, t.Chars, t.Cut = "ready", int32(len(text)), cut || capped
			t.ReadMs = int32(time.Since(start).Milliseconds())
			if x.Pages > 0 {
				t.Reader = pdfpage.Version // a PDF read whole in memory
			}
			return s.storeParts(ctx, t, text)
		}
	}
	t.ReadMs = int32(time.Since(start).Milliseconds())
	return s.q.AddIndexText(ctx, t)
}
