package section_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/files/section"
	"hearth/internal/testenv"
)

// instance is one more "process": its own pool on the test database and
// its own Sections, so nothing in memory is shared with the others and
// only the database can keep their holds apart.
func instance(t *testing.T, holds int) *section.Sections {
	t.Helper()
	testenv.Postgres(t)
	pool, err := db.Open(context.Background(), os.Getenv("TEST_DATABASE_URL"), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return section.New(pool, holds, holds, slog.Default())
}

func excl(paths ...string) section.Set {
	var s section.Set
	for _, p := range paths {
		s.Excl = append(s.Excl, section.Place{Key: "home:1", Path: p})
	}
	return s
}

func shared(paths ...string) section.Set {
	var s section.Set
	for _, p := range paths {
		s.Shared = append(s.Shared, section.Place{Key: "home:1", Path: p})
	}
	return s
}

// overlap counts how often two holders were inside at once: each enters,
// looks whether somebody else is inside, stays a moment and leaves.
type overlap struct {
	inside atomic.Int32
	seen   atomic.Int32
}

func (o *overlap) visit() {
	if o.inside.Add(1) > 1 {
		o.seen.Add(1)
	}
	time.Sleep(200 * time.Microsecond)
	o.inside.Add(-1)
}

// race runs n goroutines per instance through enter, which wraps the
// visit in whatever protection is being tested.
func race(insts []*section.Sections, n int, enter func(s *section.Sections, visit func())) int32 {
	var o overlap
	var wg sync.WaitGroup
	for _, s := range insts {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				enter(s, o.visit)
			}()
		}
	}
	wg.Wait()
	return o.seen.Load()
}

// TestExclusiveAcrossInstances: H1 for one place, in one process and
// across three (separate pools, so only the database's locks can keep
// them apart).
func TestExclusiveAcrossInstances(t *testing.T) {
	insts := []*section.Sections{instance(t, 4), instance(t, 4), instance(t, 4)}
	ctx := context.Background()
	seen := race(insts, 20, func(s *section.Sections, visit func()) {
		if err := s.Do(ctx, excl("a/b/f.txt"), func(*section.Hold) error { visit(); return nil }); err != nil {
			t.Error(err)
		}
	})
	if seen != 0 {
		t.Fatalf("%d times two holders had one place exclusively at once", seen)
	}
}

// TestExclusionTestCanFail: the same race with the hold taken away must
// show overlaps, or the test above proves nothing.
func TestExclusionTestCanFail(t *testing.T) {
	insts := []*section.Sections{instance(t, 4), instance(t, 4)}
	if seen := race(insts, 20, func(_ *section.Sections, visit func()) { visit() }); seen == 0 {
		t.Fatal("without a hold nobody overlapped: the race does not race")
	}
	// And with holds on different places they overlap too: the hold is
	// per place, not one lock for everything.
	var n atomic.Int32
	seen := race(insts, 20, func(s *section.Sections, visit func()) {
		p := "other/" + string(rune('a'+n.Add(1)%26)) + ".txt"
		_ = s.Do(context.Background(), excl(p), func(*section.Hold) error { visit(); return nil })
	})
	if seen == 0 {
		t.Fatal("holders of different places never overlapped")
	}
}

// TestFolderAndInside: an exclusive hold of a folder excludes exclusive
// and shared holds of anything below it (H1), in both directions (H2),
// across instances.
func TestFolderAndInside(t *testing.T) {
	a, b := instance(t, 4), instance(t, 4)
	ctx := context.Background()
	for _, tc := range []struct {
		name          string
		first, second section.Set
		excluded      bool
	}{
		{"folder then file inside", excl("a"), excl("a/b/f.txt"), true},
		{"file then folder above", excl("a/b/f.txt"), excl("a"), true},
		{"folder then reader inside", excl("a"), shared("a/b/f.txt"), true},
		{"reader then folder above", shared("a/b/f.txt"), excl("a"), true},
		{"reader then writer", shared("a/f.txt"), excl("a/f.txt"), true},
		{"two readers", shared("a/f.txt"), shared("a/f.txt"), false},
		{"siblings", excl("a/f.txt"), excl("a/g.txt"), false},
		{"a name that only begins alike", excl("a"), excl("ab/f.txt"), false},
		{"another storage", excl("a"), section.Set{Excl: []section.Place{{Key: "home:2", Path: "a"}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := a.Do(ctx, tc.first, func(*section.Hold) error {
				return b.Try(ctx, tc.second, func(*section.Hold) error { return nil })
			})
			if tc.excluded && !errors.Is(err, section.ErrBusy) {
				t.Fatalf("the second hold got in: %v", err)
			}
			if !tc.excluded && err != nil {
				t.Fatalf("the second hold was kept out: %v", err)
			}
			if got := tc.first.Overlaps(firstExcl(tc.second)); len(tc.second.Excl) > 0 && got != tc.excluded {
				t.Fatalf("Overlaps says %v, the locks say %v", got, tc.excluded)
			}
		})
	}
}

func firstExcl(s section.Set) section.Place {
	if len(s.Excl) == 0 {
		return section.Place{}
	}
	return s.Excl[0]
}

// TestWaiterGetsInAfterDeath: a holder whose connection dies (its process
// was killed) frees its places without anyone's help (H3).
func TestWaiterGetsInAfterDeath(t *testing.T) {
	a, b := instance(t, 4), instance(t, 4)
	ctx := context.Background()
	holding, done := make(chan *pgxpool.Conn), make(chan error, 1)
	go func() {
		_ = a.Do(ctx, excl("f.txt"), func(h *section.Hold) error {
			holding <- h.Conn()
			time.Sleep(2 * time.Second) // the "process" hangs; its connection is cut below
			return nil
		})
	}()
	conn := <-holding
	go func() { done <- b.Do(ctx, excl("f.txt"), func(*section.Hold) error { return nil }) }()
	select {
	case err := <-done:
		t.Fatalf("the waiter got in while the place was held: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	_ = conn.Conn().PgConn().Close(ctx) // what a kill does to the holder's session
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("the dead holder's place was not freed")
	}
}

// TestGivenBack: after a hold ends, by return, by error or by a waiter's
// cancellation, its places are free and its connection is back.
func TestGivenBack(t *testing.T) {
	a, b := instance(t, 4), instance(t, 4)
	ctx := context.Background()
	boom := errors.New("boom")
	if err := a.Do(ctx, excl("x", "y/z"), func(*section.Hold) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("fn's error was not passed on: %v", err)
	}
	if err := b.Try(ctx, excl("x", "y/z", "y"), func(*section.Hold) error { return nil }); err != nil {
		t.Fatalf("places still held after the hold ended: %v", err)
	}
	// A waiter that gives up leaves nothing held.
	err := a.Do(ctx, excl("x"), func(*section.Hold) error {
		short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		if err := b.Do(short, section.Set{Excl: []section.Place{{Key: "home:1", Path: "w"}, {Key: "home:1", Path: "x"}}}, func(*section.Hold) error { return nil }); err == nil {
			t.Error("the waiter got in")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Giving up a wait closes the waiter's connection; Postgres frees what
	// it had taken once it notices, which is not instant.
	free := func() error { return a.Try(ctx, excl("w", "x"), func(*section.Hold) error { return nil }) }
	for end := time.Now().Add(3 * time.Second); free() != nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("a waiter that gave up left a place held: %v", free())
		}
	}
}

// TestCeiling: never more holds in progress than the ceiling, however
// many ask (H4's other half: the pool is not emptied by holders).
func TestCeiling(t *testing.T) {
	s := instance(t, 3)
	var inside, most atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.Do(context.Background(), excl("c/"+string(rune('a'+i))), func(*section.Hold) error {
				n := inside.Add(1)
				for {
					m := most.Load()
					if n <= m || most.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(2 * time.Millisecond)
				inside.Add(-1)
				return nil
			})
		}()
	}
	wg.Wait()
	if most.Load() > 3 {
		t.Fatalf("%d holds at once, ceiling 3", most.Load())
	}
}

// TestManyPlacesNoDeadlock: holds of several places in opposite orders,
// across instances, all finish (H5).
func TestManyPlacesNoDeadlock(t *testing.T) {
	insts := []*section.Sections{instance(t, 4), instance(t, 4)}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for n, s := range insts {
		for i := 0; i < 40; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				set := excl("m/a", "m/b", "n/c")
				if (i+n)%2 == 0 {
					set = excl("n/c", "m/b", "m/a")
				}
				if err := s.Do(ctx, set, func(*section.Hold) error { return nil }); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
}

// TestDifferentPlacesNeverQueue: while one request holds a place (as a
// write to external storage does while it talks to the other server),
// another request in the same process holds any other place at once.
// With the 64 fixed stripes this process once queued its holders in,
// about one place in 64 waited for the first hold to end, and when the
// first hold's server was this same Hearth (a mount of itself), for
// good. 300 places cover every one of the old stripes several times.
func TestDifferentPlacesNeverQueue(t *testing.T) {
	s := instance(t, 4)
	ctx := context.Background()
	err := s.Do(ctx, excl("mount/upload.txt"), func(*section.Hold) error {
		for i := range 300 {
			done := make(chan error, 1)
			go func() {
				c, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				done <- s.Do(c, excl("home/"+strconv.Itoa(i)+".txt"), func(*section.Hold) error { return nil })
			}()
			if err := <-done; err != nil {
				return fmt.Errorf("place %d waited for an unrelated hold: %w", i, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestRemoteHoldsHaveTheirOwnCeiling: holds over another server's
// storage (Set.Remote) never take the room of the others. With room for
// one of each, a remote hold that waits (on a slow server) leaves the
// local one free, and a second remote hold waits for the first.
func TestRemoteHoldsHaveTheirOwnCeiling(t *testing.T) {
	testenv.Postgres(t)
	pool, err := db.Open(context.Background(), os.Getenv("TEST_DATABASE_URL"), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := section.New(pool, 1, 1, slog.Default())
	ctx := context.Background()
	far := section.Set{Excl: []section.Place{{Key: "ext:1", Path: "slow.txt"}}, Remote: true}
	inside, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = s.Do(ctx, far, func(*section.Hold) error { close(inside); <-release; return nil })
	}()
	<-inside
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.Do(c, excl("local.txt"), func(*section.Hold) error { return nil }); err != nil {
		t.Fatalf("a local hold waited for a remote one: %v", err)
	}
	other := section.Set{Excl: []section.Place{{Key: "ext:2", Path: "other.txt"}}, Remote: true}
	c2, cancel2 := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel2()
	if err := s.Do(c2, other, func(*section.Hold) error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a second remote hold beyond its ceiling: %v", err)
	}
	close(release)
}

// TestLongHoldLeavesRoom: requests for a place that another hold has for
// long (a copy from a slow server) do not keep the room of everybody
// else's, and get the place once it is free.
func TestLongHoldLeavesRoom(t *testing.T) {
	testenv.Postgres(t)
	pool, err := db.Open(context.Background(), os.Getenv("TEST_DATABASE_URL"), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := section.New(pool, 1, 1, slog.Default())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	slow := excl("slow")
	slow.Remote = true
	inside, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = s.Do(ctx, slow, func(*section.Hold) error { close(inside); <-release; return nil })
	}()
	<-inside
	waited := make(chan error, 3)
	for i := range 3 {
		go func() {
			waited <- s.Do(ctx, excl("slow/"+strconv.Itoa(i)), func(*section.Hold) error { return nil })
		}()
	}
	time.Sleep(200 * time.Millisecond) // the one room there is, is taken
	c, done := context.WithTimeout(ctx, 20*time.Second)
	defer done()
	if err := s.Do(c, excl("elsewhere"), func(*section.Hold) error { return nil }); err != nil {
		t.Errorf("a hold of another place found no room: %v", err)
	}
	select {
	case err := <-waited:
		t.Errorf("a place below one that is held was had: %v", err)
	default:
	}
	close(release)
	for range 3 {
		if err := <-waited; err != nil {
			t.Error(err)
		}
	}
}
