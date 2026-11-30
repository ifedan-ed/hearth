package index

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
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
// already, its text from the reader.
func (s *Service) streamText(ctx context.Context, ld Loaded, prio int) ([]byte, error) {
	start := time.Now()
	sum, err := hashOf(ctx, ld)
	if err != nil {
		return nil, err
	}
	if _, err := s.q.IndexText(ctx, sum); err == nil {
		return sum, nil // a copy: read once already
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	x, readErr := s.Reader.ReadStream(ctx, ld.Name, ld.Doc.Mime, ld.Seek, s.between(prio))
	if readErr != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if changed, err := s.changedSince(ctx, ld); err != nil || changed {
		if err == nil {
			err = errChangedWhileRead
		}
		return nil, err
	}
	// Every page was read, so the text is cut only where keep cuts it.
	return sum, s.storeText(ctx, ld, sum, x, readErr, false, start)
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
		text, capped := keep(text)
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
			return s.storeParts(ctx, t, text)
		}
	}
	t.ReadMs = int32(time.Since(start).Milliseconds())
	return s.q.AddIndexText(ctx, t)
}
