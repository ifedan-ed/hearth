package preview

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/testpdf"
)

// killedServer, when set, makes this test binary a server at work on a page
// without end, for TestPDFKilledServerLeavesNoProcess.
const killedServer = "HEARTH_TEST_KILLED_SERVER"

// TestMain keeps one Generator open, so PDFium is compiled once for all the
// tests (pdfStarter).
func TestMain(m *testing.M) {
	held := New(Config{})
	if os.Getenv(killedServer) != "" {
		_, _, err := held.Generate(ctx, "application/pdf", BytesSource(endlessPDF()), 100, 100)
		fmt.Println(err)
		os.Exit(1)
	}
	code := m.Run()
	if err := held.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

// endlessPDF is one page that would take hours to draw or to read: twelve
// forms, each drawing the next ten times, the last one long to read and
// with little to keep, so that it is time that runs out and not memory.
func endlessPDF() []byte {
	const forms = 12
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R /Resources << /XObject << /F 5 0 R >> >> >>",
		"<< /Length 5 >>\nstream\n/F Do\nendstream",
	}
	for i := range forms {
		content, uses := strings.Repeat("q Q ", 20000)+"1 0 0 rg 0 0 100 100 re f BT /H 12 Tf 10 10 Td (word) Tj ET", "/Font << /H << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >>"
		if i < forms-1 {
			content, uses = strings.Repeat("/F Do ", 10), fmt.Sprintf("/XObject << /F %d 0 R >>", i+6)
		}
		objs = append(objs, fmt.Sprintf("<< /Type /XObject /Subtype /Form /BBox [0 0 200 100] /Resources << %s >> /Length %d >>\nstream\n%s\nendstream",
			uses, len(content), content))
	}
	return pdfOf(objs)
}

// drawn draws an ordinary page, which must work.
func drawn(t *testing.T, g *Generator, when string) {
	t.Helper()
	if _, _, err := g.Generate(ctx, "application/pdf", BytesSource(onePagePDF()), 100, 100); err != nil {
		t.Fatalf("a PDF %s: %v", when, err)
	}
}

// until waits for what to come true.
func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within 20 s: %s", what)
		}
	}
}

// gone: this test's program has no process left that reads PDFs.
func gone(t *testing.T) func() bool { return func() bool { return len(childPIDs(t)) == 0 } }

// TestPDFStopsWithTheRequest: a page that would take hours, to draw or to
// read, ends with the request for it; its process is gone and its slot free.
func TestPDFStopsWithTheRequest(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	endless := BytesSource(endlessPDF())
	for name, read := range map[string]func(context.Context) error{
		"drawing": func(ctx context.Context) error {
			_, _, err := g.Generate(ctx, "application/pdf", endless, 100, 100)
			return err
		},
		"plain text": func(ctx context.Context) error { _, err := g.PDFText(ctx, endless, 1); return err },
		"laid-out text": func(ctx context.Context) error {
			_, _, err := g.PDFPageText(ctx, endless, 1, 1)
			return err
		},
		"the index": func(ctx context.Context) error {
			_, err := (Paged{G: g}).EachPage(ctx, endless, 1, 1, func(int, string) bool { return true })
			return err
		},
	} {
		drawn(t, g, "before "+name)
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- read(short) }()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s, a page without end: %v", name, err)
			}
			if late := time.Since(deadline(short)); late > time.Second {
				t.Errorf("%s ended %v after its time was up", name, late)
			}
		case <-time.After(time.Minute):
			t.Fatalf("%s: still at it a minute after its time was up", name)
		}
		until(t, name+"'s process gone", gone(t))
	}
	drawn(t, g, "after them all")
}

func deadline(ctx context.Context) time.Time { d, _ := ctx.Deadline(); return d }

// TestPDFProcessKilled: a process killed by someone else fails the PDF it
// was at and no other; one killed without work fails none.
func TestPDFProcessKilled(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	drawn(t, g, "before")
	kill := func() {
		for _, pid := range childPIDs(t) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		until(t, "the process gone", gone(t))
	}
	kill()
	drawn(t, g, "after the idle process was killed")
	done := make(chan error, 1)
	go func() {
		_, _, err := g.Generate(ctx, "application/pdf", BytesSource(endlessPDF()), 100, 100)
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	kill()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("the PDF whose process was killed: %v", err)
	}
	drawn(t, g, "after the process at work was killed")
}

// TestPDFMemoryBound: a small file whose page unpacks to more than a process
// may hold fails by itself, and the server grows by none of it. What PDFium
// may hold it gets.
func TestPDFMemoryBound(t *testing.T) {
	if raceOn {
		t.Skip("the race detector's memory does not fit in the bound")
	}
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	drawn(t, g, "before")
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	// Text on text: PDFium keeps an object for every one.
	line := strings.Repeat("BT /H 9 Tf (a) Tj ET\n", 1000)
	for range 10000 {
		_, _ = io.WriteString(w, line)
	}
	_ = w.Close()
	bomb := pdfOf([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R /Resources << /Font << /H << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >> >>",
		fmt.Sprintf("<< /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", z.Len(), z.Bytes()),
	})
	before, _ := memoryMB(t)
	others := childPIDs(t) // the idle process of g, and any an earlier test left
	stop, held := make(chan struct{}), map[int]int{}
	var watch sync.WaitGroup
	watch.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				for _, pid := range childPIDs(t) {
					b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
					held[pid] = max(held[pid], rssMB(b))
				}
			}
		}
	})
	t0 := time.Now()
	_, err := g.PDFText(ctx, bomb, 1)
	close(stop)
	watch.Wait()
	after, _ := memoryMB(t)
	t.Logf("%d bytes of PDF: %v after %v; the processes (%v before) held %v MB at most, the server went from %d to %d MB", len(bomb), err, time.Since(t0), others, held, before, after)
	if err == nil {
		t.Error("a page past the bound was read")
	}
	for pid, mb := range held {
		if mb > pdfMemoryMB {
			t.Errorf("process %d held %d MB", pid, mb)
		}
	}
	if slices.Max(slices.Collect(maps.Values(held))) < pdfiumMB/10*9 {
		t.Errorf("PDFium got far less than its %d MB", pdfiumMB)
	}
	if after > before+100 {
		t.Errorf("the server holds %d MB more", after-before)
	}
	drawn(t, g, "after the bound was met")
}

// TestPDFProcessHangsAtStart: a process that never gets ready holds its
// request no longer than the request's own time, and no slot after it.
func TestPDFProcessHangsAtStart(t *testing.T) {
	for name, script := range map[string]string{
		"reading":   "#!/bin/sh\n[ \"$2\" = compile ] && { printf pdf-process; exit 0; }\nexec sleep 600\n",
		"compiling": "#!/bin/sh\nexec sleep 600\n",
	} {
		program := filepath.Join(t.TempDir(), "hangs")
		if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		g := withProgram(t, program, "")
		for range 2 {
			short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			_, _, err := g.Generate(short, "application/pdf", BytesSource(onePagePDF()), 100, 100)
			if late := time.Since(deadline(short)); !errors.Is(err, context.DeadlineExceeded) || late > 2*time.Second {
				t.Errorf("%s: %v, %v after the time was up", name, err, late)
			}
			cancel()
		}
		if err := g.Close(); err != nil {
			t.Error(err)
		}
		until(t, name+": no process left", gone(t))
	}
}

// withProgram is a Generator whose PDF processes are this program's, in this
// jail.
func withProgram(t *testing.T, program, jail string) *Generator {
	t.Helper()
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	if err := g.pdf.how.release(); err != nil {
		t.Fatal(err)
	}
	g.pdf.how = newStarter(program, jail)
	g.pdf.how.users = 1
	return g
}

// TestPDFsAtOnce: many PDFs at once are all read, by as many processes as
// there are slots.
func TestPDFsAtOnce(t *testing.T) {
	g := New(Config{PDFWorkers: 2, Timeout: 5 * time.Minute})
	defer g.Close()
	book := BytesSource(testpdf.Dense(20, 10, 60, nil))
	want := plainTexts(t, g, book)
	var all sync.WaitGroup
	for i := range 24 {
		all.Go(func() {
			if i%2 == 0 {
				if _, _, err := g.Generate(ctx, "application/pdf", book, 200, 200); err != nil {
					t.Error(err)
				}
				return
			}
			got, err := g.PDFText(ctx, book, 20)
			if err != nil || strings.Join(got, "\f") != strings.Join(want, "\f") {
				t.Errorf("another text than alone, %v", err)
			}
		})
	}
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	most := 0
	for running := true; running; {
		select {
		case <-done:
			running = false
		case <-time.After(5 * time.Millisecond):
			most = max(most, len(childPIDs(t)))
		}
	}
	if most != 2 {
		t.Errorf("%d processes for 2 slots", most)
	}
}

// TestPDFProcessesEnd: a process without work ends after a while, and
// closing the Generator ends the others, also one at work.
func TestPDFProcessesEnd(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	drawn(t, g, "before")
	if len(childPIDs(t)) != 1 {
		t.Fatalf("%d processes kept after a PDF", len(childPIDs(t)))
	}
	g.pdf.idleFor = 100 * time.Millisecond
	drawn(t, g, "on the process kept")
	until(t, "the idle process gone", gone(t))
	g.pdf.idleFor = pdfIdle
	done := make(chan error, 1)
	go func() {
		_, _, err := g.Generate(ctx, "application/pdf", BytesSource(endlessPDF()), 100, 100)
		done <- err
	}()
	until(t, "a process at work", func() bool { return len(childPIDs(t)) == 1 })
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if n := len(childPIDs(t)); n != 0 {
		t.Errorf("%d processes left after Close", n)
	}
	if err := <-done; err == nil {
		t.Error("the page without end was drawn")
	}
	if _, _, err := g.Generate(ctx, "application/pdf", BytesSource(onePagePDF()), 100, 100); err == nil {
		t.Error("a closed Generator drew a page")
	}
}

// TestPDFKilledServerLeavesNoProcess: a server that is killed at work, with
// no time to end anything, takes its PDF process with it.
func TestPDFKilledServerLeavesNoProcess(t *testing.T) {
	server := exec.Command(os.Args[0])
	server.Env = append(os.Environ(), killedServer+"=1", "TMPDIR="+t.TempDir())
	server.Stderr = os.Stderr
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Process.Kill()
	// The one that reads, not the one that compiles before it.
	var reads int
	until(t, "the server's PDF process", func() bool {
		for _, pid := range childrenOf(t, server.Process.Pid) {
			if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); bytes.Contains(b, []byte("serve")) {
				reads = pid
			}
		}
		return reads != 0
	})
	time.Sleep(time.Second)
	_ = server.Process.Kill()
	_ = server.Wait()
	until(t, "the killed server's PDF process gone", func() bool {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(reads) + "/stat")
		return err != nil || bytes.Contains(b, []byte(") Z "))
	})
}

// hugeSource is a PDF with size bytes of nothing in its middle, and counts
// what is read of it.
type hugeSource struct {
	head, tail []byte
	size       int64
	read       *int64
}

func (h hugeSource) Size() int64 { return int64(len(h.head)+len(h.tail)) + h.size }

func (h hugeSource) ReadAt(p []byte, off int64) (int, error) {
	*h.read += int64(len(p))
	clear(p)
	if off < int64(len(h.head)) {
		copy(p, h.head[off:])
	}
	if from := off - int64(len(h.head)) - h.size; from > -int64(len(p)) {
		copy(p[max(-from, 0):], h.tail[max(from, 0):])
	}
	return len(p), nil
}

func (h hugeSource) Open(context.Context) (io.ReadSeekCloser, error) {
	return struct {
		io.ReadSeeker
		io.Closer
	}{io.NewSectionReader(h, 0, h.Size()), io.NopCloser(nil)}, nil
}

// TestPDFLargerThanMemory: a PDF larger than the process's memory is read
// where it lies.
func TestPDFLargerThanMemory(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	// An ordinary file with an object in front whose stream is the nothing.
	const size = pdfMemoryMB<<20 + 64<<20
	var b bytes.Buffer
	fmt.Fprintf(&b, "%%PDF-1.7\n6 0 obj\n<< /Length %d >>\nstream\n", int64(size))
	h := hugeSource{head: bytes.Clone(b.Bytes()), size: size, read: new(int64)}
	b.Reset()
	b.WriteString("\nendstream\nendobj\n")
	content := "BT /H 12 Tf 10 50 Td (Behind the nothing.) Tj ET"
	var offs []int64
	for i, o := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R /Resources << /Font << /H 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	} {
		offs = append(offs, int64(len(h.head)+b.Len())+size)
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := int64(len(h.head)+b.Len()) + size
	b.WriteString("xref\n0 7\n0000000000 65535 f \n")
	for _, o := range append(offs, 9) {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	h.tail = b.Bytes()
	texts, pages, err := g.PDFPageText(ctx, h, 1, 1)
	if err != nil || pages != 1 || texts[0] != "Behind the nothing." {
		t.Fatalf("%d pages, %q, %v", pages, texts, err)
	}
	if _, _, err := g.Generate(ctx, "application/pdf", h, 100, 100); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d MB of PDF, %d KB read of it", h.Size()>>20, *h.read>>10)
	if *h.read > 1<<20 {
		t.Errorf("%d bytes read", *h.read)
	}
}

// TestPDFProcessInTheJail: in the image the process runs in the jail, sees
// nothing of Hearth's environment and leaves no file behind; where the jail
// cannot start it PDFs are read without.
func TestPDFProcessInTheJail(t *testing.T) {
	dir := t.TempDir()
	reader := filepath.Join(dir, "reader")
	build := exec.Command("go", "build", "-o", reader, "./testdata/reader")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("HEARTH_TEST_SECRET", "not for a PDF")
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	g := withProgram(t, reader, jailtest.Program(t))
	drawn(t, g, "in the jail")
	pids := childPIDs(t)
	if len(pids) != 1 {
		t.Fatalf("%d processes", len(pids))
	}
	status, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pids[0]))
	environ, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pids[0]))
	if !strings.Contains(string(status), "Seccomp:\t2") || !strings.Contains(string(status), "NoNewPrivs:\t1") {
		t.Errorf("not in the jail:\n%s", status)
	}
	if err != nil || bytes.Contains(environ, []byte("HEARTH_TEST_SECRET")) {
		t.Errorf("its environment: %q, %v", environ, err)
	}
	if g.pdf.how.code == nil {
		t.Error("PDFium was not compiled ahead in the jail")
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(scratch); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}

	none := filepath.Join(dir, "no-jail")
	if err := os.WriteFile(none, []byte("#!/bin/sh\necho hearth-jail: landlock: not available >&2\nexit 126\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, jail := range map[string]string{"a kernel without it": none, "no jail program": filepath.Join(dir, "missing")} {
		g := withProgram(t, reader, jail)
		drawn(t, g, "with "+name)
		if err := g.Close(); err != nil {
			t.Error(err)
		}
	}
}

// TestPDFWithoutTemporaryFiles: with nowhere to keep PDFium's compiled code
// PDFs are read all the same.
func TestPDFWithoutTemporaryFiles(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	g := withProgram(t, os.Args[0], "")
	defer g.Close()
	drawn(t, g, "without a folder")
}
