package ocrengine_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
)

// peakBudgetKB is the most memory one reading by the small model may
// take (the helper's peak resident set), well under the server's 2 GB
// limit (OCR_MEMORY_MB), which counts the process's data. Measured
// 2026-12-04 on the square 4,000-pixel page: 1.41 GB resident and 2.5 GB
// of data before (over the limit: the reading stopped), 1.22 GB of both
// after; a letter page 1.20 GB and 1.7 GB before, 0.73 GB after.
const peakBudgetKB = 1_350_000

// TestHelperReadsLargePagesWithinItsMemory: the small model reads the
// largest pictures it is handed (a square 4,000-pixel page, the size a
// diagram exported at 300 % is drawn down to, and a letter page at 300
// dpi) under the server's memory limit. Until 2026-12-04 the square one
// stopped with "memory allocation of 25559040 bytes failed" every day:
// ONNX Runtime's arena doubled past the limit once the detector's input
// passed a letter page's (docs/decisions.md, "Text recognition's memory").
func TestHelperReadsLargePagesWithinItsMemory(t *testing.T) {
	e := ocrtest.Engine(t)
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("STEP %d CHECK THE AIRWAY AND CALL FOR HELP", i+1))
	}
	for _, size := range [][2]int{{4000, 3882}, {2550, 3300}} {
		pic := ocrtest.Page(t, size[0], size[1], 3, lines...)
		pages, err := e.Read(context.Background(), ocrengine.Small, []ocrengine.Picture{{Data: pic, Ext: "png"}})
		if err != nil {
			t.Fatalf("%v: %v", size, err)
		}
		p := pages[0]
		if p.Err != nil || !strings.Contains(p.Text(), "AIRWAY") || !strings.Contains(p.Text(), "STEP 39") {
			t.Fatalf("%v: %v %q", size, p.Err, p.Text())
		}
		t.Logf("%d x %d: %d ms, peak %d MB", size[0], size[1], p.Ms, p.PeakKB/1024)
		if p.PeakKB > peakBudgetKB {
			t.Errorf("%v: peak %d KB over the budget of %d KB", size, p.PeakKB, peakBudgetKB)
		}
	}
}
