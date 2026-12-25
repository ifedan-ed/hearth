package pdfops

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

// Files made to keep the server busy, or to fill it, cost little and are
// told plainly; a large honest file is read as before.

func limitsEngine(t *testing.T) *pdfengine.Engine {
	t.Helper()
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 1, Timeout: 2 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// rawPDF writes objects (the first is the catalog) as a PDF.
func rawPDF(objects ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	at := make([]int, len(objects))
	for i, o := range objects {
		at[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, o := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, x)
	return b.Bytes()
}

func stream(dict, data string) string {
	return fmt.Sprintf("<<%s/Length %d>>\nstream\n%s\nendstream", dict, len(data), data)
}

// sheet is a PDF of n pages, each side points square and drawing content.
func sheet(n int, side float64, content string) []byte {
	kids := make([]string, n)
	objects := []string{"", "", stream("", content), "<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>"}
	for i := range kids {
		kids[i] = fmt.Sprintf("%d 0 R", len(objects)+1)
		objects = append(objects, fmt.Sprintf("<</Type/Page/Parent 2 0 R/MediaBox[0 0 %g %g]/Contents 3 0 R/Resources<</Font<</F 4 0 R>>>>>>", side, side))
	}
	objects[0] = "<</Type/Catalog/Pages 2 0 R>>"
	objects[1] = fmt.Sprintf("<</Type/Pages/Kids[%s]/Count %d>>", strings.Join(kids, " "), n)
	return rawPDF(objects...)
}

// dashes draws short level dashes on the left half of a page and upright
// ones on the right: thousands of lines each way.
func dashes(side float64) string {
	var b strings.Builder
	b.WriteString("0.8 w\n")
	for y := 6.0; y < side-6; y += 4.4 {
		for x := 6.0; x < side/2-36; x += 36 {
			fmt.Fprintf(&b, "%.1f %.1f m %.1f %.1f l S\n", x, y, x+28, y)
			fmt.Fprintf(&b, "%.1f %.1f m %.1f %.1f l S\n", side/2+y/2, x, side/2+y/2, x+28)
		}
	}
	return b.String()
}

// analyse analyses data within limit, or fails.
func analyse(t *testing.T, e *pdfengine.Engine, data []byte, limit time.Duration) pdfdetect.Result {
	t.Helper()
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	if err := j.PutBytes("in.pdf", data); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		res pdfdetect.Result
		err error
	}
	done := make(chan answer, 1)
	start := time.Now()
	go func() {
		res, err := AnalyseJob(t.Context(), j)
		done <- answer{res, err}
	}()
	select {
	case a := <-done:
		if a.err != nil {
			t.Fatal(a.err)
		}
		t.Logf("%d KB analysed in %v", len(data)>>10, time.Since(start))
		return a.res
	case <-time.After(limit):
		t.Fatalf("%d KB still being analysed after %v", len(data)>>10, limit)
	}
	panic("unreachable")
}

func TestAnalysisOfDashesEnds(t *testing.T) {
	e := limitsEngine(t)
	for _, side := range []float64{2000, 5700} {
		if res := analyse(t, e, sheet(1, side, dashes(side)), 90*time.Second); res.Pages != 1 {
			t.Fatalf("side %v: %+v", side, res)
		}
	}
}

// The person closed the page: the search ends with them.
func TestAnalysisStopsWhenLeft(t *testing.T) {
	e := limitsEngine(t)
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", sheet(1, 2000, dashes(2000))); err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(context.Background())
	var left time.Time
	go func() {
		// The engine's last file: the server's own part begins.
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if st, err := os.Stat(filepath.Join(j.Root(), "p1.png")); err == nil && st.Size() > 0 {
				break
			}
		}
		time.Sleep(2 * time.Second)
		left = time.Now()
		leave()
	}()
	if _, err := AnalyseJob(ctx, j); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(left); took > 15*time.Second {
		t.Fatalf("went on for %v", took)
	}
}

// Every page's picture is kept until the end: wall-sized pages must not
// add up in the server's memory.
func TestAnalysisOfWallSizedPagesKeepsLittle(t *testing.T) {
	e := limitsEngine(t)
	runtime.GC()
	stop, peak := make(chan struct{}), make(chan uint64, 1)
	go func() {
		var most uint64
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapInuse)
			select {
			case <-stop:
				peak <- most
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	analyse(t, e, sheet(10, 5700, "2 w 100 100 m 3000 100 l S"), 110*time.Second)
	close(stop)
	if most := <-peak; most > 400<<20 {
		t.Fatalf("the analysis took %d MB", most>>20)
	}
}

// A drawing of thousands of short lines with a place to sign on it is an
// honest file: read whole, its place found.
func TestAnalysisOfADenseDrawing(t *testing.T) {
	e := limitsEngine(t)
	var b strings.Builder
	b.WriteString("0.8 w\n")
	for i := 0; i < 5000; i++ {
		x, y := 40+float64(i%50)*30, 500+float64(i/50)*11
		if i%2 == 0 {
			fmt.Fprintf(&b, "%.1f %.1f m %.1f %.1f l S\n", x, y, x+26, y)
		} else {
			fmt.Fprintf(&b, "%.1f %.1f m %.1f %.1f l S\n", x, y, x, y+9)
		}
	}
	b.WriteString("BT /F 10 Tf 72 200 Td (Signature:) Tj ET 1 w 125 198 m 330 198 l S")
	res := analyse(t, e, sheet(1, 1684, b.String()), 90*time.Second)
	if res.Partial || len(res.Suggestions) != 1 || res.Suggestions[0].Kind != pdfdetect.KindSignature {
		t.Fatalf("partial %v, suggestions %+v", res.Partial, res.Suggestions)
	}
}

// flood is a PDF of n attachments that are all one stream unpacking to
// size bytes.
func flood(t *testing.T, n int, size int64) []byte {
	t.Helper()
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	if _, err := io.CopyN(w, zeros{}, size); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	objects := []string{"", "<</Type/Pages/Kids[3 0 R]/Count 1>>", "<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]>>", stream("/Type/EmbeddedFile/Filter/FlateDecode", z.String())}
	var names strings.Builder
	for i := range n {
		objects = append(objects, fmt.Sprintf("<</Type/Filespec/F(a%03d)/UF(a%03d)/EF<</F 4 0 R>>>>", i, i))
		fmt.Fprintf(&names, "(a%03d) %d 0 R ", i, len(objects))
	}
	objects[0] = "<</Type/Catalog/Pages 2 0 R/Names<</EmbeddedFiles<</Names[" + names.String() + "]>>>>>>"
	return rawPDF(objects...)
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// onDisk is what the job's folder holds.
func onDisk(t *testing.T, dir string) int64 {
	t.Helper()
	var n int64
	names, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range names {
		if st, err := os.Stat(f); err == nil {
			n += st.Size()
		}
	}
	return n
}

// (Six of 400 MB: enough to pass the limit, not to trouble the machine.)
func TestAttachmentsDoNotFillTheDisk(t *testing.T) {
	e := limitsEngine(t)
	save := func(data []byte) (int64, string) {
		j, err := e.NewJob()
		if err != nil {
			t.Fatal(err)
		}
		defer j.Close()
		if err := j.PutBytes("in.pdf", data); err != nil {
			t.Fatal(err)
		}
		rep, err := run(context.Background(), j, step("hearth_attachments", map[string]any{"path": "in.pdf", "out_dir": "."}))
		if err != nil {
			t.Fatal(err)
		}
		return onDisk(t, j.Root()) - int64(len(data)), string(rep.Steps[0].Result[0])
	}
	bad := flood(t, 6, 400<<20)
	n, said := save(bad)
	if n > 2<<30 || !strings.Contains(said, `"too_much":true`) {
		t.Fatalf("%d KB of PDF wrote %d MB: %.200s", len(bad)>>10, n>>20, said)
	}
	if n, said := save(flood(t, 40, 1<<20)); n != 40<<20 || strings.Contains(said, "too_much") {
		t.Fatalf("forty attachments of 1 MB wrote %d MB: %.200s", n>>20, said)
	}
}
