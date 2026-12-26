package passwords

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/totp"
	"hearth/internal/fault"
)

// TestRequireTwoFactor: with "Require two-factor for unlock with Hearth's
// sign-in" on, the sealed key goes only to a sign-in that passed a second
// factor; it can be turned on only by an account that has one, and off,
// from a sign-in without one, only with the vault's own key.
func TestRequireTwoFactor(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("tfa")
	_, key := f.create(p, true)
	strong := p
	strong.SecondFactor = true

	st, err := f.s.State(ctx, p)
	if err != nil || st.Settings.UnlockNeedsTwoFactor || st.TwoFactorSetUp || st.SessionTwoFactor {
		t.Fatalf("default: %+v %v", st, err)
	}
	if st, _ := f.s.State(ctx, strong); !st.SessionTwoFactor {
		t.Fatal("the sign-in's second factor not shown")
	}
	// Off (the default): any full sign-in gets the key, as before.
	if got, err := f.s.SigninKey(ctx, p); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("off: %v", err)
	}

	need := Settings{UnlockWithSignin: true, UnlockNeedsTwoFactor: true, AutoLockMinutes: 15, ClipboardSeconds: 30}
	plain := need
	plain.UnlockNeedsTwoFactor = false
	// An account without a second factor cannot turn it on.
	if _, err := f.s.SetSettings(ctx, strong, need, nil); !errors.Is(err, ErrNoTwoFactor) {
		t.Fatalf("on without two-factor: %v", err)
	}
	f.twoFactor[p.ID] = true
	st, err = f.s.SetSettings(ctx, p, need, nil)
	if err != nil || !st.Settings.UnlockNeedsTwoFactor || !st.TwoFactorSetUp || !st.SigninKeyKept {
		t.Fatalf("on: %+v %v", st, err)
	}

	// The key: refused to the password-only sign-in, given to the other.
	if _, err := f.s.SigninKey(ctx, p); !errors.Is(err, ErrNeedsTwoFactor) {
		t.Fatalf("password-only sign-in got the key: %v", err)
	}
	if got, err := f.s.SigninKey(ctx, strong); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("two-factor sign-in: %v", err)
	}
	// Other settings still change from the password-only sign-in, the
	// requirement kept.
	need.AutoLockMinutes = 60
	if st, err := f.s.SetSettings(ctx, p, need, nil); err != nil || st.Settings.AutoLockMinutes != 60 {
		t.Fatalf("auto-lock: %+v %v", st, err)
	}
	plain.AutoLockMinutes = 60

	// Turning it off from the password-only sign-in: not without the
	// vault's key, not with another key.
	for _, k := range [][]byte{nil, randBytes(UserKeyLen), key[:10]} {
		if _, err := f.s.SetSettings(ctx, p, plain, k); err == nil {
			t.Fatalf("turned off with %d bytes of key", len(k))
		}
	}
	if _, err := f.s.SigninKey(ctx, p); !errors.Is(err, ErrNeedsTwoFactor) {
		t.Fatalf("still refused: %v", err)
	}
	// With the vault's key (the vault opened with its password), yes.
	if st, err := f.s.SetSettings(ctx, p, plain, key); err != nil || st.Settings.UnlockNeedsTwoFactor {
		t.Fatalf("off with the key: %+v %v", st, err)
	}
	if got, err := f.s.SigninKey(ctx, p); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("after off: %v", err)
	}
	// And from a sign-in that passed two-factor, without the key.
	if _, err := f.s.SetSettings(ctx, p, need, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetSettings(ctx, strong, plain, nil); err != nil {
		t.Fatalf("off from a two-factor sign-in: %v", err)
	}
	var on, off int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action = 'security.passwords_unlock_two_factor_on'),
		count(*) FILTER (WHERE action = 'security.passwords_unlock_two_factor_off') FROM audit_log`).Scan(&on, &off)
	if on != 2 || off != 2 {
		t.Fatalf("recorded: %d on, %d off", on, off)
	}
}

// TestTwoStepThroughTheRelay: two-step login turned on through Hearth's
// relay with Bitwarden's calls; afterwards a sign-in with the vault
// password alone is refused by Vaultwarden, one with a code or the
// recovery code passes, and Hearth's own access (the API key) keeps
// working; turned off again, the password alone signs in.
func TestTwoStepThroughTheRelay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("tsl")
	n, _ := f.create(p, false)
	st, _ := f.s.State(ctx, p)
	hash := map[string]any{"masterPasswordHash": n.AuthHash}

	if res := f.pass(p, "GET", "/api/two-factor", nil); res.Status != 200 || bytes.Contains(res.Body, []byte(`"enabled":true`)) {
		t.Fatalf("list: %d %s", res.Status, res.Body)
	}
	secret := func() (string, string) {
		res := f.pass(p, "POST", "/api/two-factor/get-authenticator", hash)
		var got struct {
			Authenticator struct{ Key string } `json:"authenticator"`
			Token         string               `json:"userVerificationToken"`
		}
		if res.Status != 200 || json.Unmarshal(res.Body, &got) != nil || len(got.Authenticator.Key) != 32 || got.Token == "" {
			t.Fatalf("get-authenticator: %d %s", res.Status, res.Body)
		}
		return got.Authenticator.Key, got.Token
	}
	key, tok := secret()
	uri, svg, err := f.s.TwoStepQR(ctx, p, key)
	if err != nil || !strings.HasPrefix(uri, "otpauth://totp/Hearth%20Passwords:"+st.Email+"?") || !strings.Contains(uri, "secret="+key) || !strings.HasPrefix(svg, "<svg") {
		t.Fatalf("qr: %s %v", uri, err)
	}
	if _, _, err := f.s.TwoStepQR(ctx, p, "NOTBASE32!"); err == nil {
		t.Fatal("a bad secret drawn")
	}
	// The vault password's hash is checked (a wrong one counted).
	if res := f.pass(p, "POST", "/api/two-factor/get-authenticator", map[string]any{"masterPasswordHash": b64(randBytes(32))}); res.Status != 400 {
		t.Fatalf("wrong hash: %d %s", res.Status, res.Body)
	}
	raw, _ := base32.StdEncoding.DecodeString(key)
	step := totp.Step(time.Now())
	if res := f.pass(p, "PUT", "/api/two-factor/authenticator", map[string]any{"key": key, "token": "000000", "userVerificationToken": tok}); res.Status != 400 {
		t.Fatalf("wrong code: %d %s", res.Status, res.Body)
	}
	res := f.pass(p, "PUT", "/api/two-factor/authenticator", map[string]any{"key": key, "token": totp.Code(raw, step), "userVerificationToken": tok})
	if res.Status != 200 || !bytes.Contains(res.Body, []byte(`"enabled":true`)) {
		t.Fatalf("enable: %d %s", res.Status, res.Body)
	}
	res = f.pass(p, "POST", "/api/two-factor/get-recover", hash)
	var rec struct {
		Code string `json:"code"`
	}
	if res.Status != 200 || json.Unmarshal(res.Body, &rec) != nil || len(rec.Code) != 32 {
		t.Fatalf("recovery code: %d %s", res.Status, res.Body)
	}

	// Bitwarden's apps: the vault password alone no longer signs in; with
	// a code (the next step's, as the current one was used) it does.
	if status, body := passwordGrant(t, st.Email, n.AuthHash, nil); status != 400 || !strings.Contains(body, "TwoFactorProviders") {
		t.Fatalf("password alone: %d %s", status, body)
	}
	if status, body := passwordGrant(t, st.Email, n.AuthHash, url.Values{"twoFactorProvider": {"0"}, "twoFactorToken": {totp.Code(raw, step+1)}}); status != 200 {
		t.Fatalf("with a code: %d %s", status, body)
	}
	// Hearth: a new token from the API key still comes (the kept one
	// dropped first, so this asks Vaultwarden again).
	f.s.forgetToken(ctx, p.ID)
	if res := f.pass(p, "GET", "/api/sync", nil); res.Status != 200 {
		t.Fatalf("Hearth's own access with two-step on: %d", res.Status)
	}

	// Off: the secret in use and a fresh token.
	key2, tok2 := secret()
	if key2 != key {
		t.Fatal("get-authenticator did not return the secret in use")
	}
	if res := f.pass(p, "DELETE", "/api/two-factor/authenticator", map[string]any{"key": key2, "userVerificationToken": tok2}); res.Status != 200 {
		t.Fatalf("disable: %d %s", res.Status, res.Body)
	}
	if status, body := passwordGrant(t, st.Email, n.AuthHash, nil); status != 200 {
		t.Fatalf("password alone after turning it off: %d %s", status, body)
	}

	// On again: the recovery code (in groups, lower case) signs in and
	// ends two-step login.
	key, tok = secret()
	raw, _ = base32.StdEncoding.DecodeString(key)
	if res := f.pass(p, "PUT", "/api/two-factor/authenticator", map[string]any{"key": key, "token": totp.Code(raw, totp.Step(time.Now())), "userVerificationToken": tok}); res.Status != 200 {
		t.Fatalf("enable again: %d %s", res.Status, res.Body)
	}
	grouped := strings.ToLower(rec.Code[:4] + " " + rec.Code[4:])
	if status, body := passwordGrant(t, st.Email, n.AuthHash, url.Values{"twoFactorProvider": {"8"}, "twoFactorToken": {grouped}}); status != 200 {
		t.Fatalf("recovery code: %d %s", status, body)
	}
	if res := f.pass(p, "GET", "/api/two-factor", nil); bytes.Contains(res.Body, []byte(`"enabled":true`)) {
		t.Fatalf("still on after the recovery code: %s", res.Body)
	}

	// Other two-factor methods (security keys have their own test,
	// TestSecurityKeysThroughTheRelay) and other calls stay out of reach.
	for _, c := range [][2]string{{"POST", "/api/two-factor/get-email"}, {"PUT", "/api/two-factor/yubikey"}, {"POST", "/api/two-factor/authenticator"}} {
		if _, err := f.s.Pass(ctx, p, Call{Method: c[0], Path: c[1]}); !isRefused(err) {
			t.Errorf("%s %s: %v", c[0], c[1], err)
		}
	}
}

func isRefused(err error) bool {
	fe, ok := fault.As(err)
	return ok && fe.Code == "not_relayed"
}

// passwordGrant signs in to the test Vaultwarden as a Bitwarden app does
// with the vault password (its hash), and the two-step values given.
func passwordGrant(t *testing.T, email, hash string, twoStep url.Values) (int, string) {
	t.Helper()
	form := url.Values{"grant_type": {"password"}, "scope": {"api offline_access"}, "client_id": {"cli"}, "username": {email},
		"password": {hash}, "device_identifier": {"5b0c1a52-6a3e-4c1e-9a55-2d6f3a1b7c90"}, "device_name": {"test"}, "device_type": {"8"}}
	for k, v := range twoStep {
		form[k] = v
	}
	req, err := http.NewRequest(http.MethodPost, os.Getenv("TEST_VAULTWARDEN_URL")+"/identity/connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Bitwarden-Client-Version", "2026.12.0")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}
