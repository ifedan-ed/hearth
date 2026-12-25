package mailprov_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"hearth/internal/mailprov"
)

// renamingServer is a stand-in management API whose admin capability can
// be renamed while a client runs: as the mail server's own rename did
// (urn:inbuxa:jmap to urn:hearth-mail:jmap, 2026-12-07). A request that
// names a capability the server no longer offers is refused as the server
// refuses it (HTTP 400, unknownCapability); its own methods answer only
// under the current name.
type renamingServer struct {
	mu       sync.Mutex
	cap      string
	sessions int
	methods  []string
}

func (s *renamingServer) rename(to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cap = to
}

func (s *renamingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/jmap/session":
		s.sessions++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"capabilities": map[string]any{
				"urn:ietf:params:jmap:core": map[string]any{"maxObjectsInGet": 500, "maxObjectsInSet": 500},
				s.cap:                       map[string]any{},
			},
			"primaryAccounts": map[string]string{s.cap: "b"},
		})
	case "/jmap/":
		var req struct {
			Using       []string            `json:"using"`
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, u := range req.Using {
			if u != "urn:ietf:params:jmap:core" && u != s.cap {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"type": "urn:ietf:params:jmap:error:unknownCapability", "status": 400,
					"detail": "Unknown capability " + u,
				})
				return
			}
		}
		own := strings.TrimSuffix(strings.TrimPrefix(s.cap, "urn:"), ":jmap") + ":"
		var out [][]any
		for _, m := range req.MethodCalls {
			var name, id string
			_ = json.Unmarshal(m[0], &name)
			_ = json.Unmarshal(m[2], &id)
			s.methods = append(s.methods, name)
			switch {
			case name == "x:Domain/query":
				out = append(out, []any{name, map[string]any{"ids": []string{"d1"}}, id})
			case name == own+"LegalHold/set":
				out = append(out, []any{name, map[string]any{"created": map[string]any{"h": map[string]string{"id": "h1"}}}, id})
			default:
				out = append(out, []any{"error", map[string]any{"type": "unknownMethod"}, id})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": out})
	default:
		http.NotFound(w, r)
	}
}

// TestCapabilityRenamedUnderARunningClient: the server's admin capability
// is renamed while the client keeps its first reading. The next calls (a
// registry call, and one of the server's own methods) are answered after
// one fresh look at the session, under the new name, with no restart.
func TestCapabilityRenamedUnderARunningClient(t *testing.T) {
	srv := &renamingServer{cap: "urn:inbuxa:jmap"}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	c := mailprov.NewClient(ts.URL, "key", ts.Client())
	ctx := context.Background()

	if err := c.Call(ctx, "x:Domain/query", map[string]any{}, nil); err != nil {
		t.Fatalf("before the rename: %v", err)
	}
	if h, err := c.Hold(ctx, []string{"acc1"}, "Hold", "ref", "why"); err != nil || h != "h1" {
		t.Fatalf("own method before the rename: %q %v", h, err)
	}

	srv.rename("urn:hearth-mail:jmap")

	if err := c.Call(ctx, "x:Domain/query", map[string]any{}, nil); err != nil {
		t.Fatalf("after the rename: %v", err)
	}
	if h, err := c.Hold(ctx, []string{"acc1"}, "Hold", "ref", "why"); err != nil || h != "h1" {
		t.Fatalf("own method after the rename: %q %v", h, err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.sessions != 2 {
		t.Fatalf("the session was read %d times, want once at start and once after the rename", srv.sessions)
	}
	want := []string{"x:Domain/query", "inbuxa:LegalHold/set", "x:Domain/query", "hearth-mail:LegalHold/set"}
	if strings.Join(srv.methods, " ") != strings.Join(want, " ") {
		t.Fatalf("methods answered: %v, want %v", srv.methods, want)
	}
}

// TestCapabilityRefusedButStillOffered: a server that refuses the very
// name its session offers is an error, not a loop.
func TestCapabilityRefusedButStillOffered(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/jmap/session" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"capabilities": map[string]any{
					"urn:ietf:params:jmap:core": map[string]any{"maxObjectsInGet": 500, "maxObjectsInSet": 500},
					"urn:hearth-mail:jmap":      map[string]any{},
				},
			})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"urn:ietf:params:jmap:error:unknownCapability","status":400}`))
	}))
	defer ts.Close()
	c := mailprov.NewClient(ts.URL, "key", ts.Client())
	err := c.Call(context.Background(), "x:Domain/query", map[string]any{}, nil)
	if err == nil || !strings.Contains(err.Error(), "still offers") {
		t.Fatalf("got %v", err)
	}
}
