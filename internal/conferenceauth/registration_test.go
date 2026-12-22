package conferenceauth_test

import (
	"errors"
	"testing"

	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
)

func TestRegisteredGrant(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Teams, "original")
	var saved string
	if err := w.d.Pool.QueryRow(t.Context(), "SELECT registration FROM conference_connections WHERE id=$1", b.ConnectionID).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if !w.s.Registered(b.Provider, saved) || w.s.Registered(api.Zoom, saved) || w.s.Registered(b.Provider, "") {
		t.Fatal("registration was not pinned to its provider")
	}
	d := w.d
	d.Registrations = append([]api.OAuthConfig{}, d.Registrations...)
	for i := range d.Registrations {
		d.Registrations[i].ClientSecret = "new-secret"
	}
	if !service(t, d).Registered(b.Provider, saved) {
		t.Fatal("rotating the application secret changed its registration")
	}
	for i := range d.Registrations {
		d.Registrations[i].ClientID = "another-client"
	}
	if service(t, d).Registered(b.Provider, saved) {
		t.Fatal("changed registration could release a guest link")
	}
	d.Registrations = nil
	if service(t, d).Registered(b.Provider, saved) {
		t.Fatal("an unconfigured provider retained its registration")
	}
}

func TestStaleVerificationRequiresOriginalHost(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.Teams, "original")
	w.change(t, `UPDATE conference_connections SET status='checking', updated_at=now()-interval '2 minutes' WHERE id=$1`, b.ConnectionID)
	w.p.org = "different-tenant"
	if _, err := w.s.Finish(ctx, w.owner, b.Provider, w.begin(t, b.Provider), "another"); !errors.Is(err, conferenceauth.ErrHost) {
		t.Fatal("stale verification allowed a different tenant to adopt the connection")
	}
	if rows, err := w.s.List(ctx, b.OwnerID); err != nil || len(rows) != 1 || rows[0].ID != b.ConnectionID || rows[0].Status != "reconnect" {
		t.Fatal("wrong-host consent displaced the stalled connection")
	}
	w.p.org = "original-org"
	if got := w.connect(t, b.Provider, "renewed"); got != b {
		t.Fatal("original host lost its pinned connection")
	}
}

// TestWebexConnection connects a Webex account as Zoom's are (with a
// PKCE verifier) and counts it for Administration, Meetings.
func TestWebexConnection(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Webex, "first")
	rows, err := w.s.List(t.Context(), b.OwnerID)
	if err != nil || len(rows) != 1 || rows[0].Provider != api.Webex || rows[0].Status != "ready" {
		t.Fatalf("Webex connection not listed: %v", err)
	}
	counts, err := w.s.Connected(t.Context())
	if err != nil || counts[api.Webex] != 1 || counts[api.Zoom] != 0 {
		t.Fatalf("Webex connection not counted: %v %v", counts, err)
	}
}
