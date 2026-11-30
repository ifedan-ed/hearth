package files_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/scan"
	"hearth/internal/scan/scantest"
)

// The virus scan when clamd goes away for a while: an upload waits for it
// (CLAMAV_RETRY_SECONDS) and goes through once clamd is back; a longer
// absence refuses the upload with the usual error, within the bound, and
// nothing is kept; an infected file is refused all the same. Run against
// the real clamd when TEST_CLAMAV_ADDRESS is set (scripts/test-media.sh),
// otherwise against a stand-in that speaks INSTREAM.

// clamdAdapter is internal/app's adapter in small: the scanner, with the
// watch told every outcome.
type clamdAdapter struct {
	s *scan.Scanner
	w *scan.Watch
}

func (c clamdAdapter) Scan(ctx context.Context, r io.Reader) (files.Verdict, error) {
	res, err := c.s.Scan(ctx, r)
	if !errors.Is(err, files.ErrScanSkipped) {
		c.w.Observe(err)
	}
	if err != nil {
		return files.Verdict{}, err
	}
	switch res.Status {
	case scan.Infected:
		return files.Verdict{Infected: true, Signature: res.Signature}, nil
	case scan.LimitsHit:
		return files.Verdict{LimitsHit: true, Signature: res.Signature}, nil
	case scan.TooLarge:
		return files.Verdict{LimitsHit: true, TooLong: true}, nil
	}
	return files.Verdict{}, nil
}

func (c clamdAdapter) Down() bool { return c.w.Down() }

func (c clamdAdapter) DBVersion(ctx context.Context) (int, error) { return c.w.DBVersion(ctx) }

func TestScanWaitsForClamd(t *testing.T) {
	// The real clamd behind the switch when there is one.
	rl, err := scantest.Listen("127.0.0.1:0", os.Getenv("TEST_CLAMAV_ADDRESS"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rl.Close() })
	const retry = 6 * time.Second
	s := scan.New(rl.Addr(), 30*time.Second)
	w := scan.NewWatch(s, retry, 200*time.Millisecond, slog.Default())
	var outages, recoveries atomic.Int32
	w.OnOutage = func(context.Context, time.Time) { outages.Add(1) }
	w.OnRecover = func(context.Context, time.Duration) { recoveries.Add(1) }
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); w.Run(ctx) }()
	t.Cleanup(func() { stop(); wg.Wait() })

	e := newEnvOpts(t, clamdAdapter{s, w}, files.Options{ScanRetry: retry})
	e.strict()
	dan := e.user("dan")
	e.write(dan, "/before.txt", "clean while clamd answers")

	// A pause shorter than the wait: the upload goes through after it.
	rl.Set(false)
	time.AfterFunc(2*time.Second, func() { rl.Set(true) })
	start := time.Now()
	if _, _, err := e.svc.Write(e.ctx, dan, "/during-pause.txt", strings.NewReader("written while clamd restarts"), -1, files.WriteOptions{}); err != nil {
		t.Fatalf("upload during a short pause: %v", err)
	}
	if took := time.Since(start); took < 2*time.Second || took > retry {
		t.Fatalf("short pause: the upload took %v", took)
	}
	if got := e.read(dan, "/during-pause.txt"); got != "written while clamd restarts" {
		t.Fatalf("stored %q", got)
	}
	if outages.Load() != 0 {
		t.Fatal("a pause shorter than the wait was declared an outage")
	}

	// An infected file is refused, with or without waiting.
	if _, _, err := e.svc.Write(e.ctx, dan, "/eicar.com", strings.NewReader(scantest.EICAR), -1, files.WriteOptions{}); !is(err, files.ErrInfected) {
		t.Fatalf("eicar: %v", err)
	}

	// Gone for longer than the wait: refused with the usual error within
	// the bound, nothing kept, the old content back.
	rl.Set(false)
	start = time.Now()
	_, _, err = e.svc.Write(e.ctx, dan, "/during-outage.txt", strings.NewReader("never kept unscanned"), -1, files.WriteOptions{})
	if !is(err, files.ErrScanUnavailable) {
		t.Fatalf("upload during a long outage: %v", err)
	}
	if took := time.Since(start); took > retry+time.Second {
		t.Fatalf("refused only after %v (bound %v)", took, retry)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/during-outage.txt"); !is(err, files.ErrNotFound) {
		t.Fatalf("an unscanned file was kept: %v", err)
	}
	_, _, err = e.svc.Write(e.ctx, dan, "/before.txt", strings.NewReader("an unscanned overwrite"), -1, files.WriteOptions{})
	if !is(err, files.ErrScanUnavailable) {
		t.Fatal("an unscanned overwrite was accepted")
	}
	if got := e.read(dan, "/before.txt"); got != "clean while clamd answers" {
		t.Fatalf("old content not back: %q", got)
	}

	// Declared once; afterwards uploads are refused without waiting.
	waitFor(t, func() bool { return outages.Load() == 1 }, 2*retry)
	start = time.Now()
	if _, _, err := e.svc.Write(e.ctx, dan, "/fast-refusal.txt", strings.NewReader("x"), -1, files.WriteOptions{}); !is(err, files.ErrScanUnavailable) {
		t.Fatal("accepted during an outage")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("a declared outage still made the upload wait %v", took)
	}

	// Back: the outage ends once, and uploads work again by themselves.
	rl.Set(true)
	waitFor(t, func() bool { return recoveries.Load() == 1 && !w.Down() }, 5*time.Second)
	if _, _, err := e.svc.Write(e.ctx, dan, "/after.txt", strings.NewReader("clamd is back"), -1, files.WriteOptions{}); err != nil {
		t.Fatalf("after clamd came back: %v", err)
	}
	if outages.Load() != 1 {
		t.Fatalf("%d outages declared for one", outages.Load())
	}
}

func waitFor(t *testing.T, ok func() bool, limit time.Duration) {
	t.Helper()
	end := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(end) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
