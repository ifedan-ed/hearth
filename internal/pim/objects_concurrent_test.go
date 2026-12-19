package pim_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// Force a writer to wait after it has read the source and before its
// mutation. Another device moves the source, preserving the ETag. Any
// operation against the old address must fail without touching the new
// collection or the prospective overwrite target.
func TestObjectWriteAgainstConcurrentMove(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	src := e.cal(ada, pim.DefaultCalendar)
	newCal := func(name string) pim.Collection {
		c, err := e.p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindCalendar, Name: name, Components: []string{pim.CompEvent}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	other, dst := newCal("Private"), newCal("Team")
	for _, op := range []string{"save", "delete", "move", "replace after edit"} {
		t.Run(op, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			makeEvent := func(c pim.Collection, name string) pim.Object {
				t.Helper()
				ev, err := e.p.CreateEvent(ctx, ada, c, pim.Event{Title: name, Start: "2027-01-08T11:00:00", End: "2027-01-08T12:00:00", TimeZone: "UTC"})
				if err != nil {
					t.Fatal(err)
				}
				o, err := e.p.Object(ctx, ada, c, ev.URI)
				if err != nil {
					t.Fatal(err)
				}
				return o
			}
			old, keep := makeEvent(src, "Original"), makeEvent(dst, "Unrelated")
			tx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			q := store.New(tx)
			tok, err := q.BumpSyncToken(ctx, src.ID)
			if err != nil {
				t.Fatal(err)
			}
			changed := op == "replace after edit"
			if changed {
				// Same row and address, but the revision the pending move
				// saw is no longer current.
				_, err = tx.Exec(ctx, `UPDATE pim_objects SET etag = 'new-version', title = 'Newer',
					data = replace(data, 'Original', 'Newer') WHERE id = $1`, old.ID)
			} else {
				_, err = q.MoveObject(ctx, store.MoveObjectParams{ID: old.ID, FromCollection: src.ID, FromUri: old.URI, PreviousTag: old.ETag, ToCollection: other.ID, Uri: old.URI})
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := q.AddChange(ctx, store.AddChangeParams{CollectionID: src.ID, Uri: old.URI, Token: tok, Deleted: !changed}); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				var err error
				switch op {
				case "save":
					_, _, err = e.p.PutObject(ctx, ada, src, old.URI, []byte(strings.Replace(old.Data, "Original", "Clobber", 1)), pim.Put{Origin: "web", IfMatch: old.ETag})
				case "delete":
					err = e.p.DeleteObject(ctx, ada, src, old.URI, pim.Put{Origin: "dav", IfMatch: old.ETag})
				default:
					_, _, err = e.p.MoveObjectWith(ctx, ada, src, old.URI, dst, keep.URI, pim.Move{Overwrite: true, IfMatch: old.ETag})
				}
				done <- err
			}()
			for {
				var waiting bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("second writer never waited for the lock: %v", err)
				case <-time.After(5 * time.Millisecond):
				}
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, pim.ErrPrecondition) {
				t.Fatalf("concurrent %s returned %v", op, err)
			}
			where, want := other, "Original"
			if changed {
				where, want = src, "Newer"
			}
			got, err := e.p.Object(ctx, ada, where, old.URI)
			if err != nil || got.ID != old.ID || got.Title != want {
				t.Fatalf("stored source after %s: %q, %v", op, got.Title, err)
			}
			if target, err := e.p.Object(ctx, ada, dst, keep.URI); err != nil || target.ID != keep.ID || target.Data != keep.Data {
				t.Fatalf("lost target after %s: %v", op, err)
			}
			if current, err := e.q.GetCollection(ctx, src.ID); err != nil || current.SyncToken != tok {
				t.Fatalf("failed %s left a change: %d != %d (%v)", op, current.SyncToken, tok, err)
			}
		})
	}
}
