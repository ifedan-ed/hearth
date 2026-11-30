package index

import (
	"context"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/signals"
	"hearth/internal/testenv"
)

// Personal ranking (rank.go): the arithmetic by itself, then the whole
// search against a real Postgres with a made-up source.

// The most a document can gain is ownGain + peopleGain, so one found by
// one side only (words or meaning) never overtakes one that both sides
// rank in their first forty, however much the person uses it.
func TestBoostIsCapped(t *testing.T) {
	if b := boost(0, 0); b != 1 {
		t.Fatalf("no signals: %v", b)
	}
	most := boost(1e12, 1e12)
	if most > 1+ownGain+peopleGain+1e-9 || most < 1+ownGain+peopleGain-1e-6 {
		t.Fatalf("the cap: %v", most)
	}
	if !(boost(1, 0) < boost(4, 0) && boost(4, 0) < boost(40, 0) && boost(0, 1) < boost(0, 9)) {
		t.Fatal("more use must never rank lower")
	}
	oneSideFirst := most / float64(rrfK+1)
	for rank := 1; rank <= 40; rank++ {
		if both := 2 / float64(rrfK+rank); oneSideFirst >= both {
			t.Fatalf("a one-sided hit at its most (%v) overtakes both sides' rank %d (%v)", oneSideFirst, rank, both)
		}
	}
	// And it does reorder near-equals: neighbours in one list differ by
	// under 2 %, less than one edit's gain.
	if boost(signals.Edit, 0)/float64(rrfK+2) <= 1/float64(rrfK+1) {
		t.Fatal("an edited document does not overtake its neighbour")
	}
}

func TestNoSignalsSameOrder(t *testing.T) {
	order := []fused{{doc: 3, score: 0.03}, {doc: 1, score: 0.02}, {doc: 2, score: 0.02}, {doc: 9, score: 0.01}}
	want := append([]fused(nil), order...)
	if got := rerank(append([]fused(nil), order...), map[int64]float64{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("no factors: %+v", got)
	}
	// Factors of exactly 1 change nothing either, ties included.
	if got := rerank(append([]fused(nil), order...), map[int64]float64{1: 1, 2: 1, 9: boost(0, 0)}); !reflect.DeepEqual(got, want) {
		t.Fatalf("factors of 1: %+v", got)
	}
	got := rerank(append([]fused(nil), order...), map[int64]float64{2: 1.05})
	if got[1].doc != 2 || got[2].doc != 1 {
		t.Fatalf("a lifted document does not pass its equal: %+v", got)
	}
}

// texts is a made-up source: documents of text by ref, all in one scope
// that everyone reads.
type texts struct{ docs map[string]Doc }

func (*texts) Kinds() []string   { return []string{"file", "mail"} }
func (*texts) Register(*Service) {}
func (x *texts) Load(_ context.Context, _, ref string) (Loaded, error) {
	d, ok := x.docs[ref]
	if !ok {
		return Loaded{}, ErrGone
	}
	body := d.Path
	d.Ref, d.Scope, d.Etag, d.Path = ref, "home:1", "1", "/"+d.Title
	return Loaded{Doc: d, Text: &body}, nil
}
func (*texts) Areas(context.Context, Viewer) ([]Area, error) { return []Area{{Scope: "home:1"}}, nil }
func (*texts) Within(context.Context, Viewer, string) (Area, error) {
	return Area{Scope: "home:1"}, nil
}
func (*texts) Check(_ context.Context, _ Viewer, docs []Candidate) (map[int64]Shown, error) {
	out := map[int64]Shown{}
	for _, d := range docs {
		out[d.ID] = Shown{Title: d.Ref}
	}
	return out, nil
}
func (*texts) Backfill(context.Context, bool) error { return nil }
func (*texts) Reconcile(context.Context) error      { return nil }

func TestThePersonsOwnWorkRanksFirst(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	var ada, ben int64
	for name, id := range map[string]*int64{"ada": &ada, "ben": &ben} {
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
			VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	// Three budgets of one name and the same words (Doc.Path carries the
	// body here), and a message from a colleague. The old budget is the
	// newest file, so by name and date alone it ranks first.
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	body := "The budget for the workshop, with totals by quarter."
	src := map[string]Doc{
		"1": {Kind: "file", Title: "Budget.txt", Path: body, Date: day(20), People: []string{"ada"}},
		"2": {Kind: "file", Title: "Budget.txt", Path: body, Date: day(10), People: []string{"ada"}},
		"3": {Kind: "file", Title: "Budget.txt", Path: body, Date: day(5), People: []string{"cy"}},
		"4": {Kind: "mail", Title: "Budget", Path: "About the budget. " + body, Date: day(1), People: []string{"dee@example.org"}},
	}
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, Reader: scanReader{}})
	s.AddSource(&texts{src})
	s.Register()
	for ref, d := range src {
		if err := s.IndexNow(ctx, d.Kind, ref); err != nil {
			t.Fatal(err)
		}
	}
	find := func(user int64) []string {
		t.Helper()
		res, err := s.Search(ctx, Viewer{ID: user}, Query{Text: "budget", Match: MatchWords})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range res.Hits {
			out = append(out, h.Ref)
		}
		return out
	}
	base := find(ada)
	if len(base) != 4 {
		t.Fatalf("the four: %v", base)
	}
	if again := find(ada); !reflect.DeepEqual(again, base) {
		t.Fatalf("the order is not stable: %v then %v", base, again)
	}
	last := base[len(base)-1]
	add := func(user int64, kind, ref string, points float32, at time.Time) {
		t.Helper()
		if err := s.q.AddSignals(ctx, store.AddSignalsParams{Users: []int64{user}, Kinds: []string{kind}, Refs: []string{ref},
			Points: []float32{points}, Now: at, HalfLife: signals.HalfLife.Seconds()}); err != nil {
			t.Fatal(err)
		}
	}
	// Ada edited the one ranked last a week ago and shared it: first now.
	kind := src[last].Kind
	add(ada, kind, last, signals.Edit+signals.Share, time.Now().Add(-7*24*time.Hour))
	got := find(ada)
	if got[0] != last {
		t.Fatalf("the edited one is not first: %v (was %v)", got, base)
	}
	// The others keep their order among themselves.
	if rest := without(base, last); !reflect.DeepEqual(got[1:], rest) {
		t.Fatalf("the others moved: %v, want %v", got[1:], rest)
	}
	// Ben's results are as they were: Ada's signals are hers alone.
	if b := find(ben); !reflect.DeepEqual(b, base) {
		t.Fatalf("ben's order changed by ada's signals: %v", b)
	}
	// The same edit a year ago has faded to nothing that matters against
	// a fresh one on another document.
	if err := s.q.ClearAllSignals(ctx); err != nil {
		t.Fatal(err)
	}
	add(ada, kind, last, signals.Edit, time.Now().Add(-365*24*time.Hour))
	other := base[len(base)-2]
	add(ada, src[other].Kind, other, signals.Edit, time.Now())
	if got := find(ada); indexOf(got, other) > indexOf(got, last) {
		t.Fatalf("last year's edit outranks today's: %v", got)
	}
	// People: with no signal on any document, the one from the colleague
	// Ada works with rises over its neighbour.
	if err := s.q.ClearAllSignals(ctx); err != nil {
		t.Fatal(err)
	}
	add(ada, signals.KindPerson, "cy", 6, time.Now())
	if got := find(ada); indexOf(got, "3") >= indexOf(base, "3") && indexOf(base, "3") > 0 {
		t.Fatalf("the colleague's file did not rise: %v (was %v)", got, base)
	}
	// Switched off: the fused order, whatever is recorded.
	add(ada, kind, last, 50, time.Now())
	set, err := s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.Signals = false
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if got := find(ada); !reflect.DeepEqual(got, base) {
		t.Fatalf("switched off, the order is %v, want %v", got, base)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM signals`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows left after switching off: %d %v", n, err)
	}
}

func without(list []string, x string) []string {
	var out []string
	for _, v := range list {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

func indexOf(list []string, x string) int {
	for i, v := range list {
		if v == x {
			return i
		}
	}
	return -1
}
