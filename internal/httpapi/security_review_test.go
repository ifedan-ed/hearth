package httpapi_test

// The security review of 2026-12-11 (what went live on 2026-12-10/11):
// each test here tries one attack on a route that is new, from the
// outside, as a person who should get nothing: another account, a
// session of the wrong kind, a crafted address. The routes' own tests
// cover their owners' use; these cover the strangers.

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"testing"

	"hearth/internal/config"
)

// webPushOn gives the server a VAPID pair, so browsers may subscribe.
func webPushOn(t *testing.T) func(*config.Config) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := k.PublicKey.Bytes()
	priv, _ := k.Bytes()
	return func(c *config.Config) {
		c.Push.WebPublicKey = base64.RawURLEncoding.EncodeToString(pub)
		c.Push.WebPrivateKey = base64.RawURLEncoding.EncodeToString(priv)
		c.Push.WebSubject = "https://hearth.example"
	}
}

// browserKeys are a subscription's keys as a browser gives them.
func browserKeys(t *testing.T) map[string]string {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	return map[string]string{"p256dh": base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(secret)}
}

// TestSecurityWebPushSubscriptions: a browser subscription is its own
// session's. The phone app's session and an app password cannot add one;
// another account can neither take nor remove one whose session lives; an
// address that is no browser push service's is refused (the server would
// post to it: SSRF); signing out drops it.
func TestSecurityWebPushSubscriptions(t *testing.T) {
	e := newEnv(t, webPushOn(t))
	e.user("ann", false, "user")
	e.user("ben", false, "user")
	ann := e.client()
	must(t, ann.signin("ann", pw), 200)
	ben := e.client()
	must(t, ben.signin("ben", pw), 200)
	keys := browserKeys(t)
	ep := "https://fcm.googleapis.com/fcm/send/ann-browser"
	sub := map[string]any{"endpoint": ep, "keys": keys}
	count := func() int64 {
		return e.dbCount(`SELECT count(*) FROM web_push_subscriptions WHERE endpoint = $1`, ep)
	}

	must(t, ann.do("GET", "/api/v1/push/web/key", nil), 200)
	must(t, ann.do("PUT", "/api/v1/push/web", sub), 204)
	if count() != 1 {
		t.Fatal("ann's subscription was not kept")
	}

	// Another account: neither taken over nor removed.
	if r := ben.do("PUT", "/api/v1/push/web", sub); r.status < 400 {
		t.Fatalf("ben took ann's live subscription: %d %s", r.status, r.raw)
	}
	ben.do("DELETE", "/api/v1/push/web", map[string]any{"endpoint": ep})
	if n := e.dbCount(`SELECT count(*) FROM web_push_subscriptions s JOIN users u ON u.id = s.user_id WHERE s.endpoint = $1 AND u.username = 'ann'`, ep); n != 1 {
		t.Fatalf("ben's request moved or removed ann's subscription (%d left as ann's)", n)
	}

	// The phone app and an app password are no browser session.
	app := e.appClient()
	must(t, app.signin("ann", pw), 200)
	other := map[string]any{"endpoint": "https://fcm.googleapis.com/fcm/send/ann-app", "keys": keys}
	if r := app.do("PUT", "/api/v1/push/web", other); r.status != 403 {
		t.Fatalf("the app's session subscribed a browser: %d %s", r.status, r.raw)
	}
	ap := must(t, ann.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "laptop"}), 200)
	basic := e.client()
	basic.origin, basic.basic = "", []string{"ann", ap.body["secret"].(string)}
	if r := basic.do("PUT", "/api/v1/push/web", other); r.status < 400 {
		t.Fatalf("an app password subscribed a browser: %d %s", r.status, r.raw)
	}

	// Addresses the server must never post to.
	for _, bad := range []string{
		"http://127.0.0.1:8080/internal",
		"https://169.254.169.254/latest/meta-data",
		"https://hearth:8080/api/v1/admin",
		"https://fcm.googleapis.com.attacker.example/x",
		"https://attacker.example/fcm.googleapis.com/x",
		"https://fcm.googleapis.com@attacker.example/x",
		"https://user:pass@fcm.googleapis.com/x",
		"https://fcm.googleapis.com:8443/x",
		"file:///etc/passwd",
		"//fcm.googleapis.com/x",
	} {
		if r := ann.do("PUT", "/api/v1/push/web", map[string]any{"endpoint": bad, "keys": keys}); r.status != 400 && r.status != 422 {
			t.Errorf("endpoint %q: %d %s", bad, r.status, r.raw)
		}
	}
	if n := e.dbCount(`SELECT count(*) FROM web_push_subscriptions`); n != 1 {
		t.Fatalf("%d subscriptions after the refused ones, want 1", n)
	}

	// Signing out ends it.
	must(t, ann.do("POST", "/api/v1/auth/signout", nil), 204)
	if count() != 0 {
		t.Fatal("ann's subscription outlived her sign-out")
	}
}

// TestSecurityBreakoutsOutsiders: a call's breakout rooms are its chat's
// members' alone. Someone outside the chat, and a member of another chat
// naming this call under their own chat, get neither the plan nor a
// token into any room.
func TestSecurityBreakoutsOutsiders(t *testing.T) {
	e, _ := callsEnv(t)
	s := startCall(t, e, "group", "x")
	s.joined(t, e, s.a.p.User, s.b.p.User, s.c.p.User)
	base := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/breakouts", s.room, s.call)
	must(t, s.a.do("POST", base, map[string]any{"rooms": 2, "seats": []map[string]any{{"who": s.b.p.User, "room": 1}, {"who": s.c.p.User, "room": 2}}}), 200)

	zed := newTalker(t, e, "zed")
	yan := newTalker(t, e, "yan")
	theirs := createRoom(t, zed, "group", "Elsewhere", yan.p.User)
	foreign := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/breakouts", theirs, s.call)
	for _, path := range []string{base, foreign} {
		for _, try := range []struct {
			method, path string
			body         any
		}{
			{"GET", path, nil},
			{"POST", path, map[string]any{"rooms": 1, "random": true}},
			{"PUT", path + "/seats", map[string]any{"seats": []map[string]any{{"who": zed.p.User, "room": 1}}}},
			{"PUT", path + "/timer", map[string]any{"minutes": 1}},
			{"POST", path + "/join", map[string]any{"room": 0}},
			{"POST", path + "/join", map[string]any{"room": 1}},
			{"POST", path + "/relay", nil},
			{"POST", path + "/close", nil},
		} {
			if r := zed.do(try.method, try.path, try.body); r.status < 400 {
				t.Errorf("an outsider's %s %s: %d %s", try.method, try.path, r.status, r.raw)
			}
		}
	}
	// The plan is as the host left it.
	v := must(t, s.a.do("GET", base, nil), 200).body
	if v["rooms"].(float64) != 2 || v["open"] != true {
		t.Fatalf("the plan changed: %v", v)
	}
}
