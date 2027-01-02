// Command rolloverload is one person at work on a Hearth, for as long as
// it runs, and a count of every request of theirs that failed: the
// measure of a deploy that must refuse nothing (deploy/rollover.sh).
//
//	HEARTH_PASSWORD=... go run ./scripts/rolloverload https://cloud.example.org alice
//
// Start it, run the deploy (or the rollback), stop it with Ctrl-C. It
// signs in as the person and then, until stopped:
//
//   - reads their top folder and writes a small file, on four lines
//     without a pause;
//   - keeps their event stream open, opening it again at once whenever
//     the server ends it (it does when it stops), as a browser does;
//   - every twenty seconds starts an upload that takes twelve, so that
//     one is in flight whenever a container is told to stop.
//
// Every failure is printed with its time as it happens; at the end the
// counts, and exit 1 if anything failed. What it writes is in the
// person's folder "rollover-load", which it removes at the end: use an
// account made for it.
//
// cmd/hearth's TestRolloverRefusesNoRequest runs the same load in a test;
// this is the one for a real deployment (a rehearsal on a test server,
// or the first live rollover).
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// folder is where everything is written, and removed from at the end.
const folder = "/rollover-load"

// person is one signed-in session.
type person struct {
	base string
	hc   *http.Client
	csrf string
}

// send is one request as the web app sends it.
func (p *person) send(ctx context.Context, method, path string, body io.Reader, ctype string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", p.base)
	if p.csrf != "" {
		req.Header.Set("X-CSRF-Token", p.csrf)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	return p.hc.Do(req)
}

// signIn opens the session.
func signIn(ctx context.Context, base, login, password string) (*person, error) {
	jar, _ := cookiejar.New(nil)
	p := &person{base: strings.TrimRight(base, "/"), hc: &http.Client{Jar: jar}}
	raw, _ := json.Marshal(map[string]string{"login": login, "password": password})
	res, err := p.send(ctx, "POST", "/api/v1/auth/signin", bytes.NewReader(raw), "application/json")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return nil, fmt.Errorf("sign-in: %s %s", res.Status, b)
	}
	var out struct{ CSRF string }
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, err
	}
	p.csrf = out.CSRF
	return p, nil
}

// slow is an upload that takes its time: left bytes in pieces with a
// pause between them.
type slow struct {
	left  int
	pause time.Duration
}

func (b *slow) Read(p []byte) (int, error) {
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

// tally counts what was sent and prints what failed.
type tally struct {
	requests, uploads, streams, failed atomic.Int64
	out                                io.Writer
	mu                                 sync.Mutex
}

func (t *tally) fail(format string, args ...any) {
	t.failed.Add(1)
	t.mu.Lock()
	fmt.Fprintln(t.out, time.Now().Format("15:04:05.000"), "FAILED", fmt.Sprintf(format, args...))
	t.mu.Unlock()
}

// patience is how long an answer may take: a request that hangs has failed
// too, and its line must not stand still unseen.
var patience = time.Minute

// try is one request whose only good end is a 2xx answer read whole. A
// request cut short by the load's own end is not a failure.
func (t *tally) try(ctx context.Context, p *person, method, path string, body io.Reader) {
	ctype := ""
	if body != nil {
		ctype = "application/octet-stream"
	}
	one, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := p.send(one, method, path, body, ctype)
	if err != nil {
		if ctx.Err() == nil {
			t.fail("%s %s: %v", method, path, err)
		}
		return
	}
	_, rerr := io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if (res.StatusCode >= 300 || rerr != nil) && ctx.Err() == nil {
		t.fail("%s %s: %s (%v)", method, path, res.Status, rerr)
	}
}

// run is the load until ctx ends; uploadEvery is the pause between the
// starts of two long uploads.
func run(ctx context.Context, p *person, t *tally, uploadEvery time.Duration) {
	var wg sync.WaitGroup
	file := func(name string) string { return "/api/v1/files/content?path=" + url.QueryEscape(folder+"/"+name) }
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ctx.Err() == nil; n++ {
				t.try(ctx, p, "GET", "/api/v1/files/list?path=/", nil)
				t.try(ctx, p, "PUT", file(fmt.Sprintf("note-%d-%d.txt", i, n%20)), strings.NewReader("a line"))
				t.requests.Add(2)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			res, err := p.send(ctx, "GET", "/api/v1/events", nil, "")
			if err != nil {
				if ctx.Err() == nil {
					t.fail("event stream: %v", err)
					time.Sleep(time.Second)
				}
				continue
			}
			if res.StatusCode != 200 {
				t.fail("event stream: %s", res.Status)
				res.Body.Close()
				time.Sleep(time.Second)
				continue
			}
			t.streams.Add(1)
			sc := bufio.NewScanner(res.Body)
			sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
			for sc.Scan() {
			}
			res.Body.Close()
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for n := 0; ; n++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// Its own time to finish, so the last one is not cut by
				// the load's end and counted as lost.
				whole, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
				defer cancel()
				t.try(whole, p, "PUT", file(fmt.Sprintf("upload-%d.bin", n%4)), &slow{left: 6 << 20, pause: 125 * time.Millisecond})
				t.uploads.Add(1)
			}()
			select {
			case <-ctx.Done():
				return
			case <-time.After(uploadEvery):
			}
		}
	}()
	wg.Wait()
}

func main() {
	if len(os.Args) != 3 || os.Getenv("HEARTH_PASSWORD") == "" {
		fmt.Fprintln(os.Stderr, "usage: HEARTH_PASSWORD=... rolloverload https://hearth.example.org LOGIN")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	p, err := signIn(ctx, os.Args[1], os.Args[2], os.Getenv("HEARTH_PASSWORD"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "rolloverload:", err)
		os.Exit(2)
	}
	t := &tally{out: os.Stdout}
	if res, err := p.send(ctx, "POST", "/api/v1/files/folder", strings.NewReader(`{"path":"`+folder+`"}`), "application/json"); err == nil {
		res.Body.Close() // there already from a run before: fine
	}
	fmt.Println(time.Now().Format("15:04:05.000"), "load started; Ctrl-C ends it")
	started := time.Now()
	run(ctx, p, t, 20*time.Second)
	// The folder goes (to the person's trash), outside ctx, which has
	// ended.
	if res, err := p.send(context.Background(), "DELETE", "/api/v1/files?path="+url.QueryEscape(folder), nil, ""); err == nil {
		res.Body.Close()
	}
	fmt.Printf("%s over %s: %d requests, %d long uploads, %d event streams opened, %d FAILED\n",
		time.Now().Format("15:04:05.000"), time.Since(started).Round(time.Second), t.requests.Load(), t.uploads.Load(), t.streams.Load(), t.failed.Load())
	if t.failed.Load() > 0 {
		os.Exit(1)
	}
}
