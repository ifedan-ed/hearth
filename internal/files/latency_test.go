package files_test

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestLatency measures the Files hot path at the service, the part the
// sync feed changed (every cache write takes a number, every write hashes
// its bytes): the time of a small file's write (create and replace), of
// listing a folder of 200 files, and of a rename, as p50 and p95 over
// many runs. Off unless FILES_LATENCY=1 (it is a measurement, not a
// check); docs/performance.md has the figures before and after.
func TestLatency(t *testing.T) {
	if os.Getenv("FILES_LATENCY") != "1" {
		t.Skip("FILES_LATENCY=1 measures")
	}
	e := newEnv(t, nil)
	u := e.user("ada")
	if _, err := e.svc.Mkdir(e.ctx, u, "/big"); err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 4096)
	for i := 0; i < 200; i++ {
		e.write(u, fmt.Sprintf("/big/f%03d.txt", i), body)
	}
	const n = 400
	measure := func(name string, fn func(i int)) {
		took := make([]time.Duration, n)
		for i := 0; i < n; i++ {
			start := time.Now()
			fn(i)
			took[i] = time.Since(start)
		}
		sort.Slice(took, func(a, b int) bool { return took[a] < took[b] })
		t.Logf("%-28s p50 %6.2f ms  p95 %6.2f ms", name, ms(took[n/2]), ms(took[n*95/100]))
	}
	measure("write, new 4 KB file", func(i int) { e.write(u, fmt.Sprintf("/new%04d.txt", i), body) })
	measure("write, replace 4 KB file", func(i int) { e.write(u, fmt.Sprintf("/big/f%03d.txt", i%200), body+fmt.Sprint(i)) })
	measure("list, folder of 200", func(int) {
		if _, _, err := e.svc.List(e.ctx, u, "/big"); err != nil {
			t.Fatal(err)
		}
	})
	measure("rename", func(i int) {
		if _, _, err := e.svc.Move(e.ctx, u, fmt.Sprintf("/new%04d.txt", i), fmt.Sprintf("/moved%04d.txt", i), false, nil); err != nil {
			t.Fatal(err)
		}
	})
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
