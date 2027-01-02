package references

import (
	"context"
	"testing"
	"time"
)

// TestCollectionsInsideEachOther: two moves at once, each putting one of
// two collections under the other, and only one of them happens. Where
// two are stored so already, moving a third under them comes to an end.
func TestCollectionsInsideEachOther(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	g := w.teamLib
	var ids []int64
	for _, name := range []string{"A", "B", "C"} {
		c, err := w.s.CreateCollection(ctx, g, CollectionEdit{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}
	a, b, c := ids[0], ids[1], ids[2]

	hold, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(context.Background()) }()
	if err := w.s.q.WithTx(hold).RefLockAdds(ctx, g.Library); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { done <- w.s.UpdateCollection(ctx, g, a, CollectionEdit{Name: "A", Parent: b}) }()
	go func() { done <- w.s.UpdateCollection(ctx, g, b, CollectionEdit{Name: "B", Parent: a}) }()
	select {
	case err := <-done:
		t.Fatalf("a move did not wait for the library: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	refused := 0
	for range 2 {
		if <-done != nil {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d of the two moves were refused, want one", refused)
	}

	if _, err := w.pool.Exec(ctx, `UPDATE ref_collections SET parent_id = CASE id WHEN $1 THEN $2::bigint ELSE $1 END WHERE id IN ($1, $2)`, a, b); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	up, err := w.s.q.RefCollectionAncestors(short, a)
	if err != nil || len(up) != 2 {
		t.Fatalf("above A: %v, %v", up, err)
	}
	if err := w.s.UpdateCollection(short, g, c, CollectionEdit{Name: "C", Parent: a}); err != nil {
		t.Fatalf("moving C: %v", err)
	}
}
