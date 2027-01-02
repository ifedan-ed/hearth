package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"hearth/internal/audit"
	hmail "hearth/internal/mail"
	"hearth/internal/users"
)

// codeMail keeps what the guests' sign-in would have mailed.
type codeMail struct {
	mu   sync.Mutex
	sent []hmail.Message
}

func (m *codeMail) Enabled() bool                { return true }
func (m *codeMail) SignIn(context.Context) error { return nil }
func (m *codeMail) Send(_ context.Context, msg hmail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

func (m *codeMail) last(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("no code mailed")
	}
	code := regexp.MustCompile(`\b\d{6}\b`).FindString(m.sent[len(m.sent)-1].Text)
	if code == "" {
		t.Fatalf("no code in %q", m.sent[len(m.sent)-1].Text)
	}
	return code
}

// TestGuestCodeSignin: a guest signs in with a code mailed to their
// address, once, wrong codes counted as sign-in counts them; asking
// answers alike for anyone, and nobody and an account without an
// address are mailed nothing (members' codes: TestMemberCodeSignin); a
// new code waits 30 seconds; a switched-off guest gets none.
func TestGuestCodeSignin(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	ctx := context.Background()
	g, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "ada@uni.example.ac.uk", Email: "ada@uni.example.ac.uk",
		Password: "nobody knows this one", Kind: users.KindGuest})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "eve", Password: pw}); err != nil {
		t.Fatal(err)
	}

	c := e.client()
	// Nobody, and a member without an address: the same answer, no mail.
	askCode(t, e, c, "nobody@uni.example.ac.uk")
	askCode(t, e, c, "eve")
	if len(mail.sent) != 0 {
		t.Fatalf("mailed: %+v", mail.sent)
	}
	askCode(t, e, c, "ADA@uni.example.ac.uk")
	code := mail.last(t)
	// Asked again at once: no second mail.
	askCode(t, e, c, "ada@uni.example.ac.uk")
	if len(mail.sent) != 1 {
		t.Fatalf("a second code within 30 seconds: %d mails", len(mail.sent))
	}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	must(t, c.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "ada@uni.example.ac.uk", "code": wrong}), 401)
	r := must(t, c.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "ada@uni.example.ac.uk", "code": code}), 200)
	if r.body["signedIn"] != true {
		t.Fatalf("not signed in: %s", r.raw)
	}
	me := must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	if u, _ := me.body["user"].(map[string]any); u == nil || u["kind"] != "guest" {
		t.Fatalf("me: %s", me.raw)
	}
	// Once only.
	must(t, e.client().do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "ada@uni.example.ac.uk", "code": code}), 401)

	// Wrong codes are counted like every secret (internal/auth/tries): a
	// code's ladder, one free (spent above by the used code), the second
	// earns a wait, and then even the right code waits.
	if _, err := e.app.KV.Do(ctx, e.app.KV.B().Del().Key("auth:guestcode-sent:"+itoa(g.ID)).Build()).AsInt64(); err != nil {
		t.Fatal(err)
	}
	askCode(t, e, c, "ada@uni.example.ac.uk")
	code = mail.last(t)
	x := e.client()
	if r := must(t, x.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "ada@uni.example.ac.uk", "code": wrong}), 429); r.body["message"] != "Too many tries. Wait 1 minute." {
		t.Fatal(r.raw)
	}
	must(t, x.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "ada@uni.example.ac.uk", "code": code}), 429)

	// Switched off: no code.
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, g.ID, true); err != nil {
		t.Fatal(err)
	}
	_, _ = e.app.KV.Do(ctx, e.app.KV.B().Del().Key("auth:guestcode-sent:"+itoa(g.ID)).Build()).AsInt64()
	before := len(mail.sent)
	askCode(t, e, e.client(), "ada@uni.example.ac.uk")
	if len(mail.sent) != before {
		t.Fatal("a switched-off guest was mailed a code")
	}
}

// askCode asks for a sign-in code and waits for what follows the answer.
func askCode(t *testing.T, e *env, c *client, address string) resp {
	t.Helper()
	r := must(t, c.do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": address}), 200)
	e.app.Auth.Wait()
	return r
}

// brokenMail is a mail server that takes no mail; down: nor a sign-in.
type brokenMail struct{ down error }

func (brokenMail) Enabled() bool                             { return true }
func (brokenMail) Send(context.Context, hmail.Message) error { return errors.New("refused") }
func (m brokenMail) SignIn(context.Context) error            { return m.down }

// TestGuestCodeTellsNothing: the answer does not wait for the mail, so
// even one that is refused is answered as a name nobody has; a mail server
// that is down is said to both.
func TestGuestCodeTellsNothing(t *testing.T) {
	e := newEnv(t)
	e.app.Auth.SetGuestMailer(brokenMail{})
	if _, err := e.app.Users.Create(context.Background(), audit.Actor{Name: "test"}, users.NewUser{Username: "ada@uni.example.ac.uk", Email: "ada@uni.example.ac.uk",
		Password: "nobody knows this one", Kind: users.KindGuest}); err != nil {
		t.Fatal(err)
	}
	names := []string{"ada@uni.example.ac.uk", "nobody@uni.example.ac.uk"}
	for _, a := range names {
		if r := askCode(t, e, e.client(), a); r.body["state"] == nil {
			t.Fatalf("%s: %s", a, r.raw)
		}
	}
	e.app.Auth.SetGuestMailer(brokenMail{down: errors.New("connection refused")})
	for _, a := range names {
		r := must(t, e.client().do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": a}), 502)
		if r.body["code"] != "mail_failed" {
			t.Fatalf("%s: %s", a, r.raw)
		}
	}
}

// linkOf is the sign-in link in the last mail, split into its path and
// the fragment's fields.
func (m *codeMail) linkOf(t *testing.T) (string, url.Values) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	link := regexp.MustCompile(`https?://\S+`).FindString(m.sent[len(m.sent)-1].Text)
	u, err := url.Parse(link)
	if err != nil || link == "" {
		t.Fatalf("no link in %q", m.sent[len(m.sent)-1].Text)
	}
	f, _ := url.ParseQuery(u.Fragment)
	return u.Path, f
}

// A sign-in link comes back where the sign-in began: the app's path when
// the app asked (it opens the app), the web's when a browser did (it
// stays on the web). The fragment carries address, code and the state
// the start answered; with the state the code works only for the
// sign-in it was mailed for, without it the code alone (another device).
// Answers to strangers' addresses look the same, state included.
func TestSigninLinkComesBackWhereItBegan(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	ctx := context.Background()
	g, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "ada@uni.example.ac.uk", Email: "ada@uni.example.ac.uk",
		Password: "nobody knows this one", Kind: users.KindGuest})
	if err != nil {
		t.Fatal(err)
	}
	resend := func() {
		_, _ = e.app.KV.Do(ctx, e.app.KV.B().Del().Key("auth:guestcode-sent:"+itoa(g.ID)).Build()).AsInt64()
	}
	clearState := func(addr string) {
		h := sha256.Sum256([]byte(addr))
		_, _ = e.app.KV.Do(ctx, e.app.KV.B().Del().Key("auth:guestcode-state:"+hex.EncodeToString(h[:])).Build()).AsInt64()
	}

	// Begun in the app: the app's link, the app completes with the state
	// and gets its Bearer session.
	a := e.appClient()
	r := askCode(t, e, a, "ada@uni.example.ac.uk")
	state, _ := r.body["state"].(string)
	path, f := mail.linkOf(t)
	if path != "/app/signin/code" || f.Get("a") != "ada@uni.example.ac.uk" || f.Get("c") != mail.last(t) || f.Get("s") != state || len(state) < 20 {
		t.Fatalf("app link: %s %v (state %q)", path, f, state)
	}
	// Asked again within the wait: the same state (no second mail).
	if r2 := askCode(t, e, a, "ada@uni.example.ac.uk"); r2.body["state"] != state {
		t.Fatalf("a second state within the wait: %s", r2.raw)
	}
	// Another state (an older sign-in's) does not complete it.
	wrongState := strings.Repeat("A", len(state))
	must(t, a.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": f.Get("a"), "code": f.Get("c"), "state": wrongState}), 401)
	resend()
	clearState("ada@uni.example.ac.uk")
	r = askCode(t, e, a, "ada@uni.example.ac.uk")
	state = r.body["state"].(string)
	_, f = mail.linkOf(t)
	r = must(t, a.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": f.Get("a"), "code": f.Get("c"), "state": f.Get("s")}), 200)
	if r.body["signedIn"] != true || a.bearer == "" || r.header.Get("Set-Cookie") != "" {
		t.Fatalf("the app's completion: %s", r.raw)
	}

	// Begun in a browser: the web's link.
	resend()
	clearState("ada@uni.example.ac.uk")
	b := e.client()
	r = askCode(t, e, b, "ada@uni.example.ac.uk")
	path, f = mail.linkOf(t)
	if path != "/signin/code" || f.Get("s") != r.body["state"] {
		t.Fatalf("web link: %s %v", path, f)
	}
	// Opened on another device, which holds no state: the code alone.
	other := e.client()
	if r := must(t, other.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": f.Get("a"), "code": f.Get("c")}), 200); r.body["signedIn"] != true {
		t.Fatalf("code alone: %s", r.raw)
	}

	// A stranger's address: the same answer, a state of the same shape,
	// the same state again within the wait, and no mail.
	before := len(mail.sent)
	s1 := askCode(t, e, b, "nobody@uni.example.ac.uk").body["state"]
	s2 := askCode(t, e, b, "nobody@uni.example.ac.uk").body["state"]
	if s1 == nil || s1 != s2 || len(s1.(string)) != len(state) || len(mail.sent) != before {
		t.Fatalf("stranger: %v %v, %d mails", s1, s2, len(mail.sent)-before)
	}
}
