package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"hearth/internal/llm/llmtest"
	"hearth/internal/testenv"
)

// childArgs, when set, makes this test binary a hearth process: the
// command and its arguments, separated by \x1f. The two-process test
// starts itself so, as web and as jobs: two real processes, each with its
// own package state, which is what HEARTH_ROLE splits.
const childArgs = "HEARTH_TEST_CHILD"

func TestMain(m *testing.M) {
	if args := os.Getenv(childArgs); args != "" {
		parts := strings.Split(args, "\x1f")
		if err := run(parts[0], parts[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "hearth:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// split is one Hearth as two processes on the test services.
type split struct {
	t   *testing.T
	env []string
	dir string
}

// freePort is an address the kernel has just said is free.
func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// command is this binary as `hearth <args>` with the split's settings.
func (s *split) command(extra []string, args ...string) *exec.Cmd {
	c := exec.Command(os.Args[0], "-test.run=^$")
	c.Env = append(append(append(os.Environ(), s.env...), extra...), childArgs+"="+strings.Join(args, "\x1f"))
	return c
}

// once runs a command to its end.
func (s *split) once(stdin string, args ...string) {
	s.t.Helper()
	c := s.command(nil, args...)
	c.Stdin = strings.NewReader(stdin)
	if out, err := c.CombinedOutput(); err != nil {
		s.t.Fatalf("hearth %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// serve starts `hearth serve` in a role on addr and waits for its
// /readyz; the process is stopped (SIGTERM) at the test's end.
func (s *split) serve(role, addr string) *exec.Cmd {
	s.t.Helper()
	c := s.command([]string{"HEARTH_ROLE=" + role, "LISTEN=" + addr}, "serve")
	log, err := os.Create(filepath.Join(s.dir, role+".log"))
	if err != nil {
		s.t.Fatal(err)
	}
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		_ = c.Process.Signal(syscall.SIGTERM)
		_ = c.Wait()
		log.Close()
		if s.t.Failed() {
			b, _ := os.ReadFile(log.Name())
			s.t.Logf("%s's log:\n%s", role, b)
		}
	})
	deadline := time.Now().Add(60 * time.Second)
	for {
		res, err := http.Get("http://" + addr + "/readyz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				return c
			}
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("%s not ready in 60 s (%v)", role, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// browser is one signed-in person on web.
type browser struct {
	t    *testing.T
	base string
	hc   *http.Client
	csrf string
}

func (b *browser) do(method, path, ctype string, body io.Reader) *http.Response {
	b.t.Helper()
	req, _ := http.NewRequest(method, b.base+path, body)
	req.Header.Set("Origin", b.base)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if b.csrf != "" {
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	res, err := b.hc.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	if res.StatusCode >= 300 {
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		b.t.Fatalf("%s %s: %s %s", method, path, res.Status, raw)
	}
	return res
}

func signIn(t *testing.T, base, login, password string) *browser {
	jar, _ := cookiejar.New(nil)
	b := &browser{t: t, base: base, hc: &http.Client{Jar: jar}}
	raw, _ := json.Marshal(map[string]string{"login": login, "password": password})
	res := b.do("POST", "/api/v1/auth/signin", "application/json", bytes.NewReader(raw))
	defer res.Body.Close()
	var out struct{ CSRF string }
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	b.csrf = out.CSRF
	return b
}

// presentationEvent is the part of a copilot_presentation event read here.
type presentationEvent struct {
	Key    string `json:"key"`
	Status string `json:"status"`
}

// events reads the person's live event stream from web into a channel,
// keeping only the presentation's events.
func (b *browser) events(ctx context.Context) <-chan presentationEvent {
	req, _ := http.NewRequestWithContext(ctx, "GET", b.base+"/api/v1/events", nil)
	req.Header.Set("Origin", b.base)
	res, err := b.hc.Do(req)
	if err != nil || res.StatusCode != 200 {
		b.t.Fatalf("event stream: %v %v", err, res)
	}
	out := make(chan presentationEvent, 256)
	go func() {
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
		typ := ""
		for sc.Scan() {
			line := sc.Text()
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				typ = v
			} else if v, ok := strings.CutPrefix(line, "data: "); ok && typ == "copilot_presentation" {
				var ev presentationEvent
				if json.Unmarshal([]byte(v), &ev) == nil {
					out <- ev
				}
			}
		}
	}()
	return out
}

// Web and jobs apart (HEARTH_ROLE, docs/decisions.md "Web and jobs
// apart"): two processes on the same Postgres, Valkey and file store. A
// presentation asked of the Copilot on web waits while only web runs (web
// runs no job), is made by the jobs process once it starts, and its every
// step reaches the person's tab on web through Valkey. The jobs process
// answers only its health checks, and stops cleanly.
func TestWebAndJobsApart(t *testing.T) {
	pool, dbURL := testenv.FreshDatabase(t)
	testenv.Valkey(t) // emptied
	stand := httptest.NewServer(llmtest.New())
	t.Cleanup(stand.Close)
	dir := t.TempDir()
	key := filepath.Join(dir, "master.key")
	llmKey := filepath.Join(dir, "llm.key")
	_ = os.WriteFile(key, []byte(strings.Repeat("ab", 32)), 0o600)
	_ = os.WriteFile(llmKey, []byte(llmtest.Key), 0o600)
	webAddr, jobsAddr := freePort(t), freePort(t)
	_, port, _ := net.SplitHostPort(webAddr)
	base := "http://localhost:" + port
	s := &split{t: t, dir: dir, env: []string{
		"DATABASE_URL=" + dbURL, "VALKEY_URL=" + os.Getenv("TEST_VALKEY_URL"), "PUBLIC_URL=" + base,
		"MASTER_KEY_FILE=" + key, "STORAGE=local", "STORAGE_DIR=" + filepath.Join(dir, "files"),
		"SYNC_LINEAGE_DIR=" + filepath.Join(dir, "lineage"), "LITELLM_URL=" + stand.URL, "LITELLM_KEY_FILE=" + llmKey,
		"LOG_LEVEL=warn", "METRICS_LISTEN=", "HEARTH_ROLE=",
	}}
	_ = os.MkdirAll(filepath.Join(dir, "lineage"), 0o700)
	// The web app's stand-in page (as internal/httpapi's tests serve): the
	// API is what is tested, and a test binary has no web app built in.
	page := filepath.Join(dir, "web")
	_ = os.MkdirAll(page, 0o700)
	_ = os.WriteFile(filepath.Join(page, "index.html"), []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head><body></body></html>`), 0o600)
	s.env = append(s.env, "WEB_DIR="+page)
	s.once("a-long-test-password-1", "user", "create", "--username", "alice")
	s.once("", "copilot", "set", "--model", "standin")

	s.serve("web", webAddr)
	al := signIn(t, base, "alice", "a-long-test-password-1")
	al.do("PUT", "/api/v1/files/content?path="+url.QueryEscape("/leaves.txt"), "text/plain",
		strings.NewReader("Leaves make sugar from light, water and carbon dioxide.")).Body.Close()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	evs := al.events(ctx)

	raw, _ := json.Marshal(map[string]any{"chat": 0, "text": "Make a presentation 'photosynthesis' from /leaves.txt"})
	res := al.do("POST", "/api/v1/copilot/send", "application/json", bytes.NewReader(raw))
	_, _ = io.Copy(io.Discard, res.Body) // the turn ends at once; the slides are a job
	res.Body.Close()

	// Web alone: the job waits.
	time.Sleep(2 * time.Second)
	var state string
	if err := pool.QueryRow(ctx, "SELECT state FROM jobs WHERE kind = 'copilot.presentation'").Scan(&state); err != nil || state != "pending" {
		t.Fatalf("with web alone the presentation's job is %q (%v), not pending", state, err)
	}

	s.serve("jobs", jobsAddr)
	steps, key0 := 0, ""
	timeout := time.After(60 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-evs:
			steps++
			key0 = ev.Key
			done = ev.Status != "building"
			if done && ev.Status != "done" {
				t.Fatalf("the presentation ended %q", ev.Status)
			}
		case <-timeout:
			t.Fatalf("the presentation was not made in 60 s (%d events)", steps)
		}
	}
	if steps < 8 || key0 == "" {
		t.Errorf("%d presentation events on web's stream, key %q", steps, key0)
	}

	// The jobs process serves its health checks and nothing else.
	for path, want := range map[string]int{"/healthz": 200, "/readyz": 200, "/api/v1/files/list?path=%2F": 404, "/": 404} {
		res, err := http.Get("http://" + jobsAddr + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("jobs %s: %d, want %d", path, res.StatusCode, want)
		}
	}
}
