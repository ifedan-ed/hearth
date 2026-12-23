package signals

// The recorder against a real Postgres, with the clock in the test's
// hand: counts merge in memory and are written in one statement, fade by
// half every thirty days, are read only by their own person, cleared by
// them, pruned when faded, and neither written nor read when switched
// off.

import (
	"context"
	"log/slog"
	"math"
	"testing"
	"time"

	"hearth/internal/testenv"
)

type rig struct {
	*Service
	t    *testing.T
	on   bool
	at   time.Time
	ada  int64
	ben  int64
	rows func() int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	pool := testenv.Postgres(t)
	ctx := context.Background()
	r := &rig{t: t, on: true, at: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	for name, id := range map[string]*int64{"ada": &r.ada, "ben": &r.ben} {
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
			VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	r.Service = New(pool, slog.New(slog.DiscardHandler), func(context.Context) bool { return r.on })
	r.Service.now = func() time.Time { return r.at }
	r.rows = func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM signals`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	return r
}

// weight is one person's faded weight for a thing now.
func (r *rig) weight(user int64, k Key) float64 {
	r.t.Helper()
	f, err := r.Lookup(context.Background(), user, []Key{k}, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	return f.Things[k]
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-4 }

func TestCountsFadeAndAdd(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	doc := Key{KindFile, "42"}
	// Two opens and an edit before the flush are one row of four points.
	r.Note(r.ada, KindFile, "42", Open)
	r.Note(r.ada, KindFile, "42", Open)
	r.Note(r.ada, KindFile, "42", Edit)
	if r.rows() != 0 {
		t.Fatal("a count was written on the caller's path")
	}
	// The person's own recent files know it at once, and after the flush;
	// nobody else's, and nothing with the switch off.
	lately := func(user int64) int {
		t.Helper()
		got, err := r.Lately(ctx, user, KindFile)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if lately(r.ada) != 1 || lately(r.ben) != 0 {
		t.Fatal("used lately, before the flush")
	}
	r.Flush(ctx)
	if lately(r.ada) != 1 || lately(r.ben) != 0 {
		t.Fatal("used lately, after the flush")
	}
	r.on = false
	if lately(r.ada) != 0 {
		t.Fatal("used lately with the switch off")
	}
	r.on = true
	if r.rows() != 1 || !near(r.weight(r.ada, doc), 4) {
		t.Fatalf("rows %d, weight %v", r.rows(), r.weight(r.ada, doc))
	}
	// Thirty days on it reads as half, without being written.
	r.at = r.at.Add(HalfLife)
	if w := r.weight(r.ada, doc); !near(w, 2) {
		t.Fatalf("after a half-life: %v", w)
	}
	// A new open first fades what is there, then adds: 2 + 1.
	r.Note(r.ada, KindFile, "42", Open)
	r.Flush(ctx)
	if w := r.weight(r.ada, doc); !near(w, 3) {
		t.Fatalf("faded then added: %v", w)
	}
	// Sixty more days: 3/4.
	r.at = r.at.Add(2 * HalfLife)
	if w := r.weight(r.ada, doc); !near(w, 0.75) {
		t.Fatalf("after two more: %v", w)
	}
	if got := Faded(Person, r.at.Add(-HalfLife), r.at); !near(got, 0.5) {
		t.Fatalf("Faded: %v", got)
	}
	if got := Faded(Person, r.at.Add(time.Hour), r.at); got != Person {
		t.Fatalf("Faded of a moment ahead: %v", got)
	}
}

func TestPeopleAndPrivacy(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.People(r.ada, []string{" Cy@Example.org ", "", "dee"}, Person)
	r.Note(r.ada, KindFile, "7", Edit)
	r.Note(r.ben, KindFile, "7", Open)
	// Nobody (a visitor through a public link) and nothing are not counted.
	r.Note(0, KindFile, "7", Open)
	r.Note(r.ada, KindFile, "", Open)
	r.Flush(ctx)
	if r.rows() != 4 {
		t.Fatalf("rows: %d", r.rows())
	}
	f, err := r.Lookup(ctx, r.ada, []Key{{KindFile, "7"}, {KindFile, "8"}}, []string{"CY@example.org", "dee", "zed"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Things) != 1 || !near(f.Things[Key{KindFile, "7"}], Edit) || len(f.People) != 2 || !near(f.People["cy@example.org"], 1) {
		t.Fatalf("ada: %+v", f)
	}
	// Ben reads his own count of the same file, and none of Ada's people.
	f, _ = r.Lookup(ctx, r.ben, []Key{{KindFile, "7"}}, []string{"cy@example.org", "dee"})
	if !near(f.Things[Key{KindFile, "7"}], Open) || len(f.People) != 0 {
		t.Fatalf("ben: %+v", f)
	}
	// Ada clears hers, what waits in memory included; Ben's stay.
	r.Note(r.ada, KindFile, "9", Open)
	if err := r.Clear(ctx, r.ada); err != nil {
		t.Fatal(err)
	}
	r.Flush(ctx)
	if r.rows() != 1 || r.weight(r.ben, Key{KindFile, "7"}) == 0 {
		t.Fatalf("after Clear: %d rows", r.rows())
	}
}

func TestOffPruneAndGoneAccounts(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.Note(r.ada, KindFile, "1", Open)
	r.Flush(ctx)
	// Switched off: nothing is written, nothing read.
	r.on = false
	r.Note(r.ada, KindFile, "2", Edit)
	r.Flush(ctx)
	if f, _ := r.Lookup(ctx, r.ada, []Key{{KindFile, "1"}}, nil); r.rows() != 1 || len(f.Things) != 0 {
		t.Fatalf("off: %d rows, %+v", r.rows(), f)
	}
	r.on = true
	// What waited while it was off was dropped, not kept for later.
	r.Flush(ctx)
	if r.rows() != 1 {
		t.Fatalf("a count from the time it was off was written: %d rows", r.rows())
	}
	// An open (1 point) is under the floor after five half-lives; an
	// edit made today is not.
	r.at = r.at.Add(5 * HalfLife)
	r.Note(r.ada, KindFile, "3", Edit)
	// A count for an account that is gone does not fail the others'.
	r.Note(987654321, KindFile, "3", Edit)
	r.Flush(ctx)
	n, err := r.Prune(ctx)
	if err != nil || n != 1 || r.rows() != 1 || r.weight(r.ada, Key{KindFile, "3"}) == 0 {
		t.Fatalf("prune: %d removed, %v, %d rows", n, err, r.rows())
	}
	// A nil recorder does nothing and fails nothing.
	var none *Service
	none.Note(1, KindFile, "1", Open)
	none.People(1, []string{"a"}, Person)
	none.Flush(ctx)
	if f, err := none.Lookup(ctx, 1, nil, nil); err != nil || len(f.Things) != 0 {
		t.Fatal("nil Lookup")
	}
	if none.Clear(ctx, 1) != nil || none.ClearAll(ctx) != nil {
		t.Fatal("nil Clear")
	}
	if err := r.ClearAll(ctx); err != nil || r.rows() != 0 {
		t.Fatalf("ClearAll: %v, %d rows", err, r.rows())
	}
}
