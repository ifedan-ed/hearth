package mailprov

import (
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// accessServer is a mail server as far as SetSignIn needs one: each
// account's permissions, and which app passwords were revoked.
type accessServer struct {
	mu          sync.Mutex
	permissions map[string]map[string]any
	// fails is how a change to an account goes: "down" or "refused".
	fails    map[string]string
	revoked  []string
	released int
	changes  int
}

func (a *accessServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.URL.Path == "/jmap/session" {
		_, _ = io.WriteString(w, `{"capabilities":{"urn:ietf:params:jmap:core":{"maxObjectsInGet":500,"maxObjectsInSet":500},"urn:hearth-mail:jmap":{}},"primaryAccounts":{"urn:hearth-mail:jmap":"admin"}}`)
		return
	}
	var in struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.MethodCalls) != 1 {
		http.Error(w, "not one call", http.StatusBadRequest)
		return
	}
	var method string
	var args struct {
		IDs     []string
		Update  map[string]map[string]map[string]any
		Destroy []string
	}
	_ = json.Unmarshal(in.MethodCalls[0][0], &method)
	_ = json.Unmarshal(in.MethodCalls[0][1], &args)
	var out any = map[string]any{}
	switch {
	case method == "x:Account/get":
		list := []any{}
		for _, id := range args.IDs {
			if p, ok := a.permissions[id]; ok {
				list = append(list, map[string]any{"id": id, "permissions": p})
			}
		}
		out = map[string]any{"list": list}
	case method == "x:Account/set":
		for id, c := range args.Update {
			switch a.fails[id] {
			case "down":
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			case "refused":
				out = map[string]any{"notUpdated": map[string]any{id: map[string]any{"type": "forbidden"}}}
			default:
				a.permissions[id] = c["permissions"]
				a.changes++
			}
		}
	case method == "x:AppPassword/set":
		a.revoked = append(a.revoked, args.Destroy...)
		out = map[string]any{"destroyed": args.Destroy}
	case strings.HasSuffix(method, "LegalHold/set"):
		a.released++
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": []any{[]any{method, out, "0"}}})
}

func newAccessServer(t *testing.T) (*accessServer, *Client) {
	t.Helper()
	a := &accessServer{permissions: map[string]map[string]any{}, fails: map[string]string{}}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	return a, NewClient(srv.URL, "fixture", nil)
}

// Shutting and opening an account changes its sign-in alone: what an
// administrator gave or took on the mail server stays as it is.
func TestSetSignIn(t *testing.T) {
	a, c := newAccessServer(t)
	set := func(id string, allowed bool) string {
		t.Helper()
		if err := c.SetSignIn(t.Context(), id, allowed); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(a.permissions[id])
		return string(raw)
	}
	a.permissions["plain"] = map[string]any{"@type": "Inherit"}
	if got := set("plain", false); got != `{"@type":"Merge","disabledPermissions":{"authenticate":true},"enabledPermissions":{}}` {
		t.Errorf("shut: %s", got)
	}
	n := a.changes
	if set("plain", false); a.changes != n {
		t.Error("an account shut already was changed")
	}
	if got := set("plain", true); got != `{"@type":"Inherit"}` {
		t.Errorf("opened: %s", got)
	}
	n = a.changes
	if set("plain", true); a.changes != n {
		t.Error("an open account was changed")
	}
	for _, own := range []map[string]any{
		{"@type": "Merge", "enabledPermissions": map[string]any{"imapAppend": true}, "disabledPermissions": map[string]any{"emailSend": true}},
		{"@type": "Replace", "enabledPermissions": map[string]any{"authenticate": true}, "disabledPermissions": map[string]any{}},
	} {
		a.permissions["own"] = own
		before, _ := json.Marshal(own)
		if got := set("own", false); !strings.Contains(got, `"authenticate":true`) || got == string(before) {
			t.Errorf("%s was not shut: %s", before, got)
		}
		if got := set("own", true); got != string(before) {
			t.Errorf("%s came back as %s", before, got)
		}
	}
	if err := c.SetSignIn(t.Context(), "gone", false); err != nil {
		t.Errorf("an account that is gone: %v", err)
	}
}

// person makes an account with a mailbox and a phone profile that signs in
// to it, each named by who.
func makePerson(t *testing.T, pool *pgxpool.Pool, who string, disabled bool) (id int64) {
	t.Helper()
	ctx := t.Context()
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, webauthn_handle, disabled_at)
		VALUES ($1, $1, 'x', sha256($1::text::bytea), CASE WHEN $2::bool THEN now() END) RETURNING id`, who, disabled).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mail_provisioned (user_id, address, remote_id) VALUES ($1, $2::text || '@example.org', $2)`, id, who); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `WITH a AS (INSERT INTO app_passwords (user_id, name, token_hash) VALUES ($1, 'Phone', sha256($2::text::bytea)) RETURNING id)
		INSERT INTO mail_device_passwords (app_password_id, address, remote_account, credential_id) SELECT id, $2 || '@example.org', $2, $2 || '-phone' FROM a`, id, who); err != nil {
		t.Fatal(err)
	}
	return id
}

// A disabled person's mailbox is shut on a mail server that checks its own
// passwords, and the phone's password stays. One passing error changes
// nothing; only where the server refuses are that person's phone passwords
// revoked, and nobody else's.
func TestShutDisabled(t *testing.T) {
	pool, log := testenv.Postgres(t), slog.New(slog.DiscardHandler)
	a, c := newAccessServer(t)
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Client: c, Log: log})
	for _, who := range []string{"ada", "bob", "cat"} {
		a.permissions[who] = map[string]any{"@type": "Inherit"}
	}
	ada, bob := makePerson(t, pool, "ada", true), makePerson(t, pool, "bob", true)
	makePerson(t, pool, "cat", false)
	phones := func() (left []string) {
		t.Helper()
		rows, err := pool.Query(t.Context(), `SELECT credential_id FROM mail_device_passwords WHERE app_password_id IS NOT NULL ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var x string
			if err := rows.Scan(&x); err != nil {
				t.Fatal(err)
			}
			left = append(left, x)
		}
		return left
	}

	a.fails["ada"] = "down"
	if err := s.followAccess(t.Context(), ada); err == nil || jobs.IsPermanent(err) {
		t.Fatalf("with the mail server away: %v, want to be tried again", err)
	}
	if got := phones(); len(got) != 3 || len(a.revoked) != 0 {
		t.Fatalf("a passing error left %v and revoked %v", got, a.revoked)
	}
	delete(a.fails, "ada")
	if err := s.followAccess(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	if off, _ := a.permissions["ada"]["disabledPermissions"].(map[string]any); !slices.Contains(slices.Collect(maps.Keys(off)), "authenticate") {
		t.Errorf("ada's mailbox is open: %v", a.permissions["ada"])
	}
	if got := phones(); len(got) != 3 || len(a.revoked) != 0 {
		t.Errorf("shutting left the phones %v and revoked %v", got, a.revoked)
	}

	a.fails["bob"] = "refused"
	if err := s.followAccess(t.Context(), bob); err != nil {
		t.Fatal(err)
	}
	if got := phones(); !slices.Equal(got, []string{"ada-phone", "cat-phone"}) || !slices.Equal(a.revoked, []string{"bob-phone"}) {
		t.Errorf("where it is refused, the phones left are %v and %v was revoked", got, a.revoked)
	}
}

// A hold taken up again before its release ran is not released.
func TestReleaseSparesHoldInUse(t *testing.T) {
	pool, log := testenv.Postgres(t), slog.New(slog.DiscardHandler)
	a, c := newAccessServer(t)
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Client: c, Log: log})
	ada := makePerson(t, pool, "ada", false)
	if _, err := pool.Exec(t.Context(), `INSERT INTO legal_holds (user_id, mail_hold) VALUES ($1, 'h1')`, ada); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseUnused(t.Context(), "h1"); err != nil || a.released != 0 {
		t.Fatalf("a hold in use was released %d times: %v", a.released, err)
	}
	if err := s.releaseUnused(t.Context(), "h0"); err != nil || a.released != 1 {
		t.Fatalf("a hold no longer used was released %d times: %v", a.released, err)
	}
}
