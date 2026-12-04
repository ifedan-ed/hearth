package files_test

import (
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// TestGuestGetsNoAdminMount: an outside storage the admin offers "to
// everyone" (no owner, no groups) is in a member's tree and never in a
// guest's; nor is one offered to a group the guest was put in. A guest
// sees only what is shared with them. Before ExternalMountsOfUser asked
// who the person is, the guest had both, writable (the identity audit of
// 2026-12-04, item 1).
func TestGuestGetsNoAdminMount(t *testing.T) {
	e := newEnv(t, nil)
	member, guest := e.user("mia"), e.user("gus")
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET kind = 'guest' WHERE id = $1`, guest.ID); err != nil {
		t.Fatal(err)
	}
	guest.Guest = true
	var group int64
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO groups (name) VALUES ('crew') RETURNING id`).Scan(&group); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO group_members (group_id, user_id) VALUES ($1, $2), ($1, $3)`, group, member.ID, guest.ID); err != nil {
		t.Fatal(err)
	}
	for name, groups := range map[string][]int64{"Everyone": {}, "Crew": {group}} {
		if _, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{Name: name, Kind: "local", Params: []byte(`{}`), GroupIds: groups}); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.Invalidate()
	external := func(u files.User) int {
		t.Helper()
		ms, err := e.svc.SyncMounts(e.ctx, u, false)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range ms {
			if strings.HasPrefix(m.ID, files.MountExternal+":") {
				n++
			}
		}
		return n
	}
	if n := external(member); n != 2 {
		t.Fatalf("the member has %d of the admin's storages, want 2", n)
	}
	if n := external(guest); n != 0 {
		t.Fatalf("the guest has %d of the admin's storages, want none", n)
	}
}
