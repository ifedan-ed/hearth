package references

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/csl"
	"hearth/internal/db/store"
)

// Two team members add one paper by every route, including a retry
// before the first paste replies. Holding just the library row stops
// each writer, either at the gate or (without it) at the insert's
// foreign-key check. Wait for the whole queue before releasing the row.
func TestConcurrentReferenceAdds(t *testing.T) {
	w := newCheckWorld(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// With the server's default set to keep a transaction's first
	// snapshot, a writer must still see what committed while it waited.
	cfg := w.pool.Config()
	cfg.ConnConfig.RuntimeParams["default_transaction_isolation"] = "repeatable read"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w.s.pool, w.s.q = pool, store.New(pool)
	g := w.teamLib
	other, err := w.s.Authorize(ctx, w.ann, Target{Kind: OnLibrary, ID: g.Library}, NeedEdit)
	if err != nil {
		t.Fatal(err)
	}
	const pmid = "31194879"
	file := []byte(`[{"type":"article-journal","title":"Inhaled corticosteroids in children","PMID":"31194879"}]`)
	paths := []string{"manual", "file", "search", "paste", "retry"}
	var folders []int64
	for _, path := range paths {
		f, err := w.s.CreateCollection(ctx, g, CollectionEdit{Name: path})
		if err != nil {
			t.Fatal(err)
		}
		folders = append(folders, f.ID)
	}
	// Each result names the same stored record. Just one is new.
	type result struct {
		path     string
		id       int64
		existing bool
		err      error
	}
	add := func(path string, folder int64) result {
		var got Imported
		var err error
		switch path {
		case "manual":
			r, err := w.s.Create(ctx, w.ann, other, NewRecord{CSL: csl.Item{Type: "article-journal", PMID: pmid}, Collection: folder})
			return result{path, r.ID, r.Existing, err}
		case "search":
			r, err := w.s.AddFromPubMed(ctx, w.ann, other, []string{pmid}, folder)
			if err != nil || len(r) != 1 {
				return result{path: path, err: fmt.Errorf("papers %v, error %v", r, err)}
			}
			return result{path, r[0].ID, r[0].Exists, nil}
		case "file":
			got, err = w.s.ImportFile(ctx, w.dan, g, "paper.json", file, ImportOptions{Collection: folder})
		default:
			got, err = w.s.ImportIDs(ctx, w.dan, g, pmid, folder)
		}
		if err == nil && got.Added == 1 && len(got.IDs) == 1 && got.Duplicates == 0 {
			return result{path, got.IDs[0], false, nil}
		}
		if err == nil && got.Added == 0 && got.Duplicates == 1 && got.Linked == 1 && len(got.Existing) == 1 {
			return result{path, got.Existing[0].ID, true, nil}
		}
		return result{path: path, err: fmt.Errorf("import %+v, error %v", got, err)}
	}
	hold, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var writers sync.WaitGroup
	defer writers.Wait()
	defer func() { _ = hold.Rollback(context.Background()) }()
	if _, err := hold.Exec(ctx, "SELECT id FROM ref_libraries WHERE id=$1 FOR UPDATE", g.Library); err != nil {
		t.Fatal(err)
	}
	done := make(chan result, len(paths))
	for i, path := range paths {
		writers.Go(func() { done <- add(path, folders[i]) })
	}
	for {
		// A waiter can queue behind a previous waiter on the same row.
		var waiting int
		err := hold.QueryRow(ctx, `WITH RECURSIVE blocked(pid) AS (
			SELECT pg_backend_pid()
			UNION
			SELECT l.pid FROM pg_locks l JOIN blocked b ON b.pid = ANY(pg_blocking_pids(l.pid))
			WHERE NOT l.granted
		) SELECT count(*)-1 FROM blocked`).Scan(&waiting)
		if err != nil {
			t.Fatalf("waiting for writers: %v", err)
		}
		if waiting == len(paths) {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("%s finished before the library lock was released: %+v", r.path, r)
		case <-time.After(5 * time.Millisecond):
		}
	}
	// Lookups must finish before the lock, and the same paper in a
	// different library must not wait behind any of these writers.
	w.callsMu.Lock()
	calls := len(w.calls)
	w.callsMu.Unlock()
	if calls != len(paths) {
		t.Errorf("only %d of %d source checks ran before the lock", calls, len(paths))
	}
	if got, err := w.s.ImportIDs(ctx, w.dan, w.personal, pmid, 0); err != nil || got.Added != 1 {
		t.Fatalf("independent addition %+v, error %v", got, err)
	}
	start := time.Now()
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var saved []int64
	var added int
	for range paths {
		r := <-done
		if r.err != nil || r.id == 0 {
			t.Fatalf("%s: %+v", r.path, r)
		}
		if !r.existing {
			added++
		}
		saved = append(saved, r.id)
	}
	slices.Sort(saved)
	elapsed := time.Since(start)
	var records int
	if err := w.pool.QueryRow(ctx, "SELECT count(*) FROM ref_items WHERE library_id=$1", g.Library).Scan(&records); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d simultaneous adds after release in %v, %d stored, %d new, IDs %v", len(paths), elapsed, records, added, saved)
	if records != 1 || added != 1 || saved[0] != saved[len(saved)-1] {
		t.Fatal("the same paper was added more than once")
	}
	r, err := w.s.Get(ctx, w.dan, g, saved[0])
	slices.Sort(r.Collections)
	if err != nil || !slices.Equal(r.Collections, folders) || r.CSL.PMID != pmid {
		t.Fatalf("record %d in collections %v, want %v, error %v", saved[0], r.Collections, folders, err)
	}
	copied, err := w.s.ImportFile(ctx, w.dan, g, "paper.json", file, ImportOptions{Copies: true})
	if err != nil || copied.Added != 1 || copied.Duplicates != 0 || len(copied.IDs) != 1 || copied.IDs[0] == saved[0] {
		t.Fatalf("intentional copy %+v, error %v", copied, err)
	}
}

// Listing includes an upsert of the personal library. An import in
// progress there must not stop that upsert or hide the other libraries.
func TestConcurrentReferenceAddsKeepListsReadable(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := w.s.q.WithTx(tx).RefLockAdds(ctx, w.personal.Library); err != nil {
		t.Fatal(err)
	}
	libs, err := w.s.Libraries(ctx, w.dan)
	if err != nil || len(libs) != 2 || libs[0].ID != w.personal.Library {
		t.Fatalf("libraries %+v while adding, error %v", libs, err)
	}
}
