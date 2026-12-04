package httpapi_test

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/totp"
	"hearth/internal/config"
	"hearth/internal/passwords"
	"hearth/internal/vaultwarden"
)

// The Passwords API's own rules, against a real throwaway Vaultwarden
// (TEST_VAULTWARDEN_URL; scripts/test.sh starts one). Signed out, guests
// and other kinds of caller are covered for every route by
// TestEveryRouteChecksAccess; these check what is particular to it.

func passwordsEnv(t *testing.T) *env {
	url, token := os.Getenv("TEST_VAULTWARDEN_URL"), os.Getenv("TEST_VAULTWARDEN_ADMIN_TOKEN")
	if url == "" {
		t.Skip("TEST_VAULTWARDEN_URL not set; run scripts/test.sh")
	}
	return newEnv(t, func(c *config.Config) {
		c.Passwords = config.Passwords{URL: url, AdminToken: token, EmailDomain: "vault.hearth.test", PublicURL: "https://vault.hearth.test"}
	})
}

func rnd(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func cipherStr(n int) string { return "2." + rnd(16) + "|" + rnd(n) + "|" + rnd(32) }

// newVaultBody is what a browser sends to make a vault (random but well
// formed: Vaultwarden never opens it).
func newVaultBody(userKey []byte) map[string]any {
	return map[string]any{
		"authHash": rnd(32), "wrappedUserKey": cipherStr(80), "publicKey": rnd(294), "wrappedPrivateKey": cipherStr(1232),
		"kdf":              map[string]any{"type": 1, "iterations": 3, "memory": 64, "parallelism": 4},
		"unlockWithSignin": userKey != nil, "userKey": userKey,
	}
}

func TestPasswordsOffWithoutVaultwarden(t *testing.T) {
	e := newEnv(t)
	e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	if r := must(t, c.do("GET", "/api/v1/passwords", nil), 404); r.code() != "passwords_off" {
		t.Fatal(r.code())
	}
	// Not in the app menu either.
	me := must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	if hasApp(me, "passwords") {
		t.Fatalf("Passwords listed without Vaultwarden: %v", appIDs(me))
	}
}

func TestPasswordsAPI(t *testing.T) {
	e := passwordsEnv(t)
	name := "pw" + strings.ToLower(strings.NewReplacer("+", "", "/", "", "=", "").Replace(rnd(6)))
	e.user(name, false, "user")
	e.user(name+"b", false, "user")
	c, other := e.client(), e.client()
	must(t, c.signin(name, pw), 200)
	must(t, other.signin(name+"b", pw), 200)

	st := must(t, c.do("GET", "/api/v1/passwords", nil), 200)
	if st.body["hasVault"] != false || st.body["email"] != name+"@vault.hearth.test" {
		t.Fatalf("before: %s", st.raw)
	}
	key := make([]byte, 64)
	_, _ = rand.Read(key)
	// A change needs the session's CSRF token.
	csrf := c.csrf
	c.csrf = ""
	must(t, c.do("POST", "/api/v1/passwords/account", newVaultBody(key)), 403)
	c.csrf = csrf
	must(t, c.do("POST", "/api/v1/passwords/account", newVaultBody(key)), 200)
	t.Cleanup(func() {
		if a, err := e.app.Users.ByUsername(t.Context(), name); err == nil {
			_ = e.app.Passwords.Remove(t.Context(), a.ID)
		}
	})
	if r := must(t, c.do("POST", "/api/v1/passwords/account", newVaultBody(key)), 409); r.code() != "has_vault" {
		t.Fatal(r.code())
	}

	// The key opens for its own account, never for another; the other has
	// no vault.
	r := must(t, c.do("POST", "/api/v1/passwords/unlock", nil), 200)
	if r.body["userKey"] != base64.StdEncoding.EncodeToString(key) {
		t.Fatal("not the key that was sealed")
	}
	if r := must(t, other.do("POST", "/api/v1/passwords/unlock", nil), 409); r.code() != "no_vault" {
		t.Fatal(r.code())
	}
	must(t, other.do("GET", "/api/v1/passwords/vault/api/sync", nil), 409)

	// The relay passes the person's own calls; its list is all it passes.
	sync := must(t, c.do("GET", "/api/v1/passwords/vault/api/sync?excludeDomains=true", nil), 200)
	if !strings.Contains(string(sync.raw), name+"@vault.hearth.test") {
		t.Fatalf("sync: %.200s", sync.raw)
	}
	for _, p := range []string{"/identity/connect/token", "/admin", "/api/accounts/api-key", "/api/accounts/delete"} {
		if r := must(t, c.do("POST", "/api/v1/passwords/vault"+p, map[string]any{}), 404); r.code() != "not_relayed" {
			t.Fatalf("%s: %s", p, r.code())
		}
	}

	// Turning the setting off drops the key; on again needs it.
	off := map[string]any{"settings": map[string]any{"unlockWithSignin": false, "unlockNeedsTwoFactor": false, "autoLockMinutes": 15, "clipboardSeconds": 30}}
	must(t, c.do("PUT", "/api/v1/passwords/settings", off), 200)
	if r := must(t, c.do("POST", "/api/v1/passwords/unlock", nil), 409); r.code() != "no_signin_key" {
		t.Fatal(r.code())
	}
	on := map[string]any{"settings": map[string]any{"unlockWithSignin": true, "unlockNeedsTwoFactor": false, "autoLockMinutes": 15, "clipboardSeconds": 30}}
	must(t, c.do("PUT", "/api/v1/passwords/settings", on), 422)
	on["userKey"] = key
	must(t, c.do("PUT", "/api/v1/passwords/settings", on), 200)

	// People with a vault are offered for organisations; those without are
	// not.
	found := must(t, other.do("GET", "/api/v1/passwords/people?q="+name, nil), 200)
	if !strings.Contains(string(found.raw), name+"@vault.hearth.test") || strings.Contains(string(found.raw), name+"b@") {
		t.Fatalf("people: %s", found.raw)
	}

	// An app password never reaches Passwords.
	ap := must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "phone"}), 200)
	dev := e.client()
	dev.origin = ""
	dev.basic = []string{name, ap.body["secret"].(string)}
	must(t, dev.do("GET", "/api/v1/passwords", nil), 403)
	must(t, dev.do("GET", "/api/v1/passwords/vault/api/sync", nil), 403)

	// Every unlock with Hearth's sign-in is in the audit log.
	var n int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'security.passwords_unlock'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("unlocks recorded: %d %v", n, err)
	}

	// Disabling the Hearth account disables the vault account, and
	// deleting it deletes it.
	u, _ := e.app.Users.ByUsername(t.Context(), name)
	vw := vaultwarden.New(os.Getenv("TEST_VAULTWARDEN_URL"), os.Getenv("TEST_VAULTWARDEN_ADMIN_TOKEN"))
	if err := e.app.Users.SetDisabled(t.Context(), audit.Actor{Name: "test"}, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Passwords.Pass(t.Context(), passwords.Person{ID: u.ID, Username: name}, passwords.Call{Method: "GET", Path: "/api/sync"}); !errors.Is(err, passwords.ErrVaultServer) {
		t.Fatalf("the disabled account's vault still opens: %v", err)
	}
	if _, err := e.app.Users.Delete(t.Context(), audit.Actor{Name: "test"}, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := vw.UserByEmail(t.Context(), name+"@vault.hearth.test"); !vaultwarden.IsStatus(err, 404) {
		t.Fatalf("the vault account stayed: %v", err)
	}
}

// TestPasswordsRequireTwoFactor: with "Require two-factor" on, no route
// hands the vault key to a session that signed in with the password alone;
// a session that passed TOTP gets it from the unlock call.
func TestPasswordsRequireTwoFactor(t *testing.T) {
	e := passwordsEnv(t)
	name := "pw2f" + strings.ToLower(strings.NewReplacer("+", "", "/", "", "=", "").Replace(rnd(6)))
	e.user(name, false, "user")
	c := e.client()
	must(t, c.signin(name, pw), 200)
	key := make([]byte, 64)
	_, _ = rand.Read(key)
	must(t, c.do("POST", "/api/v1/passwords/account", newVaultBody(key)), 200)
	t.Cleanup(func() {
		if a, err := e.app.Users.ByUsername(t.Context(), name); err == nil {
			_ = e.app.Passwords.Remove(t.Context(), a.ID)
		}
	})
	settings := func(need bool) map[string]any {
		return map[string]any{"settings": map[string]any{"unlockWithSignin": true, "unlockNeedsTwoFactor": need, "autoLockMinutes": 15, "clipboardSeconds": 30}}
	}
	// No second factor on the account: refused, nothing stored.
	if r := must(t, c.do("PUT", "/api/v1/passwords/settings", settings(true)), 409); r.code() != "no_two_factor" {
		t.Fatal(r.code())
	}
	setup := must(t, c.do("POST", "/api/v1/me/totp/begin", nil), 200)
	secret := decodeSecret(t, setup.body["secret"].(string))
	must(t, c.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)
	st := must(t, c.do("PUT", "/api/v1/passwords/settings", settings(true)), 200)
	if !strings.Contains(string(st.raw), `"unlockNeedsTwoFactor":true`) || !strings.Contains(string(st.raw), `"sessionTwoFactor":false`) {
		t.Fatalf("on: %s", st.raw)
	}

	// The password-only session (signed in before TOTP was set up): no
	// route answers with the key.
	b64key := base64.StdEncoding.EncodeToString(key)
	if r := must(t, c.do("POST", "/api/v1/passwords/unlock", nil), 403); r.code() != "needs_two_factor" {
		t.Fatal(r.code())
	}
	for _, r := range []resp{
		c.do("GET", "/api/v1/passwords", nil),
		c.do("PUT", "/api/v1/passwords/settings", settings(true)),
		c.do("GET", "/api/v1/passwords/vault/api/sync?excludeDomains=true", nil),
		c.do("GET", "/api/v1/passwords/vault/api/two-factor", nil),
		c.do("POST", "/api/v1/passwords/two-step/qr", map[string]string{"key": "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"}),
		c.do("GET", "/api/v1/passwords/people?q="+name, nil),
	} {
		if r.status != 200 || strings.Contains(string(r.raw), b64key) {
			t.Fatalf("%d, or the key in: %.200s", r.status, r.raw)
		}
	}
	// Nor can it drop the requirement without the vault's key.
	if r := must(t, c.do("PUT", "/api/v1/passwords/settings", settings(false)), 403); r.code() != "needs_two_factor" {
		t.Fatal(r.code())
	}
	must(t, c.do("POST", "/api/v1/passwords/unlock", nil), 403)

	// A sign-in with the code gets it.
	strong := e.client()
	must(t, strong.signin(name, pw), 200)
	must(t, strong.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": totp.Code(secret, totp.Step(time.Now())+1)}), 200)
	if r := must(t, strong.do("POST", "/api/v1/passwords/unlock", nil), 200); r.body["userKey"] != b64key {
		t.Fatal("not the sealed key")
	}
	if r := must(t, strong.do("GET", "/api/v1/passwords", nil), 200); r.body["sessionTwoFactor"] != true {
		t.Fatalf("state: %s", r.raw)
	}
	// The password-only session drops the requirement with the vault's key.
	off := settings(false)
	off["userKey"] = key
	must(t, c.do("PUT", "/api/v1/passwords/settings", off), 200)
	must(t, c.do("POST", "/api/v1/passwords/unlock", nil), 200)
}
