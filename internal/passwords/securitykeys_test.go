package passwords

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// softKey is a security key in software, enough of one for Vaultwarden's
// WebAuthn two-step login: it answers a registration with a "none"
// attestation and a sign-in with an ES256 signature, as a browser passes
// them on from a real key. The browser side (Hearth's key page on the
// vault's address, Bitwarden's connector) is proven in
// web/e2e/passwords.spec.ts with the browser's own virtual authenticator.
type softKey struct {
	priv   *ecdsa.PrivateKey
	id     []byte
	origin string
	rpID   string
	count  uint32
}

func newSoftKey(t *testing.T, origin string) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	return &softKey{priv: priv, id: randBytes(32), origin: origin, rpID: u.Hostname()}
}

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// clientData is what a browser signs over: the ceremony, the challenge as
// the server gave it (base64url), and the page's origin.
func (k *softKey) clientData(kind, challenge string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return raw
}

func (k *softKey) authData(flags byte, extra []byte) []byte {
	h := sha256.Sum256([]byte(k.rpID))
	k.count++
	out := append(h[:], flags)
	out = binary.BigEndian.AppendUint32(out, k.count)
	return append(out, extra...)
}

// register answers Vaultwarden's creation options.
func (k *softKey) register(t *testing.T, options map[string]any) map[string]any {
	t.Helper()
	x, y := k.priv.PublicKey.X.FillBytes(make([]byte, 32)), k.priv.PublicKey.Y.FillBytes(make([]byte, 32))
	// COSE_Key: EC2 (1: 2), ES256 (3: -7), P-256 (-1: 1), x, y.
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		t.Fatal(err)
	}
	cred := make([]byte, 16) // AAGUID: zero
	cred = binary.BigEndian.AppendUint16(cred, uint16(len(k.id)))
	cred = append(append(cred, k.id...), cose...)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(0x41, cred)})
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"id": b64u(k.id), "rawId": b64u(k.id), "type": "public-key",
		"response": map[string]any{"attestationObject": b64u(att), "clientDataJSON": b64u(k.clientData("webauthn.create", options["challenge"].(string)))}}
}

// sign answers a sign-in challenge (Vaultwarden's request options) in the
// form Bitwarden's connector hands to an app (clientDataJson spelled as
// Bitwarden spells it).
func (k *softKey) sign(t *testing.T, challenge string) string {
	t.Helper()
	ad := k.authData(0x01, nil)
	cd := k.clientData("webauthn.get", challenge)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"id": b64u(k.id), "rawId": b64u(k.id), "type": "public-key", "extensions": map[string]any{},
		"response": map[string]any{"authenticatorData": b64u(ad), "clientDataJson": b64u(cd), "signature": b64u(sig)}})
	return string(raw)
}

// TestSecurityKeysThroughTheRelay: a security key added through Hearth's
// relay with Bitwarden's calls (the browser's answer coming from Hearth's
// key page in the app; a software key here); then Vaultwarden asks a
// Bitwarden app for the key after the vault password, accepts the key's
// answer and refuses a forged one, Hearth's own access (the API key)
// keeps working, and turning keys off lets the password alone sign in.
func TestSecurityKeysThroughTheRelay(t *testing.T) {
	origin := os.Getenv("TEST_VAULTWARDEN_PUBLIC_URL")
	if origin == "" {
		t.Skip("TEST_VAULTWARDEN_PUBLIC_URL (the test Vaultwarden's DOMAIN, scripts/test.sh) not set")
	}
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("tsk")
	n, _ := f.create(p, false)
	st, _ := f.s.State(ctx, p)
	hash := map[string]any{"masterPasswordHash": n.AuthHash}

	keys := func() (enabled bool, count int, token string) {
		res := f.pass(p, "POST", "/api/two-factor/get-webauthn", hash)
		var got struct {
			WebAuthn struct {
				Enabled bool              `json:"enabled"`
				Keys    []json.RawMessage `json:"keys"`
			} `json:"webAuthn"`
			Token string `json:"userVerificationToken"`
		}
		if res.Status != 200 || json.Unmarshal(res.Body, &got) != nil || got.Token == "" {
			t.Fatalf("get-webauthn: %d %s", res.Status, res.Body)
		}
		return got.WebAuthn.Enabled, len(got.WebAuthn.Keys), got.Token
	}
	// The vault password's hash is checked (a wrong one counted).
	if res := f.pass(p, "POST", "/api/two-factor/get-webauthn", map[string]any{"masterPasswordHash": b64(randBytes(32))}); res.Status != 400 {
		t.Fatalf("wrong hash: %d %s", res.Status, res.Body)
	}
	on, count, tok := keys()
	if on || count != 0 {
		t.Fatalf("keys before: %v %d", on, count)
	}
	res := f.pass(p, "POST", "/api/two-factor/get-webauthn-challenge", map[string]any{"userVerificationToken": tok})
	var opts struct {
		Options map[string]any `json:"options"`
	}
	if res.Status != 200 || json.Unmarshal(res.Body, &opts) != nil || opts.Options["challenge"] == nil {
		t.Fatalf("challenge: %d %s", res.Status, res.Body)
	}
	if rp := opts.Options["rp"].(map[string]any); rp["id"] != newSoftKey(t, origin).rpID {
		t.Fatalf("relying party %v, not the vault's address", rp["id"])
	}
	key := newSoftKey(t, origin)
	// An answer made on another address (Hearth's own, say) is refused:
	// that is why the ceremony runs on the vault's address.
	elsewhere := *key
	elsewhere.origin = "https://hearth.example.test"
	if res := f.pass(p, "PUT", "/api/two-factor/webauthn", map[string]any{"id": 1, "name": "Elsewhere",
		"deviceResponse": elsewhere.register(t, opts.Options), "userVerificationToken": tok}); res.Status != 400 {
		t.Fatalf("an answer from another origin: %d %s", res.Status, res.Body)
	}
	// Vaultwarden dropped that challenge: a new one, answered properly.
	_, _, tok = keys()
	res = f.pass(p, "POST", "/api/two-factor/get-webauthn-challenge", map[string]any{"userVerificationToken": tok})
	_ = json.Unmarshal(res.Body, &opts)
	res = f.pass(p, "PUT", "/api/two-factor/webauthn", map[string]any{"id": 1, "name": "Desk key",
		"deviceResponse": key.register(t, opts.Options), "userVerificationToken": tok})
	if res.Status != 200 || !bytes.Contains(res.Body, []byte(`"enabled":true`)) || !bytes.Contains(res.Body, []byte(`"Desk key"`)) {
		t.Fatalf("add the key: %d %s", res.Status, res.Body)
	}
	if res := f.pass(p, "GET", "/api/two-factor", nil); !bytes.Contains(res.Body, []byte(`"type":7`)) {
		t.Fatalf("the method's state: %s", res.Body)
	}

	// Bitwarden's apps: the vault password alone is answered with a
	// challenge for the key (method 7); the key's answer signs in, a
	// forged one does not.
	challenge := func() string {
		status, body := passwordGrant(t, st.Email, n.AuthHash, nil)
		var got struct {
			Providers map[string]struct {
				Challenge string `json:"challenge"`
			} `json:"TwoFactorProviders2"`
		}
		if status != 400 || json.Unmarshal([]byte(body), &got) != nil || got.Providers["7"].Challenge == "" {
			t.Fatalf("password alone: %d %s", status, body)
		}
		return got.Providers["7"].Challenge
	}
	forged := newSoftKey(t, origin)
	forged.id = key.id
	if status, body := passwordGrant(t, st.Email, n.AuthHash, url.Values{"twoFactorProvider": {"7"}, "twoFactorToken": {forged.sign(t, challenge())}}); status != 400 {
		t.Fatalf("a forged answer: %d %s", status, body)
	}
	if status, body := passwordGrant(t, st.Email, n.AuthHash, url.Values{"twoFactorProvider": {"7"}, "twoFactorToken": {key.sign(t, challenge())}}); status != 200 {
		t.Fatalf("the key's answer: %d %s", status, body)
	}
	// Hearth's own access (a new token from the API key).
	f.s.forgetToken(ctx, p.ID)
	if res := f.pass(p, "GET", "/api/sync", nil); res.Status != 200 {
		t.Fatalf("Hearth's own access with a key on: %d", res.Status)
	}
	// The recovery code is the account's one code, whichever method made it.
	if res := f.pass(p, "POST", "/api/two-factor/get-recover", hash); res.Status != 200 || !strings.Contains(string(res.Body), `"code"`) {
		t.Fatalf("recovery code: %d %s", res.Status, res.Body)
	}

	// Off: every key, with a fresh token; the password alone signs in.
	_, count, tok = keys()
	if count != 1 {
		t.Fatalf("keys: %d", count)
	}
	if res := f.pass(p, "DELETE", "/api/two-factor/webauthn/all", map[string]any{"userVerificationToken": tok}); res.Status != 200 {
		t.Fatalf("off: %d %s", res.Status, res.Body)
	}
	if status, body := passwordGrant(t, st.Email, n.AuthHash, nil); status != 200 {
		t.Fatalf("password alone after turning keys off: %d %s", status, body)
	}

	// The single-key removal and the other methods stay out of reach.
	for _, c := range [][2]string{{"DELETE", "/api/two-factor/webauthn"}, {"POST", "/api/two-factor/webauthn"},
		{"POST", "/api/two-factor/get-email"}, {"POST", "/api/two-factor/send-email"}, {"PUT", "/api/two-factor/email"},
		{"POST", "/api/two-factor/get-yubikey"}, {"POST", "/api/two-factor/get-duo"}} {
		if _, err := f.s.Pass(ctx, p, Call{Method: c[0], Path: c[1]}); !isRefused(err) {
			t.Errorf("%s %s: %v", c[0], c[1], err)
		}
	}
}
