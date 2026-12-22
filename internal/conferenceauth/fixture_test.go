package conferenceauth_test

import (
	"bytes"
	"context"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/auth/session"
	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/testenv"
)

// provider stands in for external OAuth and meeting calls only. Storage,
// migrations, browser sessions and atomic claims use real test services.
type provider struct {
	exchanges, refreshes, lookups, dispatches atomic.Int32
	access                                    atomic.Value
	host, org, email                          string
	onRefresh                                 func(string) (api.Tokens, error)
	onIdentity                                func()
	identityErr, createErr                    error
}

func pair(label string) api.Tokens {
	return api.Tokens{AccessToken: "access-" + label, RefreshToken: "refresh-" + label, Expiry: time.Now().Add(time.Hour)}
}

func (p *provider) Exchange(_ context.Context, cfg api.OAuthConfig, code, verifier string) (api.Tokens, error) {
	p.exchanges.Add(1)
	if (cfg.Provider == api.Zoom) != (verifier == "") {
		return api.Tokens{}, api.ErrInvalid
	}
	return pair(code), nil
}

func (p *provider) Refresh(_ context.Context, _ api.OAuthConfig, old string) (api.Tokens, error) {
	p.refreshes.Add(1)
	if p.onRefresh != nil {
		return p.onRefresh(old)
	}
	return pair("rotated"), nil
}

func (p *provider) Identity(_ context.Context, kind api.Provider, _ string) (api.Host, error) {
	p.lookups.Add(1)
	if p.onIdentity != nil {
		p.onIdentity()
	}
	org := p.org
	if kind == api.GoogleMeet {
		org = ""
	}
	return api.Host{Provider: kind, OrganizationID: org, UserID: p.host, Email: p.email}, p.identityErr
}

func (p *provider) record(token string) {
	p.dispatches.Add(1)
	p.access.Store(token)
}

func (p *provider) Create(_ context.Context, _ api.Provider, token string, _ api.Schedule) (api.Meeting, error) {
	p.record(token)
	return api.Meeting{ID: "occurrence"}, p.createErr
}

func (p *provider) Update(_ context.Context, _ api.Provider, token, id string, _ api.Schedule) (api.Meeting, error) {
	p.record(token)
	return api.Meeting{ID: id}, nil
}

func (p *provider) Delete(_ context.Context, _ api.Provider, token, _ string) error {
	p.record(token)
	return nil
}

func (p *provider) EndActiveConference(_ context.Context, token, _ string) error {
	p.record(token)
	return nil
}

// world can open independent service instances on the same stores.
type world struct {
	d            conferenceauth.Deps
	s            *conferenceauth.Service
	p            *provider
	owner, other *session.Session
}

func service(t *testing.T, d conferenceauth.Deps) *conferenceauth.Service {
	t.Helper()
	s, err := conferenceauth.New(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func setup(t *testing.T) *world {
	t.Helper()
	p := &provider{host: "original-host", org: "original-org", email: "organiser@example.org"}
	w := &world{p: p}
	w.d = conferenceauth.Deps{Pool: testenv.Postgres(t), KV: testenv.Valkey(t), Client: p, MasterKey: bytes.Repeat([]byte{7}, 32)}
	w.d.Sessions = session.NewStore(w.d.KV, time.Hour, 24*time.Hour, time.Hour)
	for _, kind := range []api.Provider{api.GoogleMeet, api.Zoom, api.Teams, api.Webex} {
		w.d.Registrations = append(w.d.Registrations, api.OAuthConfig{
			Provider: kind, ClientID: "test-client", ClientSecret: "private-app-key",
			RedirectURL: "https://hearth.example/provider/" + string(kind),
		})
	}
	w.s = service(t, w.d)
	w.owner = w.account(t, "owner", "user")
	w.other = w.account(t, "other", "user")
	return w
}

func (w *world) account(t *testing.T, name, kind string) *session.Session {
	t.Helper()
	var id int64
	err := w.d.Pool.QueryRow(t.Context(), `INSERT INTO users (username, kind, password_hash, webauthn_handle)
		VALUES ($1::text,$2,'x',sha256(convert_to($1::text,'UTF8'))) RETURNING id`, name, kind).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return w.browser(t, id)
}

func (w *world) browser(t *testing.T, id int64) *session.Session {
	t.Helper()
	_, sess, err := w.d.Sessions.Create(t.Context(), id, session.Full, session.SigninPassword, "127.0.0.1", "fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func (w *world) begin(t *testing.T, p api.Provider) string {
	t.Helper()
	link, err := w.s.Begin(t.Context(), w.owner, p)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil || len(u.Query().Get("state")) != 43 || u.Query().Has("client_secret") {
		t.Fatal("invalid provider redirect")
	}
	return u.Query().Get("state")
}

func (w *world) connect(t *testing.T, p api.Provider, code string) conferenceauth.Binding {
	t.Helper()
	conn, err := w.s.Finish(t.Context(), w.owner, p, w.begin(t, p), code)
	if err != nil || conn.Status != "ready" || conn.Provider != p || len(conn.ID) != 43 || conn.Email != w.p.email {
		t.Fatalf("connecting provider: %v", err)
	}
	return conferenceauth.Binding{OwnerID: w.owner.UserID, Provider: p, ConnectionID: conn.ID}
}

func (w *world) change(t *testing.T, query string, arg any) {
	t.Helper()
	tag, err := w.d.Pool.Exec(t.Context(), query, arg)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("fixture update: %v", err)
	}
}

func (w *world) expire(t *testing.T, b conferenceauth.Binding) {
	t.Helper()
	w.change(t, `UPDATE conference_connections SET expires_at = now() - interval '1 minute' WHERE id = $1`, b.ConnectionID)
}
