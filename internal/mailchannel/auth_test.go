package mailchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth"
	"hearth/internal/auth/tries"
	"hearth/internal/fault"
)

// fakeSignin accepts the secret "right-secret" for owner 1 and answers
// err when set; it notes what it was asked.
type fakeSignin struct {
	err      error
	client   auth.Client
	login    string
	owner    int64
	mailbox  int64
	protocol string
	calls    int
}

func (f *fakeSignin) MailSignin(_ context.Context, c auth.Client, login string, ownerID, mailboxID int64, secret, protocol string) error {
	f.calls++
	f.client, f.login, f.owner, f.mailbox, f.protocol = c, login, ownerID, mailboxID, protocol
	if f.err != nil {
		return f.err
	}
	if ownerID == 1 && secret == "right-secret" {
		return nil
	}
	return fault.New(401, "wrong_credentials", "Wrong username or app password")
}

func post(t *testing.T, h http.Handler, body string) result {
	t.Helper()
	r := httptest.NewRequest("POST", Prefix+"auth", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testKey)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	out := result{status: w.Code, header: w.Header(), raw: w.Body.String()}
	if err := json.Unmarshal(w.Body.Bytes(), &out.body); err != nil {
		t.Fatalf("the answer is not JSON: %q", out.raw)
	}
	return out
}

// The sign-in question's door: the contract's answers, one refusal for
// every wrong try, and what is passed on to the check. The check itself
// is tested on a real database (internal/httpapi, mailauth_test.go).
func TestAuth(t *testing.T) {
	var logs bytes.Buffer
	sign := &fakeSignin{}
	h := New(Deps{Key: testKey, Mail: &fakeMail{}, Calendars: fakeCalendars{}, Signin: sign, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	ask := func(login, secret, protocol, ip string) result {
		b, _ := json.Marshal(map[string]string{"login": login, "secret": secret, "protocol": protocol, "remoteIp": ip})
		return post(t, h, string(b))
	}

	r := ask("Ada@Corp.example", "right-secret", "imap", "203.0.113.7")
	if r.status != 200 || r.raw != `{"account":"ada@corp.example","scopes":["mail"]}`+"\n" {
		t.Fatalf("right: %d %q", r.status, r.raw)
	}
	if sign.owner != 1 || sign.protocol != "imap" || sign.client.IP.String() != "203.0.113.7" || sign.login != "Ada@Corp.example" {
		t.Fatalf("passed on: %+v", sign)
	}
	// An IPv4 address written as IPv6 is the same network.
	ask("ada@corp.example", "right-secret", "activesync", "::ffff:203.0.113.7")
	if sign.client.IP.String() != "203.0.113.7" {
		t.Fatalf("mapped address: %v", sign.client.IP)
	}

	// Wrong password and unknown login: the same answer; the unknown
	// login is still judged (and so counted), as nobody's.
	wrong := ask("ada@corp.example", "wrong", "smtp", "203.0.113.7")
	unknown := ask("who@elsewhere.example", "right-secret", "smtp", "203.0.113.7")
	if wrong.status != 401 || wrong.raw != `{"error":"invalid"}`+"\n" || unknown.status != 401 || unknown.raw != wrong.raw {
		t.Fatalf("wrong: %d %q; unknown: %d %q", wrong.status, wrong.raw, unknown.status, unknown.raw)
	}
	if sign.owner != 0 {
		t.Fatalf("an unknown login was judged as owner %d", sign.owner)
	}
	// A disabled account is told nothing more.
	sign.err = fault.New(403, "account_disabled", "This account is disabled")
	if r := ask("ada@corp.example", "right-secret", "imap", "203.0.113.7"); r.status != 401 || r.body["error"] != "invalid" {
		t.Fatalf("disabled: %d %s", r.status, r.raw)
	}
	// Held back: 429 with whole seconds, rounded up.
	sign.err = tries.TooMany(59*time.Second + 200*time.Millisecond)
	if r := ask("ada@corp.example", "right-secret", "imap", "203.0.113.7"); r.status != 429 || r.raw != `{"error":"locked"}`+"\n" || r.header.Get("Retry-After") != "60" {
		t.Fatalf("locked: %d %q Retry-After %q", r.status, r.raw, r.header.Get("Retry-After"))
	}
	// Tries cannot be counted: no answer, never a yes.
	sign.err = tries.ErrUnavailable
	if r := ask("ada@corp.example", "right-secret", "imap", "203.0.113.7"); r.status != 503 || r.body["error"] != "unavailable" {
		t.Fatalf("unavailable: %d %s", r.status, r.raw)
	}
	sign.err = errors.New("the database is away")
	if r := ask("ada@corp.example", "right-secret", "imap", "203.0.113.7"); r.status != 500 || r.body["error"] != "internal" {
		t.Fatalf("failure: %d %s", r.status, r.raw)
	}
	sign.err = nil

	// What is not a question is refused before anything is judged.
	before := sign.calls
	for name, body := range map[string]string{
		"not JSON":         "login=ada",
		"no login":         `{"secret":"right-secret","protocol":"imap","remoteIp":"203.0.113.7"}`,
		"no secret":        `{"login":"ada@corp.example","protocol":"imap","remoteIp":"203.0.113.7"}`,
		"no address":       `{"login":"ada@corp.example","secret":"right-secret","protocol":"imap"}`,
		"not an address":   `{"login":"ada@corp.example","secret":"right-secret","protocol":"imap","remoteIp":"mail-client"}`,
		"unknown protocol": `{"login":"ada@corp.example","secret":"right-secret","protocol":"gopher","remoteIp":"203.0.113.7"}`,
		"too large":        `{"login":"` + strings.Repeat("a", 9000) + `","secret":"x","protocol":"imap","remoteIp":"203.0.113.7"}`,
	} {
		if r := post(t, h, body); r.status != 400 || r.body["error"] != "bad_request" {
			t.Fatalf("%s: %d %s", name, r.status, r.raw)
		}
	}
	if sign.calls != before {
		t.Fatalf("a malformed question was judged")
	}
	// Nothing typed by a client is in Hearth's log.
	if strings.Contains(logs.String(), "right-secret") || strings.Contains(logs.String(), "wrong") {
		t.Fatalf("a secret is in the log: %s", logs.String())
	}
}
