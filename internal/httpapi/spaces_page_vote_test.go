package httpapi_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/spaces"
)

// Hold the request while the first writer takes the page. Only release
// it once the second writer is waiting too. This exercises the two
// orders without relying on a delay to pick the winner.
func TestSpacePageEditAndVote(t *testing.T) {
	w := newSpaceWorld(t)
	must(t, w.owner.do("PUT", w.base, map[string]any{"title": "Crew", "pageApproval": true}), 200)
	for _, tc := range []struct {
		name      string
		editFirst bool
		over      string
		setup     bool
	}{
		{name: "edit withdraws the pending request", editFirst: true},
		{name: "vote publishes only the reviewed draft"},
		{name: "conditional edit sees the new version", over: "0.1"},
		{name: "space setup follows a home page vote", setup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var id int64
			if tc.setup {
				home := must(t, w.member.do("GET", "/api/v1/space-at/"+w.slug, nil), 200)
				id = num(t, home.body, "page.id")
				must(t, w.member.do("PUT", w.base+"/pages/"+itoa(id), map[string]any{"title": "Reviewed"}), 200)
			} else {
				p := must(t, w.member.do("POST", w.base+"/pages", map[string]any{"kind": "page", "title": "Reviewed"}), 201)
				id = num(t, p.body, "id")
			}
			path := w.base + "/pages/" + itoa(id)
			submitted := must(t, w.member.do("POST", path+"/publish", map[string]any{}), 200)
			ap := num(t, submitted.body, "approvalId")

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			gate, err := w.e.app.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = gate.Rollback(context.Background()) }()
			if _, err := store.New(gate).LockApprovalStatus(ctx, ap); err != nil {
				t.Fatal(err)
			}
			waiter := func(blocker int32) int32 {
				t.Helper()
				for {
					var pid int32
					if err := gate.QueryRow(ctx, `SELECT coalesce(max(pid),0) FROM pg_locks
						WHERE NOT granted AND $1::integer = ANY(pg_blocking_pids(pid))`, blocker).Scan(&pid); err != nil {
						t.Fatalf("waiting for a writer behind %d: %v", blocker, err)
					}
					if pid != 0 {
						return pid
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			edited, voted := make(chan error, 1), make(chan error, 1)
			edit := func() {
				if tc.setup {
					_, err := w.e.app.Spaces.SetUp(ctx, spaces.Actor{ID: w.ownerID}, w.space, "family", true)
					edited <- err
					return
				}
				_, err := w.e.app.Spaces.SavePage(ctx, spaces.Actor{ID: w.memberID}, w.space, id, spaces.PageEdit{Title: "Unreviewed", Over: tc.over})
				edited <- err
			}
			vote := func() {
				voted <- w.e.app.Spaces.Decide(ctx, spaces.Actor{ID: w.ownerID}, ap, true, "Reviewed")
			}
			first, second := vote, edit
			if tc.editFirst {
				first, second = edit, vote
			}
			go first()
			pid := waiter(int32(gate.Conn().PgConn().PID()))
			go second()
			waiter(pid)
			if err := gate.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			editErr, voteErr := <-edited, <-voted
			status, version, title, state := "approved", "1.1", "Unreviewed", "draft"
			switch {
			case tc.editFirst:
				if f, ok := fault.As(voteErr); !ok || f.Code != "approval_settled" || editErr != nil {
					t.Fatalf("edit: %v, vote: %v", editErr, voteErr)
				}
				status, version = "cancelled", "0.2"
				must(t, w.visitor.do("GET", path, nil), 404)
			case tc.over != "":
				if !errors.Is(editErr, spaces.ErrPageChanged) || voteErr != nil {
					t.Fatalf("edit: %v, vote: %v", editErr, voteErr)
				}
				version, title, state = "1.0", "Reviewed", "published"
			default:
				if editErr != nil || voteErr != nil {
					t.Fatalf("edit: %v, vote: %v", editErr, voteErr)
				}
				if tc.setup {
					// The initial home is 1.0, the vote publishes 2.0,
					// then SetUp publishes its own 3.0.
					version, title, state = "3.0", "Reviewed", "published"
				}
			}
			if !tc.editFirst {
				if got := must(t, w.visitor.do("GET", path, nil), 200); got.body["title"] != "Reviewed" {
					t.Fatalf("published the wrong draft: %s", got.raw)
				}
			}
			got := must(t, w.member.do("GET", path, nil), 200)
			if got.body["state"] != state || got.body["version"] != version || got.body["title"] != title || got.body["approvalId"] != nil {
				t.Fatalf("editor's page: %s", got.raw)
			}
			request, err := store.New(w.e.app.Pool).GetApproval(ctx, ap)
			if err != nil || request.Status != status {
				t.Fatalf("request: %s, want %s, error %v", request.Status, status, err)
			}
		})
	}
}
