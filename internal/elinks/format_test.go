package elinks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"golang.org/x/crypto/argon2"
)

// The link format's known answers (docs/encryption.md, "Public links (end
// to end)"), made here from the description with Go's own primitives and
// held equal to the Rust core's (crypt/core/src/link.rs, known_answers):
// two implementations that agree byte for byte. The server never runs
// this code; it only proves the format is what the page says.

const (
	knownKey         = "48f7e9d60fa4408a1a51ce860c70299c09baa7645969e6f198ce5d8e90b8b4e3"
	knownVerifier    = "d65fee9d5cab94d67f140b0695fe1cd524ed80749a14b0df1fcd68ed47b3bddc"
	knownKeyPassword = "f996c26301666eb390350cfd32d8d2ceca7025b49e2a94ee87862157cdb27a47"
	knownManifest    = "87ead1e6a0c8d332b384e8bb7d8da5c6a8f993c0ae64d17c89384d40ac3d0365"
	knownKeep        = "ff28c3b90755ca96c27074a6a6556c0ca242b5a3770a0cf10c4d52353f94208d"
)

func hkdfKey(t *testing.T, salt, ikm []byte, info string) []byte {
	t.Helper()
	k, err := hkdf.Key(sha256.New, ikm, salt, info, 32)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func seal(t *testing.T, key, nonce, aad, plain []byte) []byte {
	t.Helper()
	b, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		t.Fatal(err)
	}
	return g.Seal(nil, nonce, plain, aad)
}

func filled(n int, b byte) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

func TestFormatKnownAnswers(t *testing.T) {
	secret, salt, nonce := filled(32, 5), filled(16, 6), filled(12, 9)
	const token = "AbCdEfGhJkMnPqRsTuVwXy"
	manifest := []byte(`{"v":1,"dir":false,"name":"a.txt","entries":{"00112233445566778899aabbccddeeff":{"name":"a.txt","parent":"","dir":false,"key":"AAAA","size":1,"mime":"text/plain","mtime":1}}}`)

	key := hkdfKey(t, nil, secret, "hearth link key v1")
	proof := hkdfKey(t, nil, key, "hearth link access v1")
	verifier := sha256.Sum256(proof)
	stretched := argon2.IDKey([]byte("correct horse"), salt, 3, 65536, 1, 32)
	keyPw := hkdfKey(t, salt, append(append([]byte{}, secret...), stretched...), "hearth link key v1 password")

	mk := hkdfKey(t, nil, key, "hearth link manifest v1")
	sealed := append(append([]byte("HRTL\x01"), nonce...), seal(t, mk, nonce, append([]byte("hearth link manifest v1\x00"), token...), manifest)...)
	sealedSum := sha256.Sum256(sealed)

	fk := filled(32, 3)
	kk := hkdfKey(t, nil, fk, "hearth link keep v1")
	aad := append([]byte("hearth link keep v1\x0042\x00"), binary.BigEndian.AppendUint64(nil, 2)...)
	aad = append(append(aad, 0), token...)
	keep := append(append([]byte("HRTN\x01"), nonce...), seal(t, kk, nonce, aad, append(append([]byte{}, secret...), key...))...)
	keepSum := sha256.Sum256(keep)

	for _, c := range []struct{ name, got, want string }{
		{"key", hex.EncodeToString(key), knownKey},
		{"verifier", hex.EncodeToString(verifier[:]), knownVerifier},
		{"key with a password", hex.EncodeToString(keyPw), knownKeyPassword},
		{"sealed manifest", hex.EncodeToString(sealedSum[:]), knownManifest},
		{"keep", hex.EncodeToString(keepSum[:]), knownKeep},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", c.name, c.got, c.want)
		}
	}
	// What the server keeps checks the proof (Unlock) and only it.
	if len(verifier) != verifierLen || len(proof) != proofLen || len(keep) != keepLen {
		t.Fatal("lengths differ from the server's")
	}
}
