package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// Text recognition's flow against a real Postgres, with a made-up source
// (files held in memory, never written by the index) and a recogniser
// that answers from a script: a scan is read a page a job, its progress
// shown, its text made findable after the last page; a picture with no
// words has none; a file that cannot be read at all is failed with the
// reason, a page that cannot is left out; switched off, nothing is
// read.

// ocrFiles is the made-up source: documents by ref, their bytes and
// type.
type ocrFiles struct {
	mu    sync.Mutex
	files map[string]ocrFile
	// sizes, by ref, are sizes the source claims (a "300 MB" scan made
	// of a few bytes); such a file's bytes are read in place (Seek).
	sizes map[string]int64
	reads int // bytes opened, to see recognition read through Load
	// loading, when set, is called at every Load, before it answers.
	loading func(ref string)
}

type ocrFile struct {
	name, mime string
	data       []byte
}

// bytesSeek is bytes as a Seekable.
type bytesSeek []byte

func (b bytesSeek) Open(context.Context) (io.ReadSeekCloser, error) {
	return struct {
		*bytes.Reader
		io.Closer
	}{bytes.NewReader(b), io.NopCloser(nil)}, nil
}
func (b bytesSeek) Size() int64 { return int64(len(b)) }

func (*ocrFiles) Kinds() []string   { return []string{"file"} }
func (*ocrFiles) Register(*Service) {}
func (f *ocrFiles) Load(_ context.Context, kind, ref string) (Loaded, error) {
	if f.loading != nil {
		f.loading(ref)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.files[ref]
	if !ok {
		return Loaded{}, ErrGone
	}
	sum := sha256.Sum256(x.data)
	etag := hex.EncodeToString(sum[:8])
	ld := Loaded{Doc: Doc{Kind: kind, Ref: ref, Scope: "home:1", Dirs: []int64{1}, Title: x.name, Path: "/" + x.name, Mime: x.mime,
		Size: int64(len(x.data)), Etag: etag, Date: time.Unix(1_700_000_000, 0)}, Name: x.name, Picture: strings.HasPrefix(x.mime, "image/")}
	if ld.Picture {
		ld.Hash = sum[:]
	}
	ld.Open = func(context.Context) (io.ReadCloser, error) {
		f.mu.Lock()
		f.reads++
		f.mu.Unlock()
		return io.NopCloser(bytes.NewReader(x.data)), nil
	}
	if n := f.sizes[ref]; n > 0 {
		ld.Doc.Size, ld.Seek = n, bytesSeek(x.data)
	}
	return ld, nil
}
func (*ocrFiles) Areas(context.Context, Viewer) ([]Area, error) {
	return []Area{{Scope: "home:1"}}, nil
}
func (*ocrFiles) Within(context.Context, Viewer, string) (Area, error) {
	return Area{Scope: "home:1"}, nil
}
func (*ocrFiles) Check(_ context.Context, _ Viewer, docs []Candidate) (map[int64]Shown, error) {
	out := map[int64]Shown{}
	for _, d := range docs {
		out[d.ID] = Shown{Title: d.Ref, Path: "/" + d.Ref}
	}
	return out, nil
}
func (*ocrFiles) Backfill(context.Context, bool) error { return nil }
func (*ocrFiles) Reconcile(context.Context) error      { return nil }

// scanReader stands for the PDF reader: every PDF is a scan (pages, no
// text), as the real reader finds a scan. A PDF its source reads in place
// is streamed, as the real reader streams PDFs, and its pages are cut out
// one at a time (alone counts them).
type scanReader struct{ alone *atomic.Int32 }

func (scanReader) Supported(name, _ string) bool { return strings.HasSuffix(name, ".pdf") }
func (scanReader) Plain(string, string) bool     { return false }
func (scanReader) Read(_ context.Context, _, _ string, data []byte) (Extracted, error) {
	return Extracted{Text: "", Pages: bytes.Count(data, []byte("|")) + 1}, nil
}
func (scanReader) Streams(name, _ string) bool { return strings.HasSuffix(name, ".pdf") }
func (r scanReader) ReadStream(ctx context.Context, name, mime string, src Seekable, _ func(context.Context) error, _ func(int, string) error) (int, error) {
	rc, err := src.Open(ctx)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return 0, err
	}
	x, err := r.Read(ctx, name, mime, data)
	return x.Pages, err
}
func (r scanReader) PageAlone(ctx context.Context, _, _ string, src Seekable, n int) ([]byte, int, error) {
	rc, err := src.Open(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, 0, err
	}
	pages := strings.Split(string(data), "|")
	if n < 1 || n > len(pages) {
		return nil, len(pages), errors.New("no such page")
	}
	if r.alone != nil {
		r.alone.Add(1)
	}
	return []byte(pages[n-1]), len(pages), nil
}

// scripted is the recogniser: a file's pages are its bytes split at "|",
// a page that reads "FAIL" fails, and the calls are counted. model is
// what Choose answers ("" is small); prefix goes before every page's
// words, so a reading again can be told from the first.
type scripted struct {
	mu     sync.Mutex
	calls  int
	model  string
	prefix string
	fail   bool // every page fails
	// whole is the most pages one call was handed at once.
	whole int
}

func (r *scripted) set(model, prefix string, fail bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.model, r.prefix, r.fail = model, prefix, fail
}

func (r *scripted) Choose() (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.model == "" {
		return "small", ""
	}
	return r.model, "busy"
}

var errUnreadable = errors.New("the page could not be read")

// read is how many pages were asked for so far.
func (r *scripted) read() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *scripted) Recognise(_ context.Context, _, _ string, data []byte, n int, model string) (Reading, error) {
	r.mu.Lock()
	r.calls++
	prefix, fail := r.prefix, r.fail
	pages := strings.Split(string(data), "|")
	r.whole = max(r.whole, len(pages))
	r.mu.Unlock()
	if n < 1 || n > len(pages) {
		return Reading{}, errors.New("no such page")
	}
	if pages[n-1] == "FAIL" || fail {
		return Reading{}, errUnreadable
	}
	return Reading{Text: prefix + pages[n-1], Pages: len(pages), Model: model}, nil
}

func ocrService(t *testing.T) (*Service, *ocrFiles, *scripted) {
	t.Helper()
	s, src, rec, _ := ocrServiceAlone(t)
	return s, src, rec
}

// ocrServiceAlone is ocrService with the count of pages cut out alone.
func ocrServiceAlone(t *testing.T) (*Service, *ocrFiles, *scripted, *atomic.Int32) {
	t.Helper()
	alone := &atomic.Int32{}
	pool := testenv.Postgres(t)
	log := slog.New(slog.DiscardHandler)
	src := &ocrFiles{files: map[string]ocrFile{}}
	rec := &scripted{}
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, Reader: scanReader{alone: alone}, OCR: rec})
	s.AddSource(src)
	s.Register()
	return s, src, rec, alone
}

// doc is a document's state and reason.
func ocrDoc(t *testing.T, s *Service, ref string) (string, string) {
	t.Helper()
	d, err := s.q.IndexDoc(context.Background(), store.IndexDocParams{Kind: "file", Ref: ref})
	if err != nil {
		t.Fatalf("%s: %v", ref, err)
	}
	return d.State, d.Reason
}

// ocrQueued are the keys of the recognition jobs waiting.
func ocrQueued(t *testing.T, s *Service) []string {
	t.Helper()
	rows, err := s.Pool.Query(context.Background(), `SELECT key FROM jobs WHERE kind = 'index.ocr' AND state = 'pending' ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		out = append(out, k[len(k)-2:])
	}
	return out
}

// runQueued runs every waiting recognition job, as the lane would,
// until none is left; each job is removed as the runner's Forget does.
func runQueued(t *testing.T, s *Service) {
	t.Helper()
	ctx := context.Background()
	for range 50 {
		var id int64
		var payload json.RawMessage
		err := s.Pool.QueryRow(ctx, `DELETE FROM jobs WHERE id = (SELECT id FROM jobs WHERE kind = 'index.ocr' AND state = 'pending' ORDER BY id LIMIT 1)
			RETURNING id, payload`).Scan(&id, &payload)
		if err != nil {
			return // none left
		}
		if err := s.runOCR(ctx, payload); err != nil {
			s.ocrFailed(ctx, payload, err) // as if its attempts ran out
		}
	}
	t.Fatal("recognition never ended")
}

func TestRecognitionReadsPagesIntoTheIndex(t *testing.T) {
	s, src, rec := ocrService(t)
	ctx := context.Background()
	src.files["scan.pdf"] = ocrFile{"scan.pdf", "application/pdf", []byte("Discharge letter|amoxicillin 500 mg|follow up in two weeks")}
	src.files["photo.jpg"] = ocrFile{"photo.jpg", "image/jpeg", []byte("")}
	src.files["copy.pdf"] = src.files["scan.pdf"] // the same bytes: read once
	for _, ref := range []string{"scan.pdf", "photo.jpg", "copy.pdf"} {
		if err := s.IndexNow(ctx, "file", ref); err != nil {
			t.Fatal(err)
		}
		if st, why := ocrDoc(t, s, ref); st != StateWaiting || why != reasonNoText {
			t.Fatalf("%s before: %s %q", ref, st, why)
		}
	}
	// Page 1 of each text is queued once, whoever found it.
	if q := ocrQueued(t, s); len(q) != 2 || q[0] != ":1" || q[1] != ":1" {
		t.Fatalf("queued: %v", q)
	}
	st, err := s.Status(ctx)
	if err != nil || st.ToRecognise != 3 || st.PagesRead != 0 || !st.OCRPossible {
		t.Fatalf("status before: %+v %v", st, err)
	}

	// One page of the scan: its progress is the documents' reason, and
	// the next page is queued.
	if err := s.RecognisePage(ctx, sha(src.files["scan.pdf"].data)); err != nil {
		t.Fatal(err)
	}
	if st, why := ocrDoc(t, s, "copy.pdf"); st != StateWaiting || why != "text recognition: page 1 of 3" {
		t.Fatalf("after page 1: %s %q", st, why)
	}
	runQueued(t, s)
	if rec.calls != 4 { // three pages and the photo
		t.Fatalf("recognised %d pages, want 4", rec.calls)
	}

	// Findable, by its words, each page under its own heading; the copy
	// shares the text. Recognition finished the texts and indexed their
	// documents again, as their own index jobs (run here).
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	if err := s.IndexNow(ctx, "file", "copy.pdf"); err != nil {
		t.Fatal(err)
	}
	if err := s.IndexNow(ctx, "file", "photo.jpg"); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"scan.pdf", "copy.pdf"} {
		if st, why := ocrDoc(t, s, ref); st != StateReady || why != "" {
			t.Fatalf("%s after: %s %q", ref, st, why)
		}
	}
	if st, why := ocrDoc(t, s, "photo.jpg"); st != StateSkipped || why != reasonNothing {
		t.Fatalf("a photo with no words: %s %q", st, why)
	}
	parts, err := s.q.IndexPartsOf(ctx, sha(src.files["scan.pdf"].data))
	if err != nil || len(parts) == 0 {
		t.Fatalf("parts: %v %v", parts, err)
	}
	var all strings.Builder
	for _, p := range parts {
		all.WriteString(p.Heading + "\n" + p.Body + "\n")
	}
	for _, want := range []string{"Page 2", "amoxicillin 500 mg", "follow up in two weeks"} {
		if !strings.Contains(all.String(), want) {
			t.Fatalf("the text lacks %q: %s", want, all.String())
		}
	}
	tx, err := s.q.IndexText(ctx, sha(src.files["scan.pdf"].data))
	if err != nil || !tx.Ocr || tx.OcrWanted || tx.State != "ready" {
		t.Fatalf("text row: %+v %v", tx, err)
	}
	var left int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM index_ocr_pages`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("pages left behind: %d %v", left, err)
	}
	st, err = s.Status(ctx)
	if err != nil || st.ToRecognise != 0 || st.Recognised != 2 {
		t.Fatalf("status after: %+v %v", st, err)
	}
	// A job queued again for a finished text reads nothing.
	before := rec.calls
	if err := s.queueOCR(ctx, sha(src.files["scan.pdf"].data), 2, Later); err != nil {
		t.Fatal(err)
	}
	runQueued(t, s)
	if rec.calls != before {
		t.Fatal("a finished text was read again")
	}
}

// A scan larger than the 40 MB a file is held whole to is indexed (no
// longer skipped as too large) and recognised a page at a time, each page
// cut out of the file alone, so neither this process nor the engine is
// ever handed the whole file.
func TestRecognitionOfALargeScanTakesAPageAtATime(t *testing.T) {
	s, src, rec, alone := ocrServiceAlone(t)
	ctx := context.Background()
	data := []byte("Operating manual|chapter two: the pump|index of parts")
	src.files["manual.pdf"] = ocrFile{"manual.pdf", "application/pdf", data}
	src.sizes = map[string]int64{"manual.pdf": 300 << 20}
	if err := s.IndexNow(ctx, "file", "manual.pdf"); err != nil {
		t.Fatal(err)
	}
	if st, why := ocrDoc(t, s, "manual.pdf"); st != StateWaiting || why != reasonNoText {
		t.Fatalf("before: %s %q", st, why)
	}
	if err := s.RecognisePage(ctx, sha(data)); err != nil {
		t.Fatal(err)
	}
	// The file's page count, not the one page the engine saw.
	if _, why := ocrDoc(t, s, "manual.pdf"); why != "text recognition: page 1 of 3" {
		t.Fatalf("after page 1: %q", why)
	}
	runQueued(t, s)
	if err := s.IndexNow(ctx, "file", "manual.pdf"); err != nil {
		t.Fatal(err)
	}
	if st, why := ocrDoc(t, s, "manual.pdf"); st != StateReady {
		t.Fatalf("after: %s %q", st, why)
	}
	if alone.Load() != 3 || rec.whole != 1 {
		t.Fatalf("pages cut out alone: %d; most pages handed at once: %d", alone.Load(), rec.whole)
	}
	parts, _ := s.q.IndexPartsOf(ctx, sha(data))
	var all strings.Builder
	for _, p := range parts {
		all.WriteString(p.Heading + "\n" + p.Body)
	}
	for _, want := range []string{"Page 3", "chapter two: the pump", "index of parts"} {
		if !strings.Contains(all.String(), want) {
			t.Fatalf("the text lacks %q: %s", want, all.String())
		}
	}
}

func TestRecognitionFailures(t *testing.T) {
	s, src, _ := ocrService(t)
	ctx := context.Background()
	// The first page cannot be read: the file is failed, with the reason.
	src.files["broken.pdf"] = ocrFile{"broken.pdf", "application/pdf", []byte("FAIL|never read")}
	// A later page cannot: it is left out and the rest are read.
	src.files["torn.pdf"] = ocrFile{"torn.pdf", "application/pdf", []byte("first page words|FAIL|last page words")}
	for _, ref := range []string{"broken.pdf", "torn.pdf"} {
		if err := s.IndexNow(ctx, "file", ref); err != nil {
			t.Fatal(err)
		}
	}
	runQueued(t, s)
	for _, ref := range []string{"broken.pdf", "torn.pdf"} {
		if err := s.IndexNow(ctx, "file", ref); err != nil {
			t.Fatal(err)
		}
	}
	if st, why := ocrDoc(t, s, "broken.pdf"); st != StateFailed || !strings.Contains(why, errUnreadable.Error()) {
		t.Fatalf("broken: %s %q", st, why)
	}
	if st, _ := ocrDoc(t, s, "torn.pdf"); st != StateReady {
		t.Fatalf("torn: %s", st)
	}
	parts, _ := s.q.IndexPartsOf(ctx, sha(src.files["torn.pdf"].data))
	if len(parts) == 0 || !strings.Contains(parts[len(parts)-1].Body, "last page words") {
		t.Fatalf("torn's text: %+v", parts)
	}
}

// TestRetryFailedRecognition: `hearth index ocr-retry` after the cause of
// a failure is fixed (2026-12-04: 22 pages failed out of memory). A text
// whose recognition failed for good waits again from page 1 and is read;
// one too large to read stays failed.
func TestRetryFailedRecognition(t *testing.T) {
	s, src, rec := ocrService(t)
	ctx := context.Background()
	src.files["scan.pdf"] = ocrFile{"scan.pdf", "application/pdf", []byte("page one words|page two words")}
	rec.set("", "", true) // the reader crashes on every page
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	runQueued(t, s)
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil { // the index job requeueHolders queued
		t.Fatal(err)
	}
	if st, _ := ocrDoc(t, s, "scan.pdf"); st != StateFailed {
		t.Fatalf("before the fix: %s", st)
	}
	// A text failed as too large: left alone.
	big := sha([]byte("too big"))
	if err := s.q.AddIndexText(ctx, store.AddIndexTextParams{Hash: big, State: "failed", Reason: "text recognition: " + reasonTooBig}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE index_texts SET ocr = true WHERE hash = $1`, big); err != nil {
		t.Fatal(err)
	}

	rec.set("", "", false) // the fix is deployed
	n, err := s.RetryFailedOCR(ctx)
	if err != nil || n != 1 {
		t.Fatalf("retried %d, %v; want 1", n, err)
	}
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil { // the index job the retry queued
		t.Fatal(err)
	}
	if st, _ := ocrDoc(t, s, "scan.pdf"); st != StateWaiting {
		t.Fatalf("after the retry: %s, want waiting", st)
	}
	if q := ocrQueued(t, s); len(q) != 1 || q[0] != ":1" {
		t.Fatalf("queued %v, want page 1", q)
	}
	runQueued(t, s)
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	if st, _ := ocrDoc(t, s, "scan.pdf"); st != StateReady {
		t.Fatalf("read again: %s", st)
	}
	parts, _ := s.q.IndexPartsOf(ctx, sha(src.files["scan.pdf"].data))
	if len(parts) == 0 || !strings.Contains(parts[len(parts)-1].Body, "page two words") {
		t.Fatalf("text after the retry: %+v", parts)
	}
	if tb, err := s.q.IndexText(ctx, big); err != nil || tb.State != "failed" || tb.OcrWanted {
		t.Fatalf("too large: %+v %v", tb, err)
	}
	// Nothing failed is left: a second retry finds none.
	if n, err := s.RetryFailedOCR(ctx); err != nil || n != 0 {
		t.Fatalf("second retry %d, %v", n, err)
	}
}

func TestRecognitionSwitchedOff(t *testing.T) {
	s, src, rec := ocrService(t)
	ctx := context.Background()
	set, err := s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !set.OCR || set.OCRRateDay != 4 || set.OCRRateNight != 60 {
		t.Fatalf("defaults: %+v", set)
	}
	set.OCR = false
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	src.files["scan.pdf"] = ocrFile{"scan.pdf", "application/pdf", []byte("words")}
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	if st, why := ocrDoc(t, s, "scan.pdf"); st != StateWaiting || why != reasonNoOCR {
		t.Fatalf("off: %s %q", st, why)
	}
	if q := ocrQueued(t, s); len(q) != 0 {
		t.Fatalf("queued while off: %v", q)
	}
	if err := s.RecognisePage(ctx, sha(src.files["scan.pdf"].data)); err != nil || rec.calls != 0 {
		t.Fatalf("read while off: %d %v", rec.calls, err)
	}
	// On again: what waits is queued at once, says so, and is read.
	set.OCR = true
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if q := ocrQueued(t, s); len(q) != 1 {
		t.Fatalf("queued when on: %v", q)
	}
	if st, why := ocrDoc(t, s, "scan.pdf"); st != StateWaiting || why != reasonNoText {
		t.Fatalf("on, waiting: %s %q", st, why)
	}
	runQueued(t, s)
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	if st, _ := ocrDoc(t, s, "scan.pdf"); st != StateReady {
		t.Fatalf("on: %s", st)
	}
}

func sha(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}

// A scan saved now is read ahead of a long backlog: the backlog's pages
// are held to the admin's rate (one a minute here), the new file's go in
// at PriorityNormal, which the lane runs first and the rate does not
// hold. A scan a person attaches to a question (HurryOCR) goes ahead of
// the backlog too. Run through the real job runner and its lane.
func TestRecognitionNewFilesGoAheadOfTheBacklog(t *testing.T) {
	s, src, rec := ocrService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	set, err := s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.OCRRateDay, set.OCRRateNight = 1, 1
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	const backlog = 40
	for i := range backlog {
		ref := "old-" + strconv.Itoa(i) + ".pdf"
		src.files[ref] = ocrFile{ref, "application/pdf", []byte("old page " + strconv.Itoa(i) + "|its second page")}
		if err := s.indexNow(ctx, "file", ref, Later); err != nil {
			t.Fatal(err)
		}
	}
	src.files["new.pdf"] = ocrFile{"new.pdf", "application/pdf", []byte("a fresh scan|of two pages")}
	if err := s.IndexNow(ctx, "file", "new.pdf"); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Jobs.Run(ctx) }()
	ready := func(ref string) bool {
		var state string
		_ = s.Pool.QueryRow(ctx, `SELECT t.state FROM index_texts t JOIN index_docs d ON d.hash = t.hash WHERE d.ref = $1 AND NOT t.ocr_wanted`, ref).Scan(&state)
		return state == "ready"
	}
	deadline := time.Now().Add(20 * time.Second)
	for !ready("new.pdf") {
		if time.Now().After(deadline) {
			t.Fatalf("the new scan waited behind the backlog (%d pages read)", rec.read())
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Both of its pages, and at most the rate's one backlog page.
	if rec.read() > 3 {
		t.Fatalf("%d pages read: the backlog was not held to its rate", rec.read())
	}
	// Attached to a question: an old scan goes ahead too.
	hurried, err := s.HurryOCR(ctx, "file", "old-17.pdf")
	if err != nil || !hurried {
		t.Fatalf("hurry: %v %v", hurried, err)
	}
	deadline = time.Now().Add(20 * time.Second)
	for !ready("old-17.pdf") {
		if time.Now().After(deadline) {
			t.Fatalf("the attached scan waited behind the backlog (%d pages read)", rec.read())
		}
		time.Sleep(100 * time.Millisecond)
	}
	if done, err := s.HurryOCR(ctx, "file", "new.pdf"); err != nil || done {
		t.Fatalf("hurrying a text already read: %v %v", done, err)
	}
}

// readers are the models that read a text's pages, as kept.
func readers(t *testing.T, s *Service, data []byte) []string {
	t.Helper()
	tx, err := s.q.IndexText(context.Background(), sha(data))
	if err != nil {
		t.Fatal(err)
	}
	return tx.OcrModels
}

// partsText is a text's parts joined.
func partsText(t *testing.T, s *Service, data []byte) string {
	t.Helper()
	parts, err := s.q.IndexPartsOf(context.Background(), sha(data))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Heading + "\n" + p.Body + "\n")
	}
	return b.String()
}

// Each page keeps the model that read it: small as a rule, tiny while
// the server was busy.
func TestRecognitionKeepsEachPagesModel(t *testing.T) {
	s, src, rec := ocrService(t)
	ctx := context.Background()
	data := []byte("first|second|third")
	src.files["scan.pdf"] = ocrFile{"scan.pdf", "application/pdf", data}
	if err := s.IndexNow(ctx, "file", "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecognisePage(ctx, sha(data)); err != nil {
		t.Fatal(err)
	}
	rec.set("tiny", "", false)
	if err := s.RecognisePage(ctx, sha(data)); err != nil {
		t.Fatal(err)
	}
	rec.set("", "", false)
	runQueued(t, s)
	if got := strings.Join(readers(t, s, data), ","); got != "small,tiny,small" {
		t.Fatalf("readers: %s", got)
	}
}

// Texts read by another reader than small are read again, after the
// backlog and only with small: the old text is found until the new one
// replaces it, all at once; busy or failing, the reading again is given
// up, the old text kept, and tried a day later.
func TestRecognitionReadsOlderReadingsAgain(t *testing.T) {
	s, src, rec := ocrService(t)
	ctx := context.Background()
	old := []byte("discharge letter|second page")
	src.files["old.pdf"] = ocrFile{"old.pdf", "application/pdf", old}
	rec.set("", "OLD ", false)
	if err := s.IndexNow(ctx, "file", "old.pdf"); err != nil {
		t.Fatal(err)
	}
	runQueued(t, s)
	if err := s.IndexNow(ctx, "file", "old.pdf"); err != nil {
		t.Fatal(err)
	}
	// As the migration left a text read before 2026-11-28.
	if _, err := s.Pool.Exec(ctx, `UPDATE index_texts SET ocr_models = '{ocrs,ocrs}'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE index_docs SET vec_model = 'm'`); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status(ctx)
	if err != nil || st.ToReread != 2 {
		t.Fatalf("to read again: %+v %v", st, err)
	}

	// A text waiting for its first reading goes first: nothing is read
	// again meanwhile.
	fresh := []byte("a new scan")
	src.files["fresh.pdf"] = ocrFile{"fresh.pdf", "application/pdf", fresh}
	if err := s.IndexNow(ctx, "file", "fresh.pdf"); err != nil {
		t.Fatal(err)
	}
	if err := s.SweepOCR(ctx); err != nil {
		t.Fatal(err)
	}
	if tx, _ := s.q.IndexText(ctx, sha(old)); tx.OcrAgain {
		t.Fatal("read again while a first reading waits")
	}
	runQueued(t, s)

	// Busy: nothing starts.
	rec.set("tiny", "NEW ", false)
	if err := s.SweepOCR(ctx); err != nil {
		t.Fatal(err)
	}
	if tx, _ := s.q.IndexText(ctx, sha(old)); tx.OcrAgain {
		t.Fatal("read again with the server busy")
	}

	// Room: it starts at the rework priority, below the backlog.
	rec.set("", "NEW ", false)
	if err := s.SweepOCR(ctx); err != nil {
		t.Fatal(err)
	}
	var prio int
	if err := s.Pool.QueryRow(ctx, `SELECT priority FROM jobs WHERE kind = 'index.ocr' AND state = 'pending'`).Scan(&prio); err != nil || prio != jobs.PriorityRework {
		t.Fatalf("priority %d %v", prio, err)
	}
	if st, _ := s.Status(ctx); st.ToRecognise != 0 {
		t.Fatalf("a reading again counted as waiting: %+v", st)
	}
	// Halfway, the old text is still the one found.
	if err := s.RecognisePage(ctx, sha(old)); err != nil {
		t.Fatal(err)
	}
	if got := partsText(t, s, old); !strings.Contains(got, "OLD discharge") || strings.Contains(got, "NEW") {
		t.Fatalf("halfway: %s", got)
	}
	if st, _ := ocrDoc(t, s, "old.pdf"); st != StateReady {
		t.Fatalf("halfway the document is %s", st)
	}
	runQueued(t, s)
	got := partsText(t, s, old)
	if !strings.Contains(got, "NEW discharge") || !strings.Contains(got, "NEW second page") || strings.Contains(got, "OLD") {
		t.Fatalf("after: %s", got)
	}
	if r := strings.Join(readers(t, s, old), ","); r != "small,small" {
		t.Fatalf("readers after: %s", r)
	}
	var vec string
	if err := s.Pool.QueryRow(ctx, `SELECT vec_model FROM index_docs WHERE ref = 'old.pdf'`).Scan(&vec); err != nil || vec != "" {
		t.Fatalf("its vectors are not made again: %q %v", vec, err)
	}
	if st, _ := s.Status(ctx); st.ToReread != 0 {
		t.Fatalf("still to read again: %+v", st)
	}

	// Given up: busy halfway, or a page failing. The old text stays and
	// is not tried again within the day.
	for _, c := range []struct {
		what  string
		model string
		fail  bool
	}{{"busy", "tiny", false}, {"failing", "", true}} {
		if _, err := s.Pool.Exec(ctx, `UPDATE index_texts SET ocr_models = '{ocrs,ocrs}', ocr_reread_at = NULL WHERE hash = $1`, sha(old)); err != nil {
			t.Fatal(err)
		}
		rec.set("", "LATER ", false)
		if err := s.SweepOCR(ctx); err != nil {
			t.Fatal(err)
		}
		rec.set(c.model, "LATER ", c.fail)
		runQueued(t, s)
		tx, err := s.q.IndexText(ctx, sha(old))
		if err != nil || tx.OcrAgain || tx.OcrWanted || tx.OcrRereadAt == nil {
			t.Fatalf("%s: not given up: %+v %v", c.what, tx, err)
		}
		if got := partsText(t, s, old); !strings.Contains(got, "NEW discharge") || strings.Contains(got, "LATER") {
			t.Fatalf("%s: the text changed: %s", c.what, got)
		}
		rec.set("", "LATER ", false)
		if err := s.SweepOCR(ctx); err != nil {
			t.Fatal(err)
		}
		if tx, _ := s.q.IndexText(ctx, sha(old)); tx.OcrAgain {
			t.Fatalf("%s: tried again within the day", c.what)
		}
	}
}

// TestRecognitionOverBeforeItsDocument: a picture is recognised while the
// job that indexed it is still at its end. What recognition then asks for
// (the document indexed again) is merged into that running job, which has
// to notice: the picture stayed waiting for ever, its words never found.
func TestRecognitionOverBeforeItsDocument(t *testing.T) {
	s, src, _ := ocrService(t)
	ctx, stop := context.WithCancel(context.Background())
	src.files["note.png"] = ocrFile{"note.png", "image/png", []byte("surfactant")}
	count := func(sql string) (n int) {
		if err := s.Pool.QueryRow(ctx, sql).Scan(&n); err != nil && ctx.Err() == nil {
			t.Error(err)
		}
		return n
	}
	wait := func(what string, cond func() bool) {
		for end := time.Now().Add(30 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("never happened: %s", what)
				return
			}
		}
	}
	// Once the document is stored, its job's next look at the source
	// waits until recognition is over and has asked for it again.
	var held atomic.Bool
	src.loading = func(string) {
		if count(`SELECT count(*) FROM index_docs WHERE state = 'waiting'`) == 1 &&
			count(`SELECT count(*) FROM jobs WHERE kind = 'index.ocr' AND state = 'running'`) == 0 && held.CompareAndSwap(false, true) {
			wait("the picture recognised", func() bool {
				return count(`SELECT count(*) FROM index_texts WHERE ocr AND NOT ocr_wanted`) == 1 &&
					count(`SELECT count(*) FROM jobs WHERE kind = 'index.ocr'`) == 0
			})
		}
	}
	if err := s.Queue(ctx, []Ref{{Kind: "file", Ref: "note.png"}}, Now); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = s.Jobs.Run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	wait("the picture ready", func() bool { return count(`SELECT count(*) FROM index_docs WHERE state = 'ready'`) == 1 })
}

// TestSweepFindsRecognisedButWaiting: documents left waiting though their
// text was recognised (before the fix above) are indexed again by the
// sweep.
func TestSweepFindsRecognisedButWaiting(t *testing.T) {
	s, src, _ := ocrService(t)
	ctx := context.Background()
	src.files["note.png"] = ocrFile{"note.png", "image/png", []byte("surfactant")}
	if err := s.IndexNow(ctx, "file", "note.png"); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("surfactant"))
	if err := s.RecognisePage(ctx, sum[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}
	if state, _ := ocrDoc(t, s, "note.png"); state != StateWaiting {
		t.Fatalf("before the sweep: %s", state)
	}
	if err := s.SweepOCR(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'index.doc' AND key = 'file:note.png'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("queued by the sweep: %d %v", n, err)
	}
	if err := s.IndexNow(ctx, "file", "note.png"); err != nil {
		t.Fatal(err)
	}
	if state, _ := ocrDoc(t, s, "note.png"); state != StateReady {
		t.Fatalf("after it: %s", state)
	}
}
