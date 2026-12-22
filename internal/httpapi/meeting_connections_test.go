package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/session"
	"hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/config"
	"hearth/internal/httpapi"
	"hearth/internal/observe"
)

const meetingRoot = "/api/v1/meeting-connections"

func TestMeetingConnectionsOff(t *testing.T) {
	e := newEnv(t)
	if e.app.Conferences != nil {
		t.Fatal("configured a client with no registrations")
	}
	e.user("organiser", false, "user")
	c := e.client()
	must(t, c.signin("organiser", pw), 200)
	r := must(t, c.do("GET", meetingRoot, nil), 200)
	if len(r.body["available"].([]any)) != 0 || len(r.body["connections"].([]any)) != 0 {
		t.Fatal("expected empty meeting settings")
	}
	if r := must(t, c.do("POST", meetingRoot+"/zoom/start", nil), 400); r.code() != "conference_unavailable" {
		t.Fatal("missing unavailable response")
	}
}

func meetingRegistrations() []conferenceapi.OAuthConfig {
	var out []conferenceapi.OAuthConfig
	for _, p := range []conferenceapi.Provider{conferenceapi.GoogleMeet, conferenceapi.Zoom, conferenceapi.Teams, conferenceapi.Webex} {
		out = append(out, conferenceapi.OAuthConfig{
			Provider: p, ClientID: "sample-client", ClientSecret: "private-file-value",
			RedirectURL: "https://hearth.example.org" + meetingRoot + "/" + string(p) + "/callback",
		})
	}
	return out
}

// TestMeetingConnectionsBrowser exercises actual app wiring. Starting a
// consent builds a URL locally. No callback here can contact a provider.
func TestMeetingConnectionsBrowser(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Conferences = meetingRegistrations() })
	if e.app.Conferences == nil || e.app.Talk != nil {
		t.Fatal("wrong meeting service")
	}
	e.user("organiser", false, "user")
	e.user("guest", false, "guest")
	user, guest, native := e.client(), e.client(), e.appClient()
	must(t, user.signin("organiser", pw), 200)
	must(t, guest.signin("guest", pw), 200)
	must(t, native.signin("organiser", pw), 200)
	device := e.client()
	device.basic = []string{"organiser", "device-password"}
	start := meetingRoot + "/zoom/start"
	for _, c := range []*client{guest, native, device} {
		must(t, c.do("GET", meetingRoot, nil), 403)
		must(t, c.do("POST", start, nil), 403)
		must(t, c.do("DELETE", meetingRoot+"/zoom/other", nil), 403)
	}
	must(t, e.client().do("POST", start, nil), 401)
	if r := user.do("GET", start, nil); r.status != 404 && r.status != 405 {
		t.Fatalf("GET could initiate a consent: %d", r.status)
	}
	token := user.csrf
	user.csrf = ""
	if r := must(t, user.do("POST", start, nil), 403); r.code() != "csrf" {
		t.Fatal("missing CSRF refusal")
	}
	must(t, user.do("DELETE", meetingRoot+"/zoom/other", nil), 403)
	user.csrf = token
	user.origin = "https://other.example.org"
	must(t, user.do("POST", start, nil), 403)
	user.origin = e.base
	user.extra = http.Header{"Sec-Fetch-Site": {"cross-site"}}
	must(t, user.do("POST", start, nil), 403)
	must(t, user.do("POST", meetingRoot+"/unknown/start", nil), 400)
	list := must(t, user.do("GET", meetingRoot, nil), 200)
	if len(list.body["available"].([]any)) != 4 || len(list.body["connections"].([]any)) != 0 {
		t.Fatal("expected four available providers")
	}
	for _, reg := range e.cfg.Conferences {
		r := must(t, user.do("POST", meetingRoot+"/"+string(reg.Provider)+"/start?next=https://other.example.org", nil), 200)
		u, err := url.Parse(r.body["url"].(string))
		if err != nil || len(r.body) != 1 || u.Scheme != "https" || len(u.Query().Get("state")) != 43 ||
			u.Query().Get("redirect_uri") != reg.RedirectURL || u.Query().Has("code_verifier") ||
			strings.Contains(u.String(), reg.ClientSecret) || strings.Contains(u.String(), token) ||
			strings.Contains(u.String(), "other.example.org") || r.header.Get("Cache-Control") != "no-store" {
			t.Fatal("untrusted redirect, exposed credential or missing state")
		}
	}
}

// meetingStandIn replaces only the external exchange and identity request.
type meetingStandIn struct {
	conferenceauth.Client
	calls int
}

func (p *meetingStandIn) Exchange(_ context.Context, cfg conferenceapi.OAuthConfig, code, verifier string) (conferenceapi.Tokens, error) {
	p.calls++
	if code != "private-code" || cfg.Provider != conferenceapi.Teams || verifier == "" {
		return conferenceapi.Tokens{}, errors.New("private-provider-error")
	}
	return conferenceapi.Tokens{AccessToken: "private-access", RefreshToken: "private-refresh", Expiry: time.Now().Add(time.Hour)}, nil
}

func (p *meetingStandIn) Identity(_ context.Context, provider conferenceapi.Provider, token string) (conferenceapi.Host, error) {
	if token != "private-access" {
		return conferenceapi.Host{}, conferenceapi.ErrInvalid
	}
	return conferenceapi.Host{Provider: provider, OrganizationID: "private-org", UserID: "private-host", Email: "host@example.org"}, nil
}

func TestMeetingConnectionsCallback(t *testing.T) {
	e := newEnv(t)
	user := e.user("owner", false, "user")
	other := e.user("other", false, "user")
	sessions := e.app.Auth.Sessions()
	type browser struct {
		token string
		sess  *session.Session
	}
	signin := func(id int64) browser {
		token, sess, err := sessions.Create(t.Context(), id, session.Full, session.SigninPassword, "127.0.0.1", "fixture", false)
		if err != nil {
			t.Fatal(err)
		}
		return browser{token, sess}
	}
	owner, second, stranger := signin(user.ID), signin(user.ID), signin(other.ID)
	provider := &meetingStandIn{}
	registrations := meetingRegistrations()
	svc, err := conferenceauth.New(conferenceauth.Deps{
		Pool: e.app.Pool, KV: e.app.KV, MasterKey: e.cfg.MasterKey, Sessions: sessions,
		Registrations: registrations, Client: provider,
	})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	const origin = "https://hearth.example.org"
	public, _ := url.Parse(origin)
	handler := func(service *conferenceauth.Service) http.Handler {
		cfg := &config.Config{PublicURL: public, MasterKey: e.cfg.MasterKey}
		if service != nil {
			cfg.Conferences = registrations
		}
		mux := http.NewServeMux()
		api := httpapi.New(mux, httpapi.Deps{
			Config: cfg, Auth: e.app.Auth, Users: e.app.Users, Pool: e.app.Pool, Conferences: service, Log: logger,
		})
		observed := observe.HTTP(logger, observe.Pattern(mux))
		return api.SecurityHeaders(api.Client(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" || strings.Contains(r.RequestURI, "?") {
				t.Fatal("provider reply reached the request logger")
			}
			observed.ServeHTTP(w, r)
		})))
	}
	h := handler(svc)
	do := func(as browser, method, path string) resp {
		t.Helper()
		r := httptest.NewRequest(method, origin+meetingRoot+path, nil)
		if as.sess != nil {
			r.AddCookie(&http.Cookie{Name: "__Host-hearth", Value: as.token})
			if method == "POST" || method == "DELETE" {
				r.Header.Set("X-CSRF-Token", as.sess.CSRF)
				r.Header.Set("Origin", origin)
			}
		}
		if strings.Contains(path, "/callback") {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		out := resp{status: w.Code, raw: w.Body.Bytes(), header: w.Header()}
		_ = json.Unmarshal(out.raw, &out.body)
		return out
	}
	states := []string{}
	start := func() string {
		t.Helper()
		r := must(t, do(owner, "POST", "/teams/start"), 200)
		link := r.body["url"].(string)
		u, err := url.Parse(link)
		if err != nil || len(u.Query().Get("state")) != 43 || strings.Contains(link, owner.token) ||
			strings.Contains(link, owner.sess.ID) || strings.Contains(link, owner.sess.CSRF) {
			t.Fatal("bad authorisation URL")
		}
		state := u.Query().Get("state")
		states = append(states, state)
		return state
	}
	returned := func(as browser, method, p, reply, want string) {
		t.Helper()
		r := do(as, method, "/"+p+"/callback?"+reply)
		if r.status != 303 || r.header.Get("Location") != "/settings/meetings?result="+want ||
			r.header.Get("Cache-Control") != "no-store" || r.header.Get("Referrer-Policy") != "no-referrer" ||
			r.header.Get("Set-Cookie") != "" || len(r.raw) != 0 {
			t.Fatalf("unsafe or unexpected %s callback, wanted %s, status %d", p, want, r.status)
		}
	}
	state := start()
	valid := "state=" + state + "&code=private-code&next=https://other.example.org&email=attacker@example.org"
	for _, as := range []browser{{}, second, stranger} {
		returned(as, "GET", "teams", valid, "failed")
	}
	returned(owner, "GET", "zoom", valid, "failed")
	returned(owner, "HEAD", "teams", valid, "failed")
	returned(owner, "GET", "teams", valid+"&%73tate="+state, "failed")
	returned(owner, "GET", "teams", valid+"&error=%ZZ", "failed")
	if provider.calls != 0 {
		t.Fatal("provider contacted with invalid callback")
	}
	returned(owner, "GET", "teams", valid, "connected")
	returned(owner, "GET", "teams", valid, "failed")
	denied := "state=" + start() + "&error=access_denied&error_description=private-text"
	returned(owner, "GET", "teams", denied, "cancelled")
	returned(owner, "GET", "teams", denied, "failed")
	for _, extra := range []string{"&code=second", "&%63ode=second", "&error=access_denied", "&error="} {
		reply := "state=" + start() + "&code=private-code"
		returned(owner, "GET", "teams", reply+extra, "failed")
		returned(owner, "GET", "teams", reply, "failed")
	}
	if provider.calls != 1 {
		t.Fatal("duplicated, ambiguous or denied consent reached the provider")
	}
	failed := "state=" + start() + "&code=private-bad-code"
	returned(owner, "GET", "teams", failed, "failed")
	returned(owner, "GET", "teams", failed, "failed")
	if provider.calls != 2 {
		t.Fatal("wrong number of exchanges after provider failure")
	}
	stale := "state=" + start() + "&code=private-code"
	if err := sessions.Delete(t.Context(), owner.sess); err != nil {
		t.Fatal(err)
	}
	returned(owner, "GET", "teams", stale, "failed")
	if provider.calls != 2 {
		t.Fatal("expired browser reached the provider")
	}
	list := must(t, do(second, "GET", ""), 200)
	rows := list.body["connections"].([]any)
	if len(rows) != 1 || bytes.Contains(list.raw, []byte("private-")) {
		t.Fatal("missing connection or exposed private data")
	}
	row := rows[0].(map[string]any)
	if len(row) != 4 || row["email"] != "host@example.org" || row["provider"] != "teams" || row["status"] != "ready" {
		t.Fatal("untrusted or incomplete meeting account")
	}
	id := row["id"].(string)
	if r := must(t, do(stranger, "GET", ""), 200); len(r.body["connections"].([]any)) != 0 {
		t.Fatal("another member can see the connection")
	}
	must(t, do(stranger, "DELETE", "/teams/"+id), 404)
	must(t, do(second, "DELETE", "/zoom/"+id), 404)
	// Disabling the last app still allows an owner to erase stored tokens.
	h = handler(nil)
	list = must(t, do(second, "GET", ""), 200)
	rows = list.body["connections"].([]any)
	if len(list.body["available"].([]any)) != 0 || len(rows) != 1 || rows[0].(map[string]any)["status"] != "unavailable" {
		t.Fatal("disabling a provider stranded stored credentials")
	}
	must(t, do(second, "DELETE", "/teams/"+id), 204)
	must(t, do(second, "DELETE", "/teams/"+id), 404)
	if logs.Len() == 0 {
		t.Fatal("request logging was not exercised")
	}
	for _, secret := range append(states, "private-", owner.sess.ID, owner.token, owner.sess.CSRF, "host@example.org") {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("private meeting data reached server logs")
		}
	}
}
