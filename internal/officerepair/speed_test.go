package officerepair

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

// cpuTime is the process's processor time so far.
func cpuTime() time.Duration {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// Speed: each step's time by file size and damage, on documents grown
// from the corpus's own (the body's paragraphs repeated) to a megabyte
// and more. TestSpeedBudget holds the one figure that matters to a
// person waiting: a 10 MB document, damaged, is repaired well within a
// request's time. OFFICEREPAIR_SPEED=1 prints the whole table
// (docs/performance.md has it).

// grown returns the corpus document with its body repeated until the
// file is at least size bytes (deflated).
func grown(t testing.TB, size int) []byte {
	t.Helper()
	orig, err := os.ReadFile("testdata/originals/pylib-document.docx")
	if err != nil {
		t.Fatal(err)
	}
	return rezip(orig, func(names []string, data map[string][]byte) {
		doc := string(data["word/document.xml"])
		start := strings.Index(doc, "<w:body>") + len("<w:body>")
		end := strings.LastIndex(doc, "<w:sectPr")
		body := doc[start:end]
		var b strings.Builder
		b.WriteString(doc[:start])
		// Repeated text deflates well; numbering each copy keeps it
		// from deflating to nothing, as real documents do not.
		for i := 0; b.Len() < size*6; i++ {
			b.WriteString(strings.ReplaceAll(body, "Paragraph ", fmt.Sprintf("Part %d paragraph ", i)))
		}
		b.WriteString(doc[end:])
		data["word/document.xml"] = []byte(b.String())
	})
}

func TestSpeedBudget(t *testing.T) {
	doc := grown(t, 10<<20)
	bad := malformedXML(doc)
	bad = bad[:len(bad)*95/100]
	c0 := cpuTime()
	_, rep, err := Repair(context.Background(), bad, Options{Name: "big.docx"})
	cpu := cpuTime() - c0
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%.1f MB damaged: %v of processor time %v", float64(len(bad))/(1<<20), cpu, rep.Steps)
	// Processor time, not wall time: the server is shared and a busy one
	// stretches wall time many times (docs/performance.md).
	if !raceOn && cpu > 3*time.Second {
		t.Errorf("a 10 MB damaged document took %v of processor time (budget 3 s)", cpu)
	}
}

func TestSpeedTable(t *testing.T) {
	if os.Getenv("OFFICEREPAIR_SPEED") == "" {
		t.Skip("OFFICEREPAIR_SPEED not set")
	}
	type line struct {
		size    float64
		damage  string
		zip     time.Duration
		pkg     time.Duration
		total   time.Duration
		textMB  float64
		changed bool
		// cpu is the process's processor time over the repair (user and
		// system): on a shared server the honest measure; wall time
		// includes waiting for a processor.
		cpu time.Duration
	}
	var out []line
	for _, size := range []int{40 << 10, 1 << 20, 5 << 20, 20 << 20} {
		doc := grown(t, size)
		cases := map[string][]byte{
			"intact":        doc,
			"truncated-90":  doc[:len(doc)*9/10],
			"no-directory":  noDirectory(doc),
			"malformed-xml": malformedXML(doc),
		}
		for name, bad := range cases {
			// The best of three, as the server is shared.
			best := line{size: float64(len(bad)) / (1 << 20), damage: name, total: time.Hour}
			for range 3 {
				start, c0 := time.Now(), cpuTime()
				_, rep, err := Repair(context.Background(), bad, Options{Name: "big.docx"})
				took, cpu := time.Since(start), cpuTime()-c0
				if err != nil {
					t.Fatal(err)
				}
				if took < best.total {
					best.total, best.zip, best.pkg, best.cpu = took, rep.Steps[0].Took, rep.Steps[1].Took, cpu
					best.changed = !rep.Intact
				}
			}
			out = append(out, best)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].size != out[j].size {
			return out[i].size < out[j].size
		}
		return out[i].damage < out[j].damage
	})
	var b bytes.Buffer
	fmt.Fprintf(&b, "%8s  %-14s %9s %9s %9s %9s\n", "MB", "damage", "zip", "package", "wall", "cpu")
	for _, l := range out {
		r := func(d time.Duration) time.Duration { return d.Round(time.Millisecond / 10) }
		fmt.Fprintf(&b, "%8.2f  %-14s %9s %9s %9s %9s\n", l.size, l.damage, r(l.zip), r(l.pkg), r(l.total), r(l.cpu))
	}
	t.Log("\n" + b.String())
}
