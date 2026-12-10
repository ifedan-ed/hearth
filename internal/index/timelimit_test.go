package index

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// How paceReader reads.
const (
	readAtOnce  = iota // one page of text, at once
	readNever          // waits for the job's time to run out
	readSteady         // twelve pages, one every 50 ms
	readStalled        // three pages, then waits for the time to run out
)

// paceReader reads a PDF as its mode says: a file made to read without
// end (and an honest one too large for any limit) never finishes; a long
// honest book takes longer than the base time and keeps giving pages.
type paceReader struct {
	scanReader
	mode  *atomic.Int32
	reads *atomic.Int32
}

var pageWords = strings.Repeat("The heron waits at the weir for the evening rise. ", 40)

func (r paceReader) ReadStream(ctx context.Context, _, _ string, _ Seekable, _ func(context.Context) error, page func(int, string) error) (int, error) {
	r.reads.Add(1)
	give := func(n int) error {
		for i := 1; i <= n; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
			if err := page(i, pageWords); err != nil {
				return err
			}
		}
		return nil
	}
	switch r.mode.Load() {
	case readNever:
		<-ctx.Done()
		return 0, ctx.Err()
	case readSteady:
		return 12, give(12)
	case readStalled:
		if err := give(3); err != nil {
			return 0, err
		}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return 1, page(1, pageWords)
}

// paceService is the index over ocrFiles with a paceReader, and the
// job's times made short: 200 ms, 100 ms more for each page stored.
func paceService(t *testing.T) (*Service, *ocrFiles, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	wasDoc, wasPage, wasText, wasMost := docTime, pageTime, textTime, docMost
	docTime, pageTime, textTime, docMost = 200*time.Millisecond, 100*time.Millisecond, 0, 5*time.Second
	t.Cleanup(func() { docTime, pageTime, textTime, docMost = wasDoc, wasPage, wasText, wasMost })
	pool := testenv.Postgres(t)
	log := slog.New(slog.DiscardHandler)
	src := &ocrFiles{files: map[string]ocrFile{}, sizes: map[string]int64{}}
	mode, reads := &atomic.Int32{}, &atomic.Int32{}
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, Reader: paceReader{mode: mode, reads: reads}})
	s.AddSource(src)
	s.Register()
	return s, src, mode, reads
}

func paceFile(src *ocrFiles, name string) json.RawMessage {
	src.files[name] = ocrFile{name: name, mime: "application/pdf", data: []byte("%PDF-" + name)}
	src.sizes[name] = 9
	payload, _ := json.Marshal(docJob{Kind: "file", Ref: name, Priority: Now})
	return payload
}

// TestDocumentPastItsTimeLimitFailsOnce: a document whose reading runs
// out of its time is failed at once, not tried again (the runner retries
// only what is not jobs.Permanent), and says why in the admin's list of
// problems, also when it was never indexed before. It is not left
// looking changed (the reconcile would queue it every six hours). Queued
// again (the file saved again, an admin's rebuild) it is read, and
// indexed when it can be. A shutdown is not a time limit: that job stays
// one to retry.
func TestDocumentPastItsTimeLimitFailsOnce(t *testing.T) {
	s, src, mode, reads := paceService(t)
	ctx := context.Background()
	payload := paceFile(src, "big.pdf")
	mode.Store(readNever)

	// The runner's own stop (a shutdown) is not the time limit.
	stopped, stop := context.WithCancel(ctx)
	time.AfterFunc(50*time.Millisecond, stop)
	if err := s.runDoc(stopped, payload); err == nil || jobs.IsPermanent(err) {
		t.Fatalf("a job stopped by a shutdown: %v (permanent %v)", err, jobs.IsPermanent(err))
	}

	// Its time runs out: at the base time, as it stores nothing.
	start := time.Now()
	err := s.runDoc(ctx, payload)
	if !jobs.IsPermanent(err) || !errors.Is(err, errTimeLimit) || time.Since(start) > 2*time.Second {
		t.Fatalf("past its time limit: %v (permanent %v) after %v", err, jobs.IsPermanent(err), time.Since(start))
	}
	s.docFailed(ctx, payload, err) // the runner's OnFail
	state, why := ocrDoc(t, s, "big.pdf")
	if state != StateFailed || !strings.Contains(why, "time limit") {
		t.Fatalf("recorded as %s: %q", state, why)
	}
	st, err := s.Status(ctx)
	if err != nil || st.Failed != 1 || len(st.Problems) != 1 || st.Problems[0].Path != "/big.pdf" || !strings.Contains(st.Problems[0].Reason, "time limit") {
		t.Fatalf("the admin's list: %+v %v", st.Problems, err)
	}
	// Recorded under the file's version as it is: not stale to a reconcile.
	ld, _ := src.Load(ctx, "file", "big.pdf")
	var etag string
	if err := s.Pool.QueryRow(ctx, `SELECT etag FROM index_docs WHERE ref = 'big.pdf'`).Scan(&etag); err != nil || etag != ld.Doc.Etag {
		t.Fatalf("version recorded %q, the file's %q (%v)", etag, ld.Doc.Etag, err)
	}

	// One that stores a few pages and then stalls ends too, a little
	// later: pages earn time, a stall earns none.
	stalled := paceFile(src, "stalled.pdf")
	mode.Store(readStalled)
	start = time.Now()
	if err := s.runDoc(ctx, stalled); !errors.Is(err, errTimeLimit) || time.Since(start) > 3*time.Second {
		t.Fatalf("stalled after three pages: %v after %v", err, time.Since(start))
	}
	if state, _ := ocrDoc(t, s, "stalled.pdf"); state != StateFailed {
		t.Fatalf("stalled: %s", state)
	}

	// Queued again when it can be read (an honest file after a rebuild,
	// or saved again): read and indexed.
	mode.Store(readAtOnce)
	before := reads.Load()
	if err := s.runDoc(ctx, payload); err != nil {
		t.Fatal(err)
	}
	if state, why := ocrDoc(t, s, "big.pdf"); state != StateReady || why != "" || reads.Load() != before+1 {
		t.Fatalf("queued again: %s %q after %d readings", state, why, reads.Load()-before)
	}
}

// TestLongBookEarnsItsTime: a book that takes three times the base time
// and gives a page all the while is read to its end: every page stored
// adds to the job's time.
func TestLongBookEarnsItsTime(t *testing.T) {
	s, src, mode, _ := paceService(t)
	payload := paceFile(src, "long.pdf")
	mode.Store(readSteady)
	start := time.Now()
	if err := s.runDoc(context.Background(), payload); err != nil {
		t.Fatalf("after %v: %v", time.Since(start), err)
	}
	if took := time.Since(start); took < 3*docTime {
		t.Fatalf("read in %v: not longer than the base time, the test shows nothing", took)
	}
	last, err := s.LastPage(context.Background(), Viewer{}, "file", "long.pdf")
	if state, _ := ocrDoc(t, s, "long.pdf"); state != StateReady || err != nil || last != 12 {
		t.Fatalf("%s, last page %d (%v)", state, last, err)
	}
}

// TestFailedRereadKeepsTheTextItHad: a book stored cut (before paged
// documents were kept whole) whose reading again runs out of time stays
// ready and searchable with the text it had, and one already left failed
// that way (the live server's, 2026-12-10) is put back; both are queued
// again by the next start's backfill, and read whole when they can be.
func TestFailedRereadKeepsTheTextItHad(t *testing.T) {
	s, src, mode, _ := paceService(t)
	ctx := context.Background()
	payload := paceFile(src, "cut.pdf")
	if err := s.runDoc(ctx, payload); err != nil {
		t.Fatal(err)
	}
	// As the old reading left it: cut; and as three timeouts left it: failed.
	if _, err := s.Pool.Exec(ctx, `UPDATE index_texts SET cut = true`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE index_docs SET state = 'failed', reason = 'context deadline exceeded'`); err != nil {
		t.Fatal(err)
	}
	found := func() int {
		t.Helper()
		in, err := s.Within(ctx, Viewer{}, "file", "cut.pdf", "heron", 5)
		if err != nil {
			t.Fatal(err)
		}
		return len(in.Passages)
	}
	if found() != 0 {
		t.Fatal("a failed document was searched: the test shows nothing")
	}
	queued := func() int {
		t.Helper()
		if _, err := s.Pool.Exec(ctx, `DELETE FROM jobs`); err != nil {
			t.Fatal(err)
		}
		if err := s.queueCutBooks(ctx); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1`, kindDoc).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if queued() != 1 {
		t.Fatal("a failed cut book is not queued by the backfill")
	}
	// Read again, and out of time again.
	mode.Store(readNever)
	err := s.runDoc(ctx, payload)
	if !errors.Is(err, errTimeLimit) {
		t.Fatal(err)
	}
	s.docFailed(ctx, payload, err)
	if state, why := ocrDoc(t, s, "cut.pdf"); state != StateReady || why != "" || found() == 0 {
		t.Fatalf("after a reading again that ran out of time: %s %q, %d passages found", state, why, found())
	}
	if queued() != 1 {
		t.Fatal("still cut, and not queued by the next backfill")
	}
	// When it can be read: whole, no longer cut, not queued again.
	mode.Store(readSteady)
	if err := s.runDoc(ctx, payload); err != nil {
		t.Fatal(err)
	}
	last, _ := s.LastPage(ctx, Viewer{}, "file", "cut.pdf")
	var cut bool
	if err := s.Pool.QueryRow(ctx, `SELECT t.cut FROM index_docs d JOIN index_texts t ON t.hash = d.hash WHERE d.ref = 'cut.pdf'`).Scan(&cut); err != nil || cut || last != 12 || queued() != 0 {
		t.Fatalf("read whole: cut %v, last page %d, queued %d (%v)", cut, last, queued(), err)
	}
}
