package local

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestDirFlushesShare: writes waiting for one folder share a flush, and
// nobody returns on a flush that had begun before it asked (that flush
// may have missed its name).
func TestDirFlushesShare(t *testing.T) {
	f := newDirFlushes()
	var runs atomic.Int64
	first := make(chan struct{})
	release := make(chan struct{})
	do := func() {
		if runs.Add(1) == 1 {
			close(first)
			<-release
		}
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); f.flush("d", do) }()
	<-first

	// Twenty more ask while the first flush is under way. None may
	// return before a flush that begins after it asked has ended.
	var returned atomic.Int64
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.flush("d", do)
			returned.Add(1)
		}()
	}
	// Until all twenty wait (the first holds the flush).
	for {
		f.mu.Lock()
		waiting := f.dirs["d"].waiting
		f.mu.Unlock()
		if waiting == 21 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if n := returned.Load(); n != 0 {
		t.Fatalf("%d returned on a flush begun before they asked", n)
	}
	close(release)
	wg.Wait()
	// The first flush, and one more for all twenty.
	if n := runs.Load(); n != 2 {
		t.Fatalf("%d flushes for 21 callers, want 2", n)
	}
	if len(f.dirs) != 0 {
		t.Fatalf("kept for a folder nobody waits for: %v", f.dirs)
	}

	// Another folder does not wait for this one, and a caller alone
	// flushes once.
	f.flush("e", do)
	if n := runs.Load(); n != 3 {
		t.Fatalf("%d flushes, want 3", n)
	}
}

// TestDirFlushesAfterWrites: under many writers at once, every write's
// folder flush began after the write asked for it. The flush reads a
// counter of names put in; each writer checks that the flush it returned
// from saw its own.
func TestDirFlushesAfterWrites(t *testing.T) {
	f := newDirFlushes()
	var mu sync.Mutex
	names, flushed := 0, 0
	do := func() {
		mu.Lock()
		seen := names
		mu.Unlock()
		time.Sleep(200 * time.Microsecond)
		mu.Lock()
		if seen > flushed {
			flushed = seen
		}
		mu.Unlock()
	}
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				mu.Lock()
				names++
				mine := names
				mu.Unlock()
				f.flush("d", do)
				mu.Lock()
				ok := flushed >= mine
				mu.Unlock()
				if !ok {
					t.Errorf("returned before a flush that saw name %d", mine)
					return
				}
			}
		}()
	}
	wg.Wait()
}
