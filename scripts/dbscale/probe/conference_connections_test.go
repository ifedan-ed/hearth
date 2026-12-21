//go:build dbprobe

package probe

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeConferenceConnections measures migration 249 against populated
// users and the account reads and refresh writes on the resulting table.
// The old schema has no provider accounts, so there is no prior read plan.
func TestProbeConferenceConnections(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 248); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	at := time.Now()
	if err := db.MigrateTo(ctx, pool, 249); err != nil {
		t.Fatal(err)
	}
	t.Logf("migration 00249 took %s", time.Since(at).Round(time.Millisecond))
	exec(t, pool, scaleFixture(t, "conference_connections"))
	var user int64
	if err := pool.QueryRow(ctx, "SELECT min(id) FROM users").Scan(&user); err != nil {
		t.Fatal(err)
	}
	r := &probeRead{Pool: pool}
	q := store.New(r)
	const table = "conference_connections"
	rows, err := q.ConferenceList(ctx, user)
	if err != nil || len(rows) != 3 || rows[2].Provider != "zoom" {
		t.Fatalf("wrong provider list: %v", err)
	}
	r.measure(t, "ConferenceList", table)
	target, err := q.ConferenceTarget(ctx, store.ConferenceTargetParams{UserID: user, Provider: "zoom"})
	if err != nil || target.ID != rows[2].ID || target.Busy {
		t.Fatalf("wrong sign-in target: %v", err)
	}
	r.measure(t, "ConferenceTarget", table)
	arg := store.ConferenceForMeetingParams{ID: target.ID, UserID: user, Provider: "zoom", Registration: strings.Repeat("r", 43)}
	c, err := q.ConferenceForMeeting(ctx, arg)
	if err != nil || c.UserID != user || len(c.AccessSealed) != 768 || len(c.RefreshSealed) != 512 {
		t.Fatalf("wrong meeting connection: %v", err)
	}
	r.measure(t, "ConferenceForMeeting", table)
	claim := store.ConferenceTransitionParams{
		ID: c.ID, UserID: user, Provider: c.Provider, Registration: c.Registration,
		Generation: c.Generation, PriorStatus: "ready", NextStatus: "refreshing",
	}
	measureMeetingWrite(t, r, "ConferenceTransition claim", 1, func(q *store.Queries) error {
		_, err := q.ConferenceTransition(ctx, claim)
		return err
	})
	if n, err := q.ConferenceTransition(ctx, claim); err != nil || n != 1 {
		t.Fatalf("claim: %v", err)
	}
	measureMeetingWrite(t, r, "ConferenceTransition stale claim", 0, func(q *store.Queries) error {
		_, err := q.ConferenceTransition(ctx, claim)
		return err
	})
	measureMeetingWrite(t, r, "ConferenceReplace rotated pair", 1, func(q *store.Queries) error {
		_, err := q.ConferenceReplace(ctx, store.ConferenceReplaceParams{
			ID: c.ID, UserID: user, Provider: c.Provider, Registration: c.Registration,
			Generation: c.Generation, PriorStatus: "refreshing", NextStatus: "checking",
			HostID: c.HostID, OrgID: c.OrgID, Email: c.Email, AccessSealed: c.RefreshSealed,
			RefreshSealed: c.AccessSealed, ExpiresAt: c.ExpiresAt.Add(time.Hour),
		})
		return err
	})
	// A disconnected member still has a provider version. Exercise the
	// extra lookup and its conditional claim on populated tables.
	if n, err := q.ConferenceDisconnect(ctx, store.ConferenceDisconnectParams{
		UserID: user, ID: c.ID, Provider: c.Provider,
	}); err != nil || n != 1 {
		t.Fatal("disconnect", err)
	}
	target, err = q.ConferenceTarget(ctx, store.ConferenceTargetParams{UserID: user, Provider: c.Provider})
	if err != nil || target.ID != "" || target.Generation != 1 {
		t.Fatal("missing connection version", err)
	}
	indexed := []string{table, "conference_connection_versions"}
	r.measure(t, "ConferenceTarget after disconnect", indexed...)
	measureWrite(t, r, "ConferenceAttach after disconnect", 1, indexed, func(q *store.Queries) error {
		_, err := q.ConferenceAttach(ctx, store.ConferenceAttachParams{
			UserID: user, ID: strings.Repeat("x", 43), Provider: c.Provider, Registration: c.Registration,
			HostID: c.HostID, OrgID: c.OrgID, Email: c.Email, AccessSealed: c.AccessSealed,
			RefreshSealed: c.RefreshSealed, ExpiresAt: c.ExpiresAt, Generation: target.Generation,
		})
		return err
	})
}
