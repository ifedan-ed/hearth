package scan

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// A clamd that answers PING while on and refuses while off.
func pingServer(t *testing.T, on *atomic.Bool) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if on.Load() {
				buf := make([]byte, 6)
				_, _ = io.ReadFull(c, buf)
				_, _ = c.Write([]byte("PONG\x00"))
			}
			c.Close()
		}
	}()
	return ln.Addr().String()
}

// Silence shorter than the grace (a reload) is not an outage; longer is
// declared once and ends once, by the watch's own PINGs alone.
func TestWatchDeclaresOnce(t *testing.T) {
	var on atomic.Bool
	on.Store(true)
	w := NewWatch(New(pingServer(t, &on), time.Second), 600*time.Millisecond, 50*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var outages, recoveries atomic.Int32
	w.OnOutage = func(context.Context, time.Time) { outages.Add(1) }
	w.OnRecover = func(context.Context, time.Duration) { recoveries.Add(1) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	on.Store(false)
	w.Observe(errors.New("a scan found no clamd"))
	time.Sleep(300 * time.Millisecond)
	on.Store(true)
	time.Sleep(300 * time.Millisecond)
	if outages.Load() != 0 || w.Down() {
		t.Fatal("a short pause was declared")
	}

	on.Store(false)
	time.Sleep(time.Second)
	if outages.Load() != 1 || !w.Down() {
		t.Fatalf("outage not declared once: %d %v", outages.Load(), w.Down())
	}
	if st := w.State(ctx); st.Answering || !st.Down || st.SilentSince == nil {
		t.Fatalf("state during the outage: %+v", st)
	}
	on.Store(true)
	time.Sleep(300 * time.Millisecond)
	if recoveries.Load() != 1 || w.Down() || outages.Load() != 1 {
		t.Fatalf("recovery: %d %v %d", recoveries.Load(), w.Down(), outages.Load())
	}
}
