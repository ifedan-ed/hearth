package httpapi_test

import (
	"crypto/rand"
	"testing"
	"time"

	"hearth/internal/auth/totp"
	"hearth/internal/oidc/oidctest"
	"hearth/internal/talk/talktest"
)

// TestTalkRequireTwoFactor: once "Require two-factor to open messages" is
// on, a sign-in with the password alone neither opens them nor switches it
// off; one with two-factor does, and so does one through the organisation.
func TestTalkRequireTwoFactor(t *testing.T) {
	e := talkEnv(t)
	set := func(c *client, need, typing bool) resp {
		return c.do("PUT", "/api/v1/talk/settings", map[string]any{"online": true, "lastSeen": true, "typing": typing, "requireTwoFactor": need})
	}
	a := newTalker(t, e, "alice") // signed in with the password alone
	secret := decodeSecret(t, must(t, a.do("POST", "/api/v1/me/totp/begin", nil), 200).body["secret"].(string))
	must(t, a.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)
	strong := e.client()
	must(t, strong.signin("alice", pw), 200)
	must(t, strong.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": totp.Code(secret, totp.Step(time.Now())+1)}), 200)
	must(t, set(strong, true, true), 200)

	if r := must(t, set(a.client, false, true), 403); r.code() != "talk_needs_two_factor" {
		t.Errorf("switched off by a password: %s", r.raw)
	}
	must(t, a.do("POST", "/api/v1/talk/unlock", nil), 403)
	must(t, set(a.client, true, false), 200) // the other switches are free
	must(t, strong.do("POST", "/api/v1/talk/unlock", nil), 200)
	must(t, set(strong, false, true), 200)
	must(t, a.do("POST", "/api/v1/talk/unlock", nil), 200)

	// Through the organisation, whose second step is not counted here.
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "ada", Email: "ada@hospital.org", EmailVerified: true})
	must(t, ssoSetup(t, admin, p, nil), 200)
	p.SignInAs("sub-ada")
	b := e.client()
	ssoTrip(t, b, "/api/v1/auth/sso/start")
	id := int64(must(t, ssoMe(t, b), 200).body["user"].(map[string]any)["id"].(float64))
	unlock := make([]byte, 32)
	_, _ = rand.Read(unlock)
	must(t, b.do("POST", "/api/v1/talk/keys", map[string]any{"public": talktest.NewPerson(id).Public, "sealed": talktest.SealedIdentity(1), "unlock": unlock}), 200)
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE talk_accounts SET unlock_needs_two_factor = true WHERE user_id = $1", id); err != nil {
		t.Fatal(err)
	}
	must(t, b.do("POST", "/api/v1/talk/unlock", nil), 403)
	must(t, set(b, false, true), 200)
	must(t, b.do("POST", "/api/v1/talk/unlock", nil), 200)
}
