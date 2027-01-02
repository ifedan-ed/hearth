package preview

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/testpdf"
)

// memoryMB is the resident memory of this process and of the programs it
// started, in MB.
func memoryMB(t *testing.T) (self, children int) {
	t.Helper()
	rss := func(pid string) int {
		b, _ := os.ReadFile("/proc/" + pid + "/status")
		return rssMB(b)
	}
	for _, pid := range childPIDs(t) {
		children += rss(strconv.Itoa(pid))
	}
	return rss("self"), children
}

// rssMB is the memory held, of a /proc status file.
func rssMB(status []byte) int {
	for _, l := range strings.Split(string(status), "\n") {
		if v, ok := strings.CutPrefix(l, "VmRSS:"); ok {
			kb, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), " kB"))
			return kb >> 10
		}
	}
	return 0
}

// childPIDs are the processes this one started and has not seen end.
func childPIDs(t *testing.T) []int { t.Helper(); return childrenOf(t, os.Getpid()) }

// childrenOf are a process's children that run.
func childrenOf(t *testing.T, of int) (pids []int) {
	t.Helper()
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range stats {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		s := string(b)
		f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
		if f[0] != "Z" && f[1] == strconv.Itoa(of) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(p)))
			pids = append(pids, pid)
		}
	}
	return pids
}

// TestPDFCost prints what every kind of PDF work costs: a start from
// nothing, a first page drawn, a dense book's text both ways, pictures, a
// 300 MB scan's pages, and the memory held when nothing is read.
func TestPDFCost(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	self, _ := memoryMB(t)
	t.Logf("before the first PDF: %d MB", self)
	g := New(Config{PDFWorkers: 1, Timeout: 10 * time.Minute})
	defer g.Close()
	draw := func(src Source) func() {
		return func() {
			if _, _, err := g.Generate(ctx, "application/pdf", src, 512, 512); err != nil {
				t.Fatal(err)
			}
		}
	}
	t0 := time.Now()
	draw(BytesSource(onePagePDF()))()
	t.Logf("cold start with a first page drawn: %v", time.Since(t0).Round(time.Millisecond))
	// The middle of rounds.
	timed := func(name string, rounds int, fn func()) {
		took := make([]time.Duration, rounds)
		for i := range took {
			t0 := time.Now()
			fn()
			took[i] = time.Since(t0)
		}
		slices.Sort(took)
		t.Logf("%s: %v (best %v)", name, took[rounds/2].Round(10*time.Microsecond), took[0].Round(10*time.Microsecond))
	}
	timed("first page drawn, a red box", 21, draw(BytesSource(onePagePDF())))
	dense := BytesSource(testpdf.Dense(300, 100, 60, nil))
	timed("first page drawn, 300 dense pages", 21, draw(dense))
	pictures := BytesSource(testpdf.Illustrated())
	timed("first page drawn, with pictures", 21, draw(pictures))
	timed("300 dense pages, plain", 5, func() { plainTexts(t, g, dense) })
	timed("300 dense pages, laid out", 5, func() { laidTexts(t, g, dense) })
	timed("300 dense pages for the index", 5, func() {
		if _, err := (Paged{G: g}).EachPage(ctx, dense, 1, 300, func(int, string) bool { return true }); err != nil {
			t.Fatal(err)
		}
	})
	timed("figures of 7 pages", 11, func() {
		if _, _, err := g.PDFPageFigures(ctx, pictures, []int{1, 2, 3, 4, 5, 6, 7}); err != nil {
			t.Fatal(err)
		}
	})
	timed("outline of 1,000 pages", 11, func() {
		if _, _, err := g.PDFOutline(ctx, dense); err != nil {
			t.Fatal(err)
		}
	})
	p := filepath.Join(t.TempDir(), "scan.pdf")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testpdf.WriteBook(f, 1500, 100, nil, 200_000); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	scan := FileSource{Path: p, Len: fi.Size()}
	timed(fmt.Sprintf("first page drawn, a scan of %d MB", fi.Size()>>20), 11, draw(scan))
	timed("one page alone, the scan's page 750", 11, func() {
		if _, _, err := (Paged{G: g}).PageAlone(ctx, scan, 750); err != nil {
			t.Fatal(err)
		}
	})
	timed("100 pages of the scan for the index", 5, func() {
		if _, err := (Paged{G: g}).EachPage(ctx, scan, 1, 100, func(int, string) bool { return true }); err != nil {
			t.Fatal(err)
		}
	})
	debug.FreeOSMemory()
	self, children := memoryMB(t)
	t.Logf("just after: %d MB, and %d MB in the PDF process", self, children)
	time.Sleep(20 * time.Second)
	debug.FreeOSMemory()
	self, children = memoryMB(t)
	t.Logf("idle for 20 s: %d MB, and %d MB in the PDF process", self, children)
}
