package httpapi_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// softKey is a passkey in software, for the Go tests of passkey
// ceremonies (a browser's virtual authenticator is Chromium's alone, in
// Playwright): one ES256 credential, "none" attestation, the person
// present and verified, not backed up. It answers the options Hearth
// hands out as a browser's navigator.credentials would, in the JSON the
// web app sends (web/src/lib/webauthn.ts).
type softKey struct {
	t      *testing.T
	origin string
	rpID   string
	key    *ecdsa.PrivateKey
	id     []byte
	// handle is the user handle the passkey was made for.
	handle []byte
	count  uint32
}

func newSoftKey(t *testing.T, origin string) *softKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	u, _ := url.Parse(origin)
	return &softKey{t: t, origin: origin, rpID: u.Hostname(), key: key, id: id}
}

var wab64 = base64.RawURLEncoding

// flags: user present, user verified.
const softFlags = 0x01 | 0x04

func (k *softKey) clientData(kind, challenge string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return raw
}

// authData is the authenticator data: the RP ID's hash, the flags, the
// count and, for a creation, the credential and its public key.
func (k *softKey) authData(attested bool) []byte {
	rp := sha256.Sum256([]byte(k.rpID))
	out := append([]byte{}, rp[:]...)
	flags := byte(softFlags)
	if attested {
		flags |= 0x40
	}
	out = append(out, flags)
	k.count++
	out = binary.BigEndian.AppendUint32(out, k.count)
	if !attested {
		return out
	}
	out = append(out, make([]byte, 16)...) // AAGUID: none
	out = binary.BigEndian.AppendUint16(out, uint16(len(k.id)))
	out = append(out, k.id...)
	x, y := make([]byte, 32), make([]byte, 32)
	k.key.X.FillBytes(x)
	k.key.Y.FillBytes(y)
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		k.t.Fatal(err)
	}
	return append(out, cose...)
}

// options reads the challenge (and, for a creation, the user handle) out
// of the options Hearth answered with ({"publicKey": ...}).
func pkOptions(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	pk, ok := body["publicKey"].(map[string]any)
	if !ok {
		t.Fatalf("no publicKey in %v", body)
	}
	return pk
}

// create answers creation options: the credential the web app sends.
func (k *softKey) create(opts map[string]any) map[string]any {
	k.t.Helper()
	pk := pkOptions(k.t, opts)
	user, _ := pk["user"].(map[string]any)
	handle, err := wab64.DecodeString(user["id"].(string))
	if err != nil {
		k.t.Fatal(err)
	}
	k.handle = handle
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(true)})
	if err != nil {
		k.t.Fatal(err)
	}
	return map[string]any{
		"id": wab64.EncodeToString(k.id), "rawId": wab64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    wab64.EncodeToString(k.clientData("webauthn.create", pk["challenge"].(string))),
			"attestationObject": wab64.EncodeToString(att),
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	}
}

// get answers request options with this passkey, naming its user handle
// (a discoverable sign-in).
func (k *softKey) get(opts map[string]any) map[string]any {
	k.t.Helper()
	pk := pkOptions(k.t, opts)
	data := k.authData(false)
	cd := k.clientData("webauthn.get", pk["challenge"].(string))
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, data...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	if err != nil {
		k.t.Fatal(err)
	}
	return map[string]any{
		"id": wab64.EncodeToString(k.id), "rawId": wab64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    wab64.EncodeToString(cd),
			"authenticatorData": wab64.EncodeToString(data),
			"signature":         wab64.EncodeToString(sig),
			"userHandle":        wab64.EncodeToString(k.handle),
		},
		"clientExtensionResults": map[string]any{},
	}
}

// passkeySignin signs in with the passkey alone (POST /auth/passkey/begin
// and finish), answering the status given.
func passkeySignin(t *testing.T, c *client, k *softKey, status int) resp {
	t.Helper()
	begin := must(t, c.do("POST", "/api/v1/auth/passkey/begin", nil), 200)
	id, _ := begin.body["id"].(string)
	opts, _ := begin.body["options"].(map[string]any)
	return must(t, c.do("POST", "/api/v1/auth/passkey/finish?id="+id, k.get(opts)), status)
}
