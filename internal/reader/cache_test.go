package reader

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A book asked for many times at once is read once; a reading that failed
// is not kept.
func TestBookReadOnce(t *testing.T) {
	c := newCache(1 << 20)
	k := bookKey{id: 1, etag: "a"}
	if _, err := c.open(k, func() (*Book, error) { return nil, errBadBook }); !errors.Is(err, errBadBook) {
		t.Fatalf("a book that cannot be read: %v", err)
	}
	var reads atomic.Int32
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			b, err := c.open(k, func() (*Book, error) {
				reads.Add(1)
				time.Sleep(50 * time.Millisecond)
				return &Book{Title: "One", size: 10}, nil
			})
			if err != nil || b.Title != "One" {
				t.Errorf("%+v, %v", b, err)
			}
		})
	}
	wg.Wait()
	if n := reads.Load(); n != 1 {
		t.Errorf("read %d times", n)
	}
}
