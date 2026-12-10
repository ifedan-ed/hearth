package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"hearth/internal/fault"
	"hearth/internal/jmap"
)

// busyServer answers the session with 429 (Retry-After: after) the first
// refusals times, then with a session.
func busyServer(t *testing.T, refusals int32, after string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var asked atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) <= refusals {
			w.Header().Set("Retry-After", after)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"capabilities":    map[string]any{jmap.CapCore: map[string]any{}, jmap.CapMail: map[string]any{}},
			"accounts":        map[string]any{"A1": map[string]any{"name": "ann@example.org", "isPersonal": true}},
			"primaryAccounts": map[string]string{jmap.CapMail: "A1"},
			"apiUrl":          srv.URL + "/api", "state": "s1", "username": "ann@example.org",
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &asked
}

func busyConn(srv *httptest.Server) *jmap.HTTPConn {
	return jmap.NewHTTPConn(srv.URL+"/.well-known/jmap", func(context.Context, bool) (string, error) { return "Bearer x", nil }, http.DefaultTransport)
}

// A mailbox being added waits out a short limit once; a server still busy
// is a 503 "mail_busy" the person can act on (try again), not a 502 that
// quotes "HTTP 429"; a long wait is not held in the request.
func TestFirstSessionBusy(t *testing.T) {
	ctx := context.Background()

	srv, asked := busyServer(t, 1, "1")
	sess, err := firstSession(ctx, busyConn(srv))
	if err != nil || sess.Username != "ann@example.org" || asked.Load() != 2 {
		t.Fatalf("short limit: %v %v, asked %d", sess, err, asked.Load())
	}

	srv, asked = busyServer(t, 2, "0")
	_, err = firstSession(ctx, busyConn(srv))
	var f *fault.Error
	if !errors.As(busyFault(err), &f) || f.Status != 503 || f.Code != "mail_busy" || asked.Load() != 2 {
		t.Fatalf("still busy: %v, asked %d", err, asked.Load())
	}

	srv, asked = busyServer(t, 1, "60")
	_, err = firstSession(ctx, busyConn(srv))
	if busyFault(err) == nil || asked.Load() != 1 {
		t.Fatalf("long wait: %v, asked %d", err, asked.Load())
	}

	if busyFault(errors.New("other")) != nil || busyFault(nil) != nil {
		t.Fatal("only a busy server is mail_busy")
	}
}
