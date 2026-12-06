package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"hearth/internal/config"
	"hearth/internal/kv"
)

// Mail passwords from before (internal/mailprov passwordimport.go,
// docs/mail-integration.md "Mail passwords from before"): a linked
// mailbox's own password, handed over by the mail server as its Argon2id
// hash, becomes the person's ordinary Mail app password "Mail" and signs
// their mail programs in through Hearth; anything else is not imported
// and is listed for the admin; a second run changes nothing; a revoked
// one is refused and never comes back; no hash reaches any log.

// stalwartHash is an account password's hash made by the mail server's own
// hasher (Argon2::default(), m=19456 t=2 p=1, as Hearth Mail's hash_secret
// writes it for every new password), from the Stalwart 0.16.27 export
// Hearth Mail keeps as a test fixture (tests/resources/import-0.16.27:
// the admin account, whose password admin.json gives). Not made here: a
// hash Hearth made itself would prove nothing about reading the server's.
const (
	stalwartHash     = "$argon2id$v=19$m=19456,t=2,p=1$Fe/uxFHlRCJlMf7+IMsIKQ$a6wSwgegzbPTXAFHDuMTGUJyVZQPCcdZfkvC57Eq568"
	stalwartPassword = "wZoDr0W3jv30PGK3" // gitleaks:allow: a made-up test password; its hash above was made by a throwaway test server
	// The hash's own bytes, as a log line would show them if it leaked.
	stalwartKeyPart = "a6wSwgegzbPTXAFHDuMTGUJyVZQPCcdZfkvC57Eq568" // gitleaks:allow
)

// exportStandIn answers POST /api/hearth/account-password as Hearth Mail
// does (crates/http/src/api/hearth_password.rs): for each address, an
// answer, or 403 when the mark asked is not the one it holds. It counts
// the questions per address.
type exportStandIn struct {
	token string
	mu    sync.Mutex
	// answers by address; marks: the mark each account carries.
	answers map[string]map[string]any
	marks   map[string]string
	asked   map[string]int
}

func (x *exportStandIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/hearth/account-password" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+x.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var in struct {
		Account    string `json:"account"`
		ExternalID string `json:"externalId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	x.mu.Lock()
	defer x.mu.Unlock()
	x.asked[in.Account]++
	answer, ok := x.answers[in.Account]
	w.Header().Set("Content-Type", "application/json")
	if !ok || x.marks[in.Account] != in.ExternalID {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"refused"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (x *exportStandIn) count(address string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.asked[address]
}

// captureStdout collects what the process writes to standard output
// (where Hearth's log goes, observe.Logger) from now on; the returned
// function stops and returns it. Set before the env is made: the logger
// takes os.Stdout when the app opens.
func captureStdout(t *testing.T) func() string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stdout
	os.Stdout = w
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() { _, _ = io.Copy(&buf, r); close(done) }()
	stopped := false
	stop := func() string {
		if !stopped {
			stopped = true
			os.Stdout = was
			_ = w.Close()
			<-done
		}
		return buf.String()
	}
	t.Cleanup(func() { stop() })
	return stop
}

func TestMailPasswordImport(t *testing.T) {
	logs := captureStdout(t)
	standIn := &exportStandIn{token: "provisioning-key", answers: map[string]map[string]any{}, marks: map[string]string{}, asked: map[string]int{}}
	fake := httptest.NewServer(standIn)
	defer fake.Close()
	e, srv := channelEnv(t, func(c *config.Config) {
		c.LogLevel = "debug" // every line the import could write
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}, ProvisionURL: fake.URL, ProvisionToken: standIn.token}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	// Linked mailboxes, as the reconcile records them (mail_provisioned,
	// and the import waiting), each with what the server says of its
	// password.
	link := func(username, address string, answer map[string]any) int64 {
		t.Helper()
		u := e.user(username, false, "user")
		e.setNative(u.ID, address)
		if _, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_provisioned (user_id, address, remote_id) VALUES ($1, $2, $3)`, u.ID, address, "r"+username); err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_password_imports (user_id, address) VALUES ($1, $2)`, u.ID, address); err != nil {
			t.Fatal(err)
		}
		mark, err := e.app.MailProv.Mark(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		standIn.mu.Lock()
		standIn.marks[address] = mark
		if answer != nil {
			standIn.answers[address] = answer
		}
		standIn.mu.Unlock()
		return u.ID
	}
	ada := link("ada", "ada@corp.example", map[string]any{"account": "ada@corp.example", "format": "argon2id", "hash": stalwartHash})
	link("bob", "bob@corp.example", map[string]any{"account": "bob@corp.example", "format": "unsupported", "reason": "format"})
	link("cy", "cy@corp.example", map[string]any{"account": "cy@corp.example", "format": "none"})
	link("dee", "dee@corp.example", nil) // the server refuses: not the mark it holds
	link("eve", "eve@corp.example", map[string]any{"account": "eve@corp.example", "format": "argon2id", "hash": stalwartHash, "expiresAt": "2027-01-01T00:00:00Z"})
	// Said to be Argon2id, but with a memory cost past what Hearth's
	// checker accepts: refused at the import, not at someone's sign-in.
	link("fay", "fay@corp.example", map[string]any{"account": "fay@corp.example", "format": "argon2id",
		"hash": "$argon2id$v=19$m=4194304,t=2,p=1$Fe/uxFHlRCJlMf7+IMsIKQ$" + stalwartKeyPart})

	n, err := e.app.MailProv.ImportPasswords(ctx)
	if err != nil || n != 1 {
		t.Fatalf("the import: %d imported, %v; want Ada's alone", n, err)
	}

	// Ada's mail programs sign in with the password they already had.
	if status, body, _ := mailAuth(t, srv, "ada@corp.example", stalwartPassword, "imap", "198.51.100.20"); status != 200 || body["account"] != "ada@corp.example" {
		t.Fatalf("the imported password over IMAP: %d %v", status, body)
	}
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", stalwartPassword+"x", "imap", "198.51.100.20"); status != 401 {
		t.Fatalf("a wrong password beside the imported one: %d", status)
	}
	// Only for her own mailbox, and never for files.
	if status, _, _ := mailAuth(t, srv, "bob@corp.example", stalwartPassword, "imap", "198.51.100.21"); status != 401 {
		t.Fatalf("Ada's imported password for Bob's mailbox: %d", status)
	}
	if got := e.dav("PROPFIND", "/remote.php/dav/files/ada/", "ada", stalwartPassword); got != 401 {
		t.Fatalf("the imported password opened files: %d", got)
	}
	// Counted as any app password: the same wrong one a third time waits.
	var status int
	for range 3 {
		status, _, _ = mailAuth(t, srv, "ada@corp.example", "not-her-password", "smtp", "198.51.100.22")
	}
	if status != 429 {
		t.Fatalf("the third try of one wrong password: %d, want 429", status)
	}
	// Those wrong tries also hold Ada's account count
	// (TestImportedMailPasswordAccountLockout); the minute is let pass.
	forgetAccountTries(t, e, ada)

	// It is one ordinary Mail app password, "Mail", in her list.
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	var mailID int64
	for _, x := range must(t, a.do("GET", "/api/v1/me/security", nil), 200).body["appPasswords"].([]any) {
		ap := x.(map[string]any)
		if ap["name"] != "Mail" || ap["scope"] != "mail" {
			t.Fatalf("Ada's app passwords: %v; want one Mail password named Mail", ap)
		}
		mailID = int64(ap["id"].(float64))
	}
	if mailID == 0 {
		t.Fatal("no Mail app password listed for Ada")
	}

	// The admin sees whose were not imported, and why.
	r := must(t, admin.do("GET", "/api/v1/admin/mail/provisioning", nil), 200)
	if strings.Contains(string(r.raw), "argon2") || strings.Contains(string(r.raw), stalwartKeyPart) {
		t.Fatalf("the admin page's answer carries a hash: %s", r.raw)
	}
	state := r.body["passwords"].(map[string]any)
	why := map[string]string{}
	for _, x := range state["notImported"].([]any) {
		p := x.(map[string]any)
		why[p["address"].(string)] = p["why"].(string)
	}
	want := map[string]string{"bob@corp.example": "format", "cy@corp.example": "none", "dee@corp.example": "refused", "eve@corp.example": "expiry", "fay@corp.example": "format"}
	if fmt.Sprint(why) != fmt.Sprint(want) || state["imported"] != float64(1) || state["waiting"] != float64(0) {
		t.Fatalf("the admin's list: %v (imported %v, waiting %v); want %v", why, state["imported"], state["waiting"], want)
	}
	for _, who := range []string{"bob", "cy", "dee", "eve", "fay"} {
		if n := e.dbCount(`SELECT count(*) FROM app_passwords a JOIN users u ON u.id = a.user_id WHERE u.username = $1`, who); n != 0 {
			t.Fatalf("%s got %d app passwords from a password that was not imported", who, n)
		}
	}

	// Running again changes nothing: Ada is not asked about again, she has
	// one app password still; the others are asked again (their password
	// may have changed) and stay listed.
	if n, err := e.app.MailProv.ImportPasswords(ctx); err != nil || n != 0 {
		t.Fatalf("a second run: %d imported, %v", n, err)
	}
	must(t, admin.do("POST", "/api/v1/admin/mail/password-import", nil), 202)
	if standIn.count("ada@corp.example") != 1 || standIn.count("bob@corp.example") != 2 {
		t.Fatalf("questions to the server: Ada %d (want 1), Bob %d (want 2)", standIn.count("ada@corp.example"), standIn.count("bob@corp.example"))
	}
	if n := e.dbCount(`SELECT count(*) FROM app_passwords WHERE user_id = $1`, ada); n != 1 {
		t.Fatalf("Ada has %d app passwords after a second run, want 1", n)
	}

	// Revoked: refused at the next question, and a later run does not
	// bring it back. (A right sign-in first clears this secret's count of
	// wrong tries above, Bob's mailbox and files, so the refusal is the
	// plain no rather than a wait.)
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", stalwartPassword, "imap", "198.51.100.23"); status != 200 {
		t.Fatalf("the imported password before revoking: %d", status)
	}
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/me/app-passwords/%d", mailID), nil), 204)
	if status, body, _ := mailAuth(t, srv, "ada@corp.example", stalwartPassword, "imap", "198.51.100.23"); status != 401 || body["error"] != "invalid" {
		t.Fatalf("the revoked imported password: %d %v", status, body)
	}
	if n, err := e.app.MailProv.ImportPasswords(ctx); err != nil || n != 0 || e.dbCount(`SELECT count(*) FROM app_passwords WHERE user_id = $1`, ada) != 0 {
		t.Fatalf("after revoking, a run imported %d (%v)", n, err)
	}

	// The hash went nowhere but the app password: not the log, the audit
	// log, the list, nor the jobs table.
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE details::text LIKE '%argon2%' OR details::text LIKE '%' || $1 || '%'`, stalwartKeyPart); n != 0 {
		t.Fatalf("%d audit rows carry the hash", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM mail_password_imports WHERE format LIKE '%$%' OR address LIKE '%$%'`); n != 0 {
		t.Fatalf("the import's list carries a hash: %d rows", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM jobs WHERE payload::text LIKE '%argon2%' OR last_error LIKE '%argon2%'`); n != 0 {
		t.Fatalf("%d jobs carry the hash", n)
	}
	out := logs()
	if !strings.Contains(out, "mail password imported") || !strings.Contains(out, "mail password not imported") {
		t.Fatalf("the log does not show the import's lines (is the log captured?): %d bytes", len(out))
	}
	for _, leak := range []string{"$argon2", stalwartKeyPart, stalwartPassword} {
		if strings.Contains(out, leak) {
			t.Fatalf("the log carries %q", leak)
		}
	}
}

// forgetAccountTries clears a person's count of wrong mail-password tries
// on their account, as the time passing would.
func forgetAccountTries(t *testing.T, e *env, userID int64) {
	t.Helper()
	name := fmt.Sprintf("app_password:u%d", userID)
	if err := e.app.KV.Do(context.Background(), e.app.KV.B().Del().Key(kv.Prefix+"tries:"+name, kv.Prefix+"tries-wait:"+name).Build()).Error(); err != nil {
		t.Fatal(err)
	}
}

// liftAccountWait ends the wait the account's count earned, as the time
// passing would, and keeps the count: the next wrong try climbs on.
func liftAccountWait(t *testing.T, e *env, userID int64) {
	t.Helper()
	key := kv.Prefix + fmt.Sprintf("tries-wait:app_password:u%d", userID)
	if err := e.app.KV.Do(context.Background(), e.app.KV.B().Del().Key(key).Build()).Error(); err != nil {
		t.Fatal(err)
	}
}

// TestImportedMailPasswordAccountLockout: an imported mail password was
// chosen by a person, so it can be guessed. Someone trying a new guess
// each time, from a new address each time, is held by the person's
// account count with the password ladder's growing waits (internal/auth/
// tries: free twice, a minute after the third, five after the fourth,
// closed for a day at the fifth), as at Hearth's own sign-in; no
// per-secret count or network ceiling would ever hold them. The right
// password waits too while it runs; Hearth's own sign-in is not held.
func TestImportedMailPasswordAccountLockout(t *testing.T) {
	e, srv := channelEnv(t)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	if _, err := e.app.Pool.Exec(context.Background(), `INSERT INTO app_passwords (user_id, name, password_hash, scope) VALUES ($1, 'Mail', $2, 'mail')`, ada.ID, stalwartHash); err != nil {
		t.Fatal(err)
	}
	guess := 0
	try := func() (int, string) {
		guess++
		status, _, retry := mailAuth(t, srv, "ada@corp.example", fmt.Sprintf("guess-%d", guess), "imap", fmt.Sprintf("203.0.%d.9", 100+guess))
		return status, retry
	}
	for i := 1; i <= 2; i++ {
		if status, _ := try(); status != 401 {
			t.Fatalf("guess %d: %d, want 401", i, status)
		}
	}
	if status, retry := try(); status != 429 || retry != "60" {
		t.Fatalf("the third guess, from a third address: %d Retry-After %q; want 429 and 60", status, retry)
	}
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", stalwartPassword, "imap", "198.51.100.40"); status != 429 {
		t.Fatalf("the right password while the account waits: %d, want 429", status)
	}
	liftAccountWait(t, e, ada.ID)
	if status, retry := try(); status != 429 || retry != "300" {
		t.Fatalf("the fourth guess: %d Retry-After %q; want 429 and 300", status, retry)
	}
	liftAccountWait(t, e, ada.ID)
	if status, retry := try(); status != 429 || retry != "86400" {
		t.Fatalf("the fifth guess: %d Retry-After %q; want 429 and a day", status, retry)
	}
	// Hearth's own sign-in is another count.
	must(t, e.client().signin("ada", pw), 200)
	// Over: the right password passes and clears the count.
	forgetAccountTries(t, e, ada.ID)
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", stalwartPassword, "imap", "198.51.100.41"); status != 200 {
		t.Fatalf("the right password after the wait: %d", status)
	}
}
