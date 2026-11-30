package httpapi_test

import (
	"net/http"
	"testing"
	"time"
)

// TestDrain is a graceful stop: once Drain is called (SIGTERM), /readyz
// says 503 so the load balancer stops sending traffic, open event streams
// end so browsers reconnect elsewhere, new streams end at once, and
// ordinary requests are still answered until the server shuts down.
func TestDrain(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	if r, _ := http.Get(e.base + "/readyz"); r == nil || r.StatusCode != 200 {
		t.Fatalf("not ready before draining")
	}
	lines, stop := openStream(t, c)
	defer stop()
	waitFor(t, lines, "event: hello")

	e.app.Drain()

	r, err := http.Get(e.base + "/readyz")
	if err != nil || r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz while draining: %v %v", r, err)
	}
	deadline := time.After(5 * time.Second)
	for open := true; open; {
		select {
		case _, ok := <-lines:
			open = ok
		case <-deadline:
			t.Fatal("open stream did not end on drain")
		}
	}
	// A new stream ends straight away (the browser retries elsewhere).
	lines2, stop2 := openStream(t, c)
	defer stop2()
	deadline = time.After(5 * time.Second)
	for open := true; open; {
		select {
		case _, ok := <-lines2:
			open = ok
		case <-deadline:
			t.Fatal("new stream stayed open while draining")
		}
	}
	// Requests in flight, and new ones, still work until Shutdown.
	must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
}
