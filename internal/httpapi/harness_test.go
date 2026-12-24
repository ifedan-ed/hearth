package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// env is a whole Hearth on throwaway Postgres and Valkey, served by
// httptest: the same wiring the binary runs (internal/app).
type env struct {
	t   *testing.T
	app *app.App
	srv *httptest.Server
	// base is the public address requests go to.
	base string
	// cfg is what the app was opened with (a second instance on the same
	// database: a restart).
	cfg *config.Config
	// accountCache turns the accounts cache off and on (newEnv).
	accountCache func(on bool)
}

var page = fstest.MapFS{"index.html": {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head><body><div id="root"></div></body></html>`)}}

func newEnv(t *testing.T, tweak ...func(*config.Config)) *env {
	t.Helper()
	testenv.Postgres(t) // empties the database
	testenv.Valkey(t)   // empties Valkey
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	srv := httptest.NewUnstartedServer(nil)
	// localhost, not 127.0.0.1: passkeys need a domain name.
	_, port, _ := strings.Cut(srv.Listener.Addr().String(), ":")
	u, _ := url.Parse("http://localhost:" + port)
	cfg := &config.Config{
		PublicURL: u, DatabaseURL: os.Getenv("TEST_DATABASE_URL"), DatabaseMaxConns: 10,
		ValkeyURL: os.Getenv("TEST_VALKEY_URL"), MasterKey: key, LogLevel: "error",
		Storage:  config.Storage{Kind: "local", Dir: t.TempDir()},
		Files:    config.Files{SyncGoneDays: 90, SyncHashRate: 16 << 20, SyncIdleDays: 180, SyncRestoreGuard: config.RestoreGuardFolder, SyncLineageDir: t.TempDir()},
		Sessions: config.Sessions{Idle: time.Hour, Max: 24 * time.Hour, Confirm: 30 * time.Minute, AppIdle: 180 * 24 * time.Hour},
		Signin:   config.Signin{PerNetwork: 30, Window: 15 * time.Minute, HashesAtOnce: 4},
	}
	// The picture engine, when built (scripts/build-image-engine.sh), as
	// a deployed Hearth has it: thumbnails of pictures come from it.
	if p := os.Getenv("TEST_IMAGE_ENGINE"); p != "" {
		cfg.Images = config.Images{Engine: p, Limiter: jailtest.Program(t), Workers: 4, Threads: 2, Timeout: time.Minute, MemoryMB: 2048, MaxMegapixels: 100, MaxInputMB: 256}
	}
	for _, f := range tweak {
		f(cfg)
	}
	channel := withMailChannel(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	a, err := app.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.Handler(page)
	if err != nil {
		t.Fatal(err)
	}
	if channel {
		answerChannel(t, a.MailChannelHandler())
	}
	go a.Hub.Run(ctx)
	// As serve: the accounts kept in memory, every test with it on.
	cacheCtx, cacheStop := context.WithCancel(ctx)
	go a.Users.RunCache(cacheCtx)
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		cancel()
		a.Close()
	})
	// The event stream's subscription must be in place before tests rely
	// on it.
	for n, _ := a.Hub.Subscribers(ctx); n == 0; n, _ = a.Hub.Subscribers(ctx) {
		time.Sleep(10 * time.Millisecond)
	}
	for !a.Users.Listening() {
		time.Sleep(10 * time.Millisecond)
	}
	e := &env{t: t, app: a, srv: srv, base: u.String(), cfg: cfg}
	// accountCache turns the instance's accounts cache off (every
	// request reads its account) and on again (the load test compares).
	e.accountCache = func(on bool) {
		if !on {
			cacheStop()
			for a.Users.Listening() {
				time.Sleep(10 * time.Millisecond)
			}
			return
		}
		cacheCtx, cacheStop = context.WithCancel(ctx)
		go a.Users.RunCache(cacheCtx)
		for !a.Users.Listening() {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return e
}

// runJobs runs the background jobs until the test ends, and then waits,
// as serve does, for the ones still running. Only stopping them is not
// enough: a job started before the end (a photo's large preview, which no
// test waits for) went on writing into the storage folder while the test
// removed it, and used a pool that was closed.
func (e *env) runJobs() {
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = e.app.Jobs.Run(ctx) }()
	e.t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

// TestRunJobsWaitsForRunningJobs: a job still running as its test ends
// finishes before the test's storage folder is removed. The job writes
// there until the last moment, as a photo's preview does.
func TestRunJobsWaitsForRunningJobs(t *testing.T) {
	var finished atomic.Bool
	t.Run("ends while its job runs", func(t *testing.T) {
		e := newEnv(t)
		started := make(chan struct{})
		e.app.Jobs.Register(jobs.Kind{Name: "test.slow", Handler: func(context.Context, json.RawMessage) error {
			close(started)
			time.Sleep(300 * time.Millisecond)
			err := os.WriteFile(filepath.Join(e.cfg.Storage.Dir, "late"), []byte("late"), 0o600)
			finished.Store(err == nil)
			return err
		}})
		e.runJobs()
		if _, err := e.app.Jobs.Enqueue(context.Background(), "test.slow", "", struct{}{}, time.Now()); err != nil {
			t.Fatal(err)
		}
		<-started
	})
	if !finished.Load() {
		t.Fatal("the test ended, and its folder went, with its job still running")
	}
}

const pw = "correct horse battery"

// user makes an account directly.
func (e *env) user(name string, admin bool, kind string) users.User {
	e.t.Helper()
	u, err := e.app.Users.Create(context.Background(), audit.Actor{Name: "test"}, users.NewUser{Username: name, Password: pw, IsAdmin: admin, Kind: kind})
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

// setProfile gives an account its display name and address on trust, as
// an admin's tools and the directory do (users.UpdateProfile). A person's
// own request cannot: a new address of theirs waits for its mailed code
// (TestOwnAddressNeedsItsCode).
func (e *env) setProfile(username, displayName, email string) users.User {
	e.t.Helper()
	ctx := context.Background()
	u, err := e.app.Users.ByUsername(ctx, username)
	if err == nil {
		u, err = e.app.Users.UpdateProfile(ctx, u.ID, displayName, email)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

// client is one browser: its own cookies and CSRF token.
type client struct {
	e      *env
	hc     *http.Client
	csrf   string
	origin string
	basic  []string
	// app: the phone app, which says so (X-Hearth-Client), keeps no
	// cookies, sends no Origin or CSRF token, and carries its session as
	// a Bearer token (taken from each sign-in answer).
	app    bool
	bearer string
	// known is the app's known-device token (Boot.known), sent back in
	// X-Hearth-Known as the app does.
	known string
	// extra are headers sent with the next request only (a Negotiate
	// token: kerberos_test.go's negotiate).
	extra http.Header
}

// appClient is the phone app.
func (e *env) appClient() *client {
	return &client{e: e, hc: &http.Client{}, app: true}
}

func (e *env) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{e: e, hc: &http.Client{Jar: jar}, origin: e.base}
}

// resp is an answer: status, headers and the JSON body.
type resp struct {
	status int
	header http.Header
	body   map[string]any
	raw    []byte
}

func (r resp) code() string { s, _ := r.body["code"].(string); return s }

func (c *client) do(method, path string, body any) resp {
	c.e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, c.e.base+path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.app {
		req.Header.Set("X-Hearth-Client", "app")
		if c.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+c.bearer)
		}
		if c.known != "" {
			req.Header.Set("X-Hearth-Known", c.known)
		}
	} else {
		if method != http.MethodGet && c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.csrf != "" {
			req.Header.Set("X-CSRF-Token", c.csrf)
		}
	}
	if c.basic != nil {
		req.SetBasicAuth(c.basic[0], c.basic[1])
	}
	for k, v := range c.extra {
		req.Header[k] = v
	}
	c.extra = nil
	res, err := c.hc.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	_ = json.Unmarshal(raw, &out.body)
	// Every sign-in step hands back the CSRF token of the session it made.
	if tok, ok := out.body["csrf"].(string); ok && tok != "" {
		c.csrf = tok
	}
	if tok, ok := out.body["token"].(string); ok && tok != "" {
		c.bearer = tok
	}
	if tok, ok := out.body["known"].(string); ok && tok != "" {
		c.known = tok
	}
	return out
}

func (c *client) signin(login, password string) resp {
	return c.do("POST", "/api/v1/auth/signin", map[string]string{"login": login, "password": password})
}

// must fails the test unless the answer has the status.
func must(t *testing.T, r resp, status int) resp {
	t.Helper()
	if r.status != status {
		t.Fatalf("status %d, want %d: %s", r.status, status, r.raw)
	}
	return r
}

// shareTo shares as c with the person in body's withId and settles the
// share's place in that person's files (Add to My files answers where a
// share placed at once already is).
func shareTo(t *testing.T, c *client, body map[string]any) resp {
	t.Helper()
	r := must(t, c.do("POST", "/api/v1/shares", body), 201)
	var uid int64
	switch v := body["withId"].(type) {
	case int64:
		uid = v
	case int:
		uid = int64(v)
	default:
		t.Fatalf("shareTo: withId %T", v)
	}
	if _, err := c.e.app.Files.PlaceShare(context.Background(), files.User{ID: uid}, int64(r.body["id"].(float64))); err != nil {
		t.Fatalf("placing share for %d: %v", uid, err)
	}
	return r
}
