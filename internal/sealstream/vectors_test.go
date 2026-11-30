package sealstream

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"testing"
)

// The Rust core writes crypt/vectors/stream.json; the Go implementation
// must produce the very same bytes from the same inputs, and open them.
func TestRustVectors(t *testing.T) {
	raw, err := os.ReadFile("../../crypt/vectors/stream.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []struct {
			Name         string `json:"name"`
			Exp          uint8  `json:"exp"`
			FileKey      string `json:"fileKey"`
			PayloadKey   string `json:"payloadKey"`
			Salt         string `json:"salt"`
			PlaintextLen int    `json:"plaintextLen"`
			SealedHex    string `json:"sealedHex"`
			SealedLen    int    `json:"sealedLen"`
			SealedSha256 string `json:"sealedSha256"`
			Keyed        *struct {
				KeyID     string `json:"keyId"`
				OwnerKey  string `json:"ownerKey"`
				WrapNonce string `json:"wrapNonce"`
			} `json:"keyed"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Vectors) == 0 {
		t.Fatal("no vectors")
	}
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, v := range file.Vectors {
		plain := make([]byte, v.PlaintextLen)
		for i := range plain {
			plain[i] = byte(i % 251)
		}
		var salt [16]byte
		copy(salt[:], unhex(v.Salt))
		fk := unhex(v.FileKey)
		var h *Header
		if v.Keyed != nil {
			var id [KeyIDLen]byte
			var nonce [12]byte
			copy(id[:], unhex(v.Keyed.KeyID))
			copy(nonce[:], unhex(v.Keyed.WrapNonce))
			h, err = NewKeyedHeader(v.Exp, salt, id, unhex(v.Keyed.OwnerKey), fk, nonce)
		} else {
			h, err = NewHeader(v.Exp, salt)
		}
		if err != nil {
			t.Fatal(v.Name, err)
		}
		if pk, _ := h.PayloadKey(fk); hex.EncodeToString(pk) != v.PayloadKey {
			t.Fatalf("%s: payload key differs", v.Name)
		}
		r, _ := Encrypt(bytes.NewReader(plain), h, fk)
		sealed, _ := io.ReadAll(r)
		sum := sha256.Sum256(sealed)
		if len(sealed) != v.SealedLen || hex.EncodeToString(sum[:]) != v.SealedSha256 {
			t.Fatalf("%s: Go's sealed bytes differ from the Rust core's", v.Name)
		}
		if v.SealedHex != "" && len(v.SealedHex) <= 2*len(sealed) && hex.EncodeToString(sealed)[:len(v.SealedHex)] != v.SealedHex {
			t.Fatalf("%s: sealed prefix differs", v.Name)
		}
		key := fk
		if v.Keyed != nil {
			ph, _ := ParseHeader(sealed)
			if key, err = ph.Unwrap(unhex(v.Keyed.OwnerKey)); err != nil {
				t.Fatalf("%s: key block: %v", v.Name, err)
			}
		}
		got, err := open(sealed, key)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("%s: open: %v", v.Name, err)
		}
	}
}
