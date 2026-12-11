package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/config"
)

// endSigninsStandIn is Hearth Mail's POST /api/hearth/end-sign-ins as
// Hearth calls it: it notes each mailbox named (with the provisioning
// key) and answers 204; anything else is unknown (404).
type endSigninsStandIn struct {
	mu    sync.Mutex
	ended []string
}

func (s *endSigninsStandIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/api/hearth/end-sign-ins" || r.Header.Get("Authorization") != "Bearer provisioning-key" {
		http.NotFound(w, r)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var in struct{ Account string }
	if json.Unmarshal(raw, &in) != nil || in.Account == "" {
		http.Error(w, `{"error":"bad_request"}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.ended = append(s.ended, in.Account)
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// take is what was named since the last take.
func (s *endSigninsStandIn) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.ended
	s.ended = nil
	return out
}

// TestMailSigninsEndAtOnce: whenever a person's app passwords stop
// opening their mailbox (one revoked, the person disabled, an admin's
// password reset, the devices wiped, the account deleted), Hearth tells
// Hearth Mail for each mailbox they own, in the same request, so the mail
// server's five-minute memory of Hearth's yes cannot keep a revoked
// password working (2026-12-10: a deleted person's IMAP password worked
// for 3.5 minutes more). The proof against a real Hearth Mail is
// TestMailAppPasswordEndToEnd; this one covers every event.
func TestMailSigninsEndAtOnce(t *testing.T) {
	standIn := &endSigninsStandIn{}
	server := httptest.NewServer(standIn)
	t.Cleanup(server.Close)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{},
			ProvisionURL: server.URL, ProvisionToken: "provisioning-key"}
	})
	ctx, actor := context.Background(), audit.Actor{Name: "test"}
	const box = "ada@mail.example.org"
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, box)
	bea := e.user("bea", false, "user")
	e.setNative(bea.ID, "bea@mail.example.org")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	want := func(event string) {
		t.Helper()
		if got := standIn.take(); !slices.Equal(got, []string{box}) {
			t.Fatalf("%s: Hearth Mail was told %v, want [%s] (Ada's mailbox only)", event, got, box)
		}
	}

	_, _, id := newAppPassword(t, c, "Phone", "")
	if got := standIn.take(); len(got) != 0 {
		t.Fatalf("making an app password ended sign-ins: %v", got)
	}
	must(t, c.do("DELETE", fmt.Sprintf("/api/v1/me/app-passwords/%d", id), nil), 204)
	want("an app password revoked")

	if _, err := e.app.Auth.WipeDevices(ctx, actor, ada.ID); err != nil {
		t.Fatal(err)
	}
	want("the devices wiped")
	if err := e.app.Users.ResetPassword(ctx, actor, ada.ID, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	want("an admin's password reset")
	if err := e.app.Users.SetDisabled(ctx, actor, ada.ID, true); err != nil {
		t.Fatal(err)
	}
	want("disabled")
	if err := e.app.Users.SetDisabled(ctx, actor, ada.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := standIn.take(); len(got) != 0 {
		t.Fatalf("enabling ended sign-ins: %v", got)
	}
	if err := e.app.Users.DeleteNow(ctx, actor, ada.ID); err != nil {
		t.Fatal(err)
	}
	want("deleted")
}
