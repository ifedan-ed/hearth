package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"hearth/internal/testenv"
)

// nginxImage is the proxy the rollover is proven behind: the release
// line the deployment's own front runs, by digest.
const nginxImage = "nginx:1.30-alpine@sha256:8eb04fe3b385090e9aa02961f77398ad09b6bf33ab07f6669a5bb7acce22c0d3"

// nginxConf is the front as the deployment has it, as far as a rollover
// meets it: one upstream whose address is the switch file's line, kept
// connections, requests and answers passed on as they come (an upload is
// in flight in Hearth, not in the proxy), and a failed connect the only
// thing tried again. It speaks HTTP/2, as the deployment's does with
// browsers and the apps: at a reload the old workers tell each connection
// which requests they did not take (GOAWAY), and the client sends those
// on a new connection. Over HTTP/1.1 a reload can close a kept connection
// just as a request sets out on it, which a browser also sends again but
// a plain client may report (one PUT in 2,500 did, in this test's first
// run); that is Nginx's reload, whoever asks for it, not the rollover's.
const nginxConf = `worker_processes 2;
pid /tmp/nginx.pid;
error_log /dev/stderr warn;
events { worker_connections 1024; }
http {
    access_log off;
    client_max_body_size 0;
    upstream hearth {
        include /switch/hearth.conf;
        keepalive 32;
        keepalive_timeout 4s;
    }
    server {
        listen 127.0.0.1:%s;
        http2 on;
        location / {
            proxy_pass http://hearth;
            proxy_http_version 1.1;
            proxy_set_header Connection "";
            proxy_set_header Host $http_host;
            proxy_buffering off;
            proxy_request_buffering off;
            proxy_connect_timeout 3s;
            proxy_read_timeout 86400s;
            proxy_send_timeout 86400s;
            proxy_next_upstream error;
        }
    }
}
`

// proc is one `hearth serve` the test starts and stops itself.
type proc struct {
	cmd *exec.Cmd
	log *os.File
}

// start runs `hearth serve` as web on addr with extra settings, without
// waiting for it: the rollover waits for /readyz itself.
func (s *split) start(name, addr string, extra ...string) *proc {
	s.t.Helper()
	c := s.command(append([]string{"HEARTH_ROLE=web", "LISTEN=" + addr}, extra...), "serve")
	log, err := os.Create(filepath.Join(s.dir, name+".log"))
	if err != nil {
		s.t.Fatal(err)
	}
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		s.t.Fatal(err)
	}
	p := &proc{cmd: c, log: log}
	s.t.Cleanup(func() {
		p.stop()
		if s.t.Failed() {
			b, _ := os.ReadFile(log.Name())
			s.t.Logf("%s's log:\n%s", name, b)
		}
	})
	return p
}

// stop ends the process as a deploy does (SIGTERM) and waits for its
// whole stop: the drain, the requests in flight, the stop's own steps.
func (p *proc) stop() {
	if p.cmd.ProcessState != nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	_ = p.cmd.Wait()
	p.log.Close()
}

// waitReady waits for addr's /readyz.
func waitReady(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		res, err := http.Get("http://" + addr + "/readyz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not ready in 60 s (%v)", addr, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// slowBody is an upload that takes its time: size bytes in pieces, with a
// pause between them, so the request is in flight for several seconds.
type slowBody struct {
	left  int
	pause time.Duration
}

func (b *slowBody) Read(p []byte) (int, error) {
	if b.left == 0 {
		return 0, io.EOF
	}
	time.Sleep(b.pause)
	n := min(len(p), b.left, 64<<10)
	for i := range p[:n] {
		p[i] = 'u'
	}
	b.left -= n
	return n, nil
}

// rolloverScript is the script TestRolloverRefusesNoRequest proves.
const rolloverScript = "../../deploy/rollover.sh"

// TestRolloverRefusesNoRequest is the proof of deploy/rollover.sh: the
// script itself replaces a running Hearth with another release behind a
// real Nginx while a person's requests, their event stream and two long
// uploads go on, and not one of them fails.
//
// What is real: the script and its order, Nginx with the switch file and
// its reloads, Hearth's processes with their start (migrations checked,
// ready when Postgres and Valkey answer) and their stop on SIGTERM (event
// streams ended, requests in flight finished). What stands in: the
// processes are started and stopped by this test where a server has
// Docker Compose do it.
func TestRolloverRefusesNoRequest(t *testing.T) {
	if testing.Short() {
		t.Skip("starts Nginx and three Hearth processes")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker: the proof needs a real Nginx (it runs on the test machines)")
	}
	// The public build copy (GitHub's runs) leaves the deploy scripts
	// out on purpose (scripts/export/private-paths.txt), and with them
	// the script this proves; the proof runs where the repository is
	// whole (the test machines).
	if _, err := os.Stat(rolloverScript); errors.Is(err, fs.ErrNotExist) {
		t.Skip(rolloverScript + " is not in this checkout (the public build copy leaves deploy/ out): the proof runs on the test machines")
	}
	_, dbURL := testenv.FreshDatabase(t)
	testenv.Valkey(t)
	dir := t.TempDir()
	key := filepath.Join(dir, "master.key")
	_ = os.WriteFile(key, []byte(strings.Repeat("ab", 32)), 0o600)
	_ = os.MkdirAll(filepath.Join(dir, "lineage"), 0o700)
	// Two releases of the web app: their pages differ, so each names
	// another build on its API answers (X-Hearth-Web).
	page := func(name, mark string) string {
		d := filepath.Join(dir, name)
		_ = os.MkdirAll(d, 0o700)
		_ = os.WriteFile(filepath.Join(d, "index.html"), []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head><body>`+mark+`</body></html>`), 0o600)
		return d
	}
	oldWeb, newWeb := page("web-old", "old"), page("web-new", "new")

	primary, bridge, front := freePort(t), freePort(t), freePort(t)
	_, frontPort, _ := net.SplitHostPort(front)
	base := "http://localhost:" + frontPort
	s := &split{t: t, dir: dir, env: []string{
		"DATABASE_URL=" + dbURL, "VALKEY_URL=" + os.Getenv("TEST_VALKEY_URL"), "PUBLIC_URL=" + base,
		"MASTER_KEY_FILE=" + key, "STORAGE=local", "STORAGE_DIR=" + filepath.Join(dir, "files"),
		"SYNC_LINEAGE_DIR=" + filepath.Join(dir, "lineage"), "LOG_LEVEL=warn", "METRICS_LISTEN=", "HEARTH_ROLE=",
		"WEB_DIR=" + oldWeb,
	}}
	s.once("a-long-test-password-1", "user", "create", "--username", "alice")

	// The front: Nginx on the host's network, its upstream the switch
	// file's one line.
	sw := filepath.Join(dir, "switch")
	_ = os.MkdirAll(sw, 0o755)
	switchFile := filepath.Join(sw, "hearth.conf")
	_ = os.WriteFile(switchFile, []byte("server "+primary+" max_fails=0;\n"), 0o644)
	conf := filepath.Join(dir, "nginx.conf")
	_ = os.WriteFile(conf, []byte(fmt.Sprintf(nginxConf, frontPort)), 0o644)
	_ = os.Chmod(dir, 0o755) // the container's root reads the two mounts
	nginx := fmt.Sprintf("hearth-rollover-%d", os.Getpid())
	if out, err := exec.Command("docker", "run", "-d", "--rm", "--name", nginx, "--network", "host",
		"-v", conf+":/etc/nginx/nginx.conf:ro", "-v", sw+":/switch:ro", nginxImage).CombinedOutput(); err != nil {
		t.Fatalf("nginx: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", "logs", "--tail", "40", nginx).CombinedOutput()
			t.Logf("nginx's log:\n%s", out)
		}
		_ = exec.Command("docker", "rm", "-f", nginx).Run()
	})

	// The release that is running.
	running := s.start("primary-old", primary)
	waitReady(t, primary)
	waitReady(t, front)
	al := signIn(t, base, "alice", "a-long-test-password-1")
	// From here on over HTTP/2 without TLS (the front's listener takes
	// both), as a browser's connection to the deployment is.
	h2 := new(http.Protocols)
	h2.SetUnencryptedHTTP2(true)
	al.hc.Transport = &http.Transport{Protocols: h2}
	build := func() string {
		res := al.do("GET", "/api/v1/files/list?path=/", "", nil)
		res.Body.Close()
		return res.Header.Get("X-Hearth-Web")
	}
	oldBuild := build()
	if oldBuild == "" {
		t.Fatal("the API names no web build")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	var failures []string
	var mu sync.Mutex
	fail := func(format string, args ...any) {
		mu.Lock()
		failures = append(failures, time.Now().Format("15:04:05.000 ")+fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	// try is one request through the front: anything but its expected
	// answer is a failure, as it would be for the person.
	try := func(method, path string, body io.Reader) {
		req, _ := http.NewRequest(method, base+path, body)
		req.Header.Set("Origin", base)
		req.Header.Set("X-CSRF-Token", al.csrf)
		if body != nil {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		res, err := al.hc.Do(req)
		if err != nil {
			fail("%s %s: %v", method, path, err)
			return
		}
		_, rerr := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode >= 300 || rerr != nil {
			fail("%s %s: %s (%v)", method, path, res.Status, rerr)
		}
	}

	// 1. A person at work: four lines of requests without a pause, each a
	// read, then a write that must not happen twice or not at all.
	var requests atomic.Int64
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ctx.Err() == nil; n++ {
				try("GET", "/api/v1/files/list?path=/", nil)
				try("PUT", "/api/v1/files/content?path="+url.QueryEscape(fmt.Sprintf("/note-%d-%d.txt", i, n%20)), strings.NewReader("a line"))
				requests.Add(2)
			}
		}()
	}

	// 2. Their event stream: when the server ends it (it does, when it
	// stops) the next one opens at once, as a browser's does, and must
	// be answered.
	var streams atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/v1/events", nil)
			req.Header.Set("Origin", base)
			res, err := al.hc.Do(req)
			if err != nil {
				if ctx.Err() == nil {
					fail("event stream: %v", err)
				}
				return
			}
			if res.StatusCode != 200 {
				fail("event stream: %s", res.Status)
				res.Body.Close()
				return
			}
			streams.Add(1)
			sc := bufio.NewScanner(res.Body)
			sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
			for sc.Scan() {
			}
			res.Body.Close()
		}
	}()

	// 3. Two uploads of twelve seconds each: one in flight in the old
	// release when it is told to stop, one in the bridge when it is.
	upload := func(name string) {
		defer wg.Done()
		try("PUT", "/api/v1/files/content?path="+url.QueryEscape(name), &slowBody{left: 6 << 20, pause: 125 * time.Millisecond})
	}

	// The deployment's commands, which this test carries out itself: the
	// script calls them through a door of its own.
	var bridgeProc *proc
	door := http.NewServeMux()
	door.HandleFunc("/bridge-up", func(http.ResponseWriter, *http.Request) {
		wg.Add(1)
		go upload("/in-the-old-release.bin")
		time.Sleep(time.Second) // the upload has reached the old release
		bridgeProc = s.start("bridge", bridge, "WEB_DIR="+newWeb)
	})
	door.HandleFunc("/primary-up", func(http.ResponseWriter, *http.Request) {
		wg.Add(1)
		go upload("/in-the-bridge.bin")
		time.Sleep(time.Second)
		running.stop()
		running = s.start("primary-new", primary, "WEB_DIR="+newWeb)
	})
	door.HandleFunc("/bridge-down", func(http.ResponseWriter, *http.Request) {
		bridgeProc.stop()
	})
	ctl := httptest.NewServer(door)
	defer ctl.Close()

	time.Sleep(2 * time.Second) // the load is under way before anything changes
	before := requests.Load()
	script := exec.Command("bash", rolloverScript)
	script.Env = append(os.Environ(),
		"ROLLOVER_BRIDGE_UP=curl -fsS --max-time 300 "+ctl.URL+"/bridge-up",
		"ROLLOVER_PRIMARY_UP=curl -fsS --max-time 300 "+ctl.URL+"/primary-up",
		"ROLLOVER_BRIDGE_DOWN=curl -fsS --max-time 300 "+ctl.URL+"/bridge-down",
		"ROLLOVER_RELOAD=docker exec "+nginx+" nginx -s reload",
		"ROLLOVER_SWITCH_FILE="+switchFile,
		"ROLLOVER_PRIMARY="+primary, "ROLLOVER_BRIDGE="+bridge, "ROLLOVER_READY_SECONDS=90",
	)
	var out bytes.Buffer
	script.Stdout, script.Stderr = &out, &out
	if err := script.Run(); err != nil {
		t.Fatalf("rollover.sh: %v\n%s", err, out.String())
	}
	t.Logf("rollover.sh:\n%s", out.String())
	during := requests.Load() - before

	time.Sleep(2 * time.Second) // and a while after
	newBuild := build()
	cancel()
	wg.Wait()

	if len(failures) > 0 {
		t.Errorf("%d of the person's requests failed across the rollover (of %d):\n%s", len(failures), requests.Load(), strings.Join(failures, "\n"))
	}
	if during < 100 {
		t.Errorf("only %d requests ran during the rollover: not a load that proves anything", during)
	}
	// The stream ended and was opened again at least twice: when the old
	// release stopped and when the bridge did.
	if n := streams.Load(); n < 3 {
		t.Errorf("the event stream was opened %d times; want 3 or more (the old release and the bridge each end it)", n)
	}
	if newBuild == oldBuild || newBuild == "" {
		t.Errorf("after the rollover the API names build %q, the old one's %q", newBuild, oldBuild)
	}
	if b, _ := os.ReadFile(switchFile); string(b) != "server "+primary+" max_fails=0;\n" {
		t.Errorf("the switch file ends as %q, not the first container's address", b)
	}
	// Both uploads arrived whole.
	for _, name := range []string{"/in-the-old-release.bin", "/in-the-bridge.bin"} {
		res := al.do("GET", "/api/v1/files/content?path="+url.QueryEscape(name), "", nil)
		n, _ := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if n != 6<<20 {
			t.Errorf("%s: %d bytes arrived of %d", name, n, 6<<20)
		}
	}
	t.Logf("%d requests in all, %d during the rollover, %d event streams, no failure; build %s -> %s", requests.Load(), during, streams.Load(), oldBuild, newBuild)
}
