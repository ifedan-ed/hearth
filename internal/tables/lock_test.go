package tables_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/tables"
)

// blockHook holds a write inside its transaction, after its rows are
// written, until released: what a slow answer looks like to a column
// deleted at that moment.
type blockHook struct{ inside, release chan struct{} }

func (h blockHook) RowWritten(context.Context, *store.Queries, store.TblTable, tables.Access, tables.Write) (func(), error) {
	close(h.inside)
	<-h.release
	return nil, nil
}

// TestColumnWaitsForRowsInFlight: a column deleted while a write of rows
// that holds a value under it is in flight waits for that write, then
// drops the value with the rest; the key never outlives its column (a
// later column of the same name, which takes the same key, starts
// empty). On the code before, the delete went through at once, the
// write committed after it, and its value stayed under the dead key to
// show up in the next "Comment" column.
func TestColumnWaitsForRowsInFlight(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Answers"})
	w.must(err)
	ada := w.svc.Open(w.ada, tb.ID)
	comment, err := w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Comment", Kind: "text"})
	w.must(err)

	hook := blockHook{inside: make(chan struct{}), release: make(chan struct{})}
	slow := func(ctx context.Context, q *store.Queries) (store.TblTable, tables.Access, error) {
		t, a, err := ada(ctx, q)
		a.Hooks = hook
		return t, a, err
	}
	added := make(chan error, 1)
	var row tables.Row
	go func() {
		var err error
		row, err = w.svc.AddRow(ctx, slow, map[string]any{"title": "late", "comment": "kept?"})
		added <- err
	}()
	<-hook.inside
	deleted := make(chan error, 1)
	go func() { deleted <- w.svc.DeleteColumn(ctx, ada, comment.ID) }()
	select {
	case err := <-deleted:
		t.Fatalf("the column went while a row with a value under it was being written: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(hook.release)
	w.must(<-added)
	w.must(<-deleted)

	r, err := w.q.GetRow(ctx, store.GetRowParams{ID: row.ID, TableID: tb.ID})
	w.must(err)
	var data map[string]any
	w.must(json.Unmarshal(r.Data, &data))
	if _, ok := data[comment.Key]; ok || data["title"] != "late" {
		t.Fatalf("the row after its column went: %s", r.Data)
	}
	again, err := w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Comment", Kind: "text"})
	w.must(err)
	got, err := w.svc.Row(ctx, ada, row.ID)
	w.must(err)
	if again.Key != comment.Key || got.Data[again.Key] != nil {
		t.Fatalf("a new column of the old name shows the old value: key %q, %v", again.Key, got.Data)
	}
}
