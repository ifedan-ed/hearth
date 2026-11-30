package comments_test

import (
	"context"
	"log/slog"
	"testing"

	"hearth/internal/comments"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/notifications"
	"hearth/internal/testenv"
)

// Threads one level deep, mentions only of readers and each told once,
// edits by the author only, resolving by the starter or an editor, and a
// thread's replies going with it.
func TestThreads(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	q := store.New(pool)
	user := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ada, ben, cy := user("ada"), user("ben"), user("cy")
	readers := map[int64]bool{ada: true, ben: true}
	target := func(manage bool) comments.Target {
		return comments.Target{Kind: comments.KindRow, ID: 42, Title: "Row 42", Link: "/tables/1?row=42", CanManage: manage,
			MayRead: func(_ context.Context, id int64) (bool, error) { return readers[id], nil }}
	}
	s := comments.New(notifications.New(pool, events.NewHub(testenv.Valkey(t), slog.Default()), nil))
	told := func(id int64) int {
		var n int
		_ = pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id = $1", id).Scan(&n)
		return n
	}
	if _, _, err := s.Add(ctx, q, ada, "Ada", target(false), 0, "see @cy", []int64{cy}); err == nil {
		t.Fatal("a person who cannot read the row was mentioned")
	}
	first, after, err := s.Add(ctx, q, ada, "Ada", target(false), 0, "please check, @ben", []int64{ben, ben, ada})
	if err != nil {
		t.Fatal(err)
	}
	after()
	if told(ben) != 1 || told(ada) != 0 {
		t.Fatalf("told ben %d, ada %d", told(ben), told(ada))
	}
	reply, _, err := s.Add(ctx, q, ben, "Ben", target(false), first.ID, "done", nil)
	if err != nil || reply.ParentID != first.ID {
		t.Fatalf("reply %+v %v", reply, err)
	}
	deeper, _, err := s.Add(ctx, q, ada, "Ada", target(false), reply.ID, "thanks", nil)
	if err != nil || deeper.ParentID != first.ID {
		t.Fatalf("a reply to a reply left the thread: %+v %v", deeper, err)
	}
	if _, err := s.Edit(ctx, q, ben, "Ben", target(true), first.ID, "changed", nil); err != fault.Forbidden {
		t.Fatalf("someone else's comment edited: %v", err)
	}
	if _, err := s.Edit(ctx, q, ada, "Ada", target(false), first.ID, "please check again, @ben", []int64{ben}); err != nil {
		t.Fatal(err)
	}
	if told(ben) != 1 {
		t.Fatal("an edit told an already mentioned person again")
	}
	if err := s.Resolve(ctx, q, ben, target(false), first.ID, true); err != fault.Forbidden {
		t.Fatalf("resolved by someone not its starter nor an editor: %v", err)
	}
	if err := s.Resolve(ctx, q, ben, target(true), reply.ID, true); err == nil {
		t.Fatal("a thread resolved at a reply")
	}
	if err := s.Resolve(ctx, q, ben, target(true), first.ID, true); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx, q, ada, target(false))
	if err != nil || len(list) != 3 || !list[0].Resolved || !list[0].Mine || list[0].Body != "please check again, @ben" || list[1].AuthorName != "ben" {
		t.Fatalf("list %+v %v", list, err)
	}
	if _, err := s.List(ctx, q, ada, comments.Target{Kind: comments.KindPage, ID: 42}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, q, ada, target(false), first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(ctx, q, ada, target(false)); len(list) != 0 {
		t.Fatalf("replies outlived their thread: %+v", list)
	}
}
