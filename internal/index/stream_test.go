package index_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/extract"
	"hearth/internal/index"
	"hearth/internal/jobs"
	"hearth/internal/preview"
	"hearth/internal/testenv"
	"hearth/internal/testpdf"
)

// PDFs of any size, read where they live (stream.go): generated books on
// disk, read by the real PDFium reader through the index into a real
// Postgres, searched page by page. The 300 MB one is written at test
// time (never committed) and skipped under -short; it also measures the
// process's peak resident memory and the time, which docs/performance.md
// records ("PDFs of any size").

// diskFiles is a source of PDFs on disk, read in place as Files' own
// source reads them (Seek over the file, never its bytes held).
type diskFiles struct {
	mu    sync.Mutex
	paths map[string]string // ref: path
}

func (*diskFiles) Kinds() []string         { return []string{"file"} }
func (*diskFiles) Register(*index.Service) {}
func (f *diskFiles) Load(_ context.Context, kind, ref string) (index.Loaded, error) {
	f.mu.Lock()
	p, ok := f.paths[ref]
	f.mu.Unlock()
	if !ok {
		return index.Loaded{}, index.ErrGone
	}
	fi, err := os.Stat(p)
	if err != nil {
		return index.Loaded{}, index.ErrGone
	}
	name := filepath.Base(p)
	return index.Loaded{
		Doc: index.Doc{Kind: kind, Ref: ref, Scope: "home:1", Dirs: []int64{1}, Title: name, Path: "/" + name, Mime: "application/pdf",
			Size: fi.Size(), Etag: strconv.FormatInt(fi.ModTime().UnixNano(), 36), Date: fi.ModTime()},
		Name: name,
		Open: func(context.Context) (io.ReadCloser, error) { return os.Open(p) },
		Seek: preview.FileSource{Path: p, Len: fi.Size()},
	}, nil
}
func (*diskFiles) Areas(context.Context, index.Viewer) ([]index.Area, error) {
	return []index.Area{{Scope: "home:1"}}, nil
}
func (*diskFiles) Within(context.Context, index.Viewer, string) (index.Area, error) {
	return index.Area{Scope: "home:1"}, nil
}
func (*diskFiles) Check(_ context.Context, _ index.Viewer, docs []index.Candidate) (map[int64]index.Shown, error) {
	out := map[int64]index.Shown{}
	for _, d := range docs {
		out[d.ID] = index.Shown{Title: d.Ref, Path: "/" + d.Ref}
	}
	return out, nil
}
func (*diskFiles) Backfill(context.Context, bool) error { return nil }
func (*diskFiles) Reconcile(context.Context) error      { return nil }

// TestMain keeps one Generator open, so that the tests' own share PDFium's
// compiled code (preview's pdfStarter).
func TestMain(m *testing.M) {
	pdfs := preview.New(preview.Config{})
	code := m.Run()
	_ = pdfs.Close()
	os.Exit(code)
}

// streamEnv is the index over diskFiles with the real reader, its PDFium
// pool one instance wide (so a read that never gave its slot back would
// hold every other PDF reader up).
func streamEnv(t *testing.T) (*index.Service, *diskFiles, *preview.Generator) {
	t.Helper()
	pool := testenv.Postgres(t)
	log := slog.New(slog.DiscardHandler)
	gen := preview.New(preview.Config{PDFWorkers: 1})
	t.Cleanup(func() { _ = gen.Close() })
	reader := index.GoReader{X: extract.New(gen).WithPages(extract.BookPages).WithStream(preview.Paged{G: gen})}
	s := index.New(index.Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, Reader: reader})
	src := &diskFiles{paths: map[string]string{}}
	s.AddSource(src)
	s.Register()
	return s, src, gen
}

// writeBook writes a generated book to dir and gives its path.
func writeBook(t *testing.T, dir, name string, pages, pad int, words map[int]string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testpdf.WriteBook(f, pages, 100, words, pad); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// peakRSS is the process's peak resident memory in MB since the last
// resetPeak (Linux's VmHWM; 0 where there is none).
func peakRSS() int {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "VmHWM:"); ok {
			kb, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), " kB"))
			return kb / 1024
		}
	}
	return 0
}

// resetPeak starts peakRSS's count again (clear_refs 5); false where the
// kernel does not allow it.
func resetPeak() bool { return os.WriteFile("/proc/self/clear_refs", []byte("5"), 0) == nil }

// indexAndFind indexes a book and checks each word is found on its page
// and the last page is in the index.
func indexAndFind(t *testing.T, s *index.Service, ref string, pages int, words map[int]string) {
	t.Helper()
	ctx := context.Background()
	if err := s.IndexNow(ctx, "file", ref); err != nil {
		t.Fatal(err)
	}
	for page, w := range words {
		in, err := s.Within(ctx, index.Viewer{}, "file", ref, strings.Fields(w)[1], 10)
		if err != nil || in.State != "ready" {
			t.Fatalf("%s: %+v %v", ref, in, err)
		}
		found := false
		for _, p := range in.Passages {
			found = found || p.Page == page
		}
		if !found {
			t.Fatalf("%s: %q not found on page %d: %+v", ref, w, page, in.Passages)
		}
	}
	last, err := s.LastPage(ctx, index.Viewer{}, "file", ref)
	if err != nil || last != pages {
		t.Fatalf("%s: last page in the index %d (%v), want %d", ref, last, err, pages)
	}
}

// TestStreamedPDFOfTwoThousandPages: every page of a 2,000-page book is
// in the word index, read in place.
func TestStreamedPDFOfTwoThousandPages(t *testing.T) {
	s, src, _ := streamEnv(t)
	words := map[int]string{1: "The marmoset opens it.", 1000: "A quokka sits in the middle.", 2000: "The pangolin ends it."}
	src.paths["book"] = writeBook(t, t.TempDir(), "book.pdf", 2000, 0, words)
	reset := resetPeak()
	start := time.Now()
	indexAndFind(t, s, "book", 2000, words)
	t.Logf("2,000 pages indexed in %v; peak resident memory %d MB (reset %v)", time.Since(start).Round(time.Millisecond), peakRSS(), reset)
}

// TestStreamedPDFGivesWay: while a 10,000-page book is read, another
// PDF is read on the same one-instance pool without waiting for the book
// to end: the read gives its slot back between rounds of a second.
func TestStreamedPDFGivesWay(t *testing.T) {
	if testing.Short() {
		t.Skip("reads a 10,000-page book")
	}
	s, src, gen := streamEnv(t)
	dir := t.TempDir()
	words := map[int]string{9999: "The pangolin ends it."}
	src.paths["book"] = writeBook(t, dir, "book.pdf", 10000, 0, words)
	small := writeBook(t, dir, "small.pdf", 3, 0, nil)
	fi, _ := os.Stat(small)
	smallSrc := preview.FileSource{Path: small, Len: fi.Size()}
	// PDFium warm (its WebAssembly compiled), so the wait below is the
	// book's alone.
	if _, _, err := gen.PDFPageText(context.Background(), smallSrc, 1, 1); err != nil {
		t.Fatal(err)
	}
	type beside struct{ at, waited time.Duration }
	done := make(chan beside, 1)
	start := time.Now()
	go func() {
		// The book's read is under way: the small PDF is read beside it.
		time.Sleep(2 * time.Second)
		at := time.Now()
		if _, _, err := gen.PDFPageText(context.Background(), smallSrc, 1, 3); err != nil {
			t.Error(err)
		}
		done <- beside{at.Sub(start), time.Since(at)}
	}()
	indexAndFind(t, s, "book", 10000, words)
	took := time.Since(start)
	b := <-done
	t.Logf("10,000 pages indexed in %v; a small PDF asked for at %v was read in %v", took.Round(time.Millisecond),
		b.at.Round(time.Millisecond), b.waited.Round(time.Millisecond))
	if took < b.at+2*time.Second {
		t.Skipf("the book was read too fast (%v) to measure a wait beside it", took)
	}
	// At most a round (a second) and the small read itself; a slot held
	// for the whole book would have made it wait the rest of the book.
	if b.waited > 3*time.Second {
		t.Fatalf("a small PDF waited %v behind the book (%v)", b.waited, took)
	}
}

// TestStreamedPDFOf300MB: a 300 MB book (1,500 pages, each with a
// 200 KB picture) is indexed on every page without the file in memory:
// the process's peak resident memory stays under 500 MB (the jobs
// container's budget, docs/performance.md) without the race detector.
func TestStreamedPDFOf300MB(t *testing.T) {
	if testing.Short() {
		t.Skip("writes and reads a 300 MB file")
	}
	s, src, _ := streamEnv(t)
	dir := t.TempDir()
	words := map[int]string{2: "The marmoset opens it.", 777: "A quokka sits in the middle.", 1500: "The pangolin ends it."}
	p := writeBook(t, dir, "big.pdf", 1500, 200_000, words)
	fi, _ := os.Stat(p)
	if fi.Size() < 300_000_000 {
		t.Fatalf("the book is %d bytes", fi.Size())
	}
	src.paths["big"] = p
	reset := resetPeak()
	before := peakRSS()
	start := time.Now()
	indexAndFind(t, s, "big", 1500, words)
	took := time.Since(start)
	peak := peakRSS()
	t.Logf("%s (%d MB, 1,500 pages) indexed in %v; peak resident memory %d MB (%d MB before; reset %v)",
		filepath.Base(p), fi.Size()>>20, took.Round(time.Millisecond), peak, before, reset)
	if !index.RaceOn && reset && peak >= 500 {
		t.Fatalf("peak resident memory %d MB, budget 500 MB", peak)
	}
}

// TestStreamedPDFStopsAtTheBound: a small file whose pages all draw one
// compressed stream (testpdf.SharedPage) has many times its size in
// text. The index keeps whole pages up to the bound (index.BookChars,
// set small here) and no more, ready and searchable, and says where it
// stopped (LastPage), as it does for pages past extract.BookPages.
func TestStreamedPDFStopsAtTheBound(t *testing.T) {
	s, src, _ := streamEnv(t)
	const pages, bound = 60, 300 << 10
	data := testpdf.SharedPage(pages, 200) // about 27,000 characters a page
	p := filepath.Join(t.TempDir(), "endless.pdf")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	src.paths["endless"] = p
	defer index.SetBookChars(bound)()
	ctx := context.Background()
	if err := s.IndexNow(ctx, "file", "endless"); err != nil {
		t.Fatal(err)
	}
	var state string
	var chars, stored int64
	if err := s.Pool.QueryRow(ctx, `SELECT t.state, t.chars, (SELECT coalesce(sum(length(p.body)), 0) FROM index_parts p WHERE p.hash = d.hash)
		FROM index_docs d JOIN index_texts t ON t.hash = d.hash WHERE d.ref = 'endless'`).Scan(&state, &chars, &stored); err != nil {
		t.Fatal(err)
	}
	if state != "ready" || chars == 0 || chars > bound || stored > bound {
		t.Fatalf("state %s, %d characters counted and %d stored, bound %d (the file is %d bytes)", state, chars, stored, bound, len(data))
	}
	last, err := s.LastPage(ctx, index.Viewer{}, "file", "endless")
	if err != nil || last < 5 || last >= pages {
		t.Fatalf("last page in the index %d (%v): want whole pages up to the bound, not all %d", last, err, pages)
	}
	in, err := s.Within(ctx, index.Viewer{}, "file", "endless", "silt", 5)
	if err != nil || in.State != "ready" || len(in.Passages) == 0 {
		t.Fatalf("the pages kept are not searched: %+v %v", in, err)
	}
}
