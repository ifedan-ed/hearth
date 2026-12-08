package index

import (
	"context"
	"errors"
	"testing"
	"time"
)

// SEARCH_AT_ONCE: no more searches run at once than the instance's
// places; the next waits for one to be given back and gets it, a caller
// who leaves stops waiting, and after searchWait with every place still
// taken the search is told the index is busy rather than queueing on.
func TestSearchPlaces(t *testing.T) {
	s := New(Deps{SearchesAtOnce: 2})
	ctx := context.Background()
	leave1, err := s.takePlace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	leave2, err := s.takePlace(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// A third waits, and runs as soon as a place is given back.
	got := make(chan error, 1)
	go func() {
		leave, err := s.takePlace(ctx)
		if err == nil {
			leave()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("a third search ran beside two with two places: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	leave1()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("the waiting search: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting search did not get the place given back")
	}

	// A caller who goes away stops waiting.
	leave3, err := s.takePlace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := s.takePlace(gone); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a caller gone: %v", err)
	}

	// Every place kept for searchWait: busy, not an endless queue.
	began := time.Now()
	if _, err := s.takePlace(ctx); !errors.Is(err, ErrSearchBusy) {
		t.Fatalf("all places kept: %v", err)
	}
	if took := time.Since(began); took < searchWait || took > searchWait+2*time.Second {
		t.Fatalf("waited %v for a place; searchWait is %v", took, searchWait)
	}
	leave2()
	leave3()

	// No limit set (an index built by hand): never waits.
	free := New(Deps{})
	for range 100 {
		if _, err := free.takePlace(ctx); err != nil {
			t.Fatal(err)
		}
	}
}
