package httpapi_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"hearth/internal/sealstream"
)

// sealedHead is a sealed file's header (docs/encryption.md), for tests
// whose words must follow it readable, to be looked for.
const sealedHead = "HRTH\x01\x01\x14\x000123456789abcdef"

// The sync API's and the web's writes into an end-to-end folder: plain
// bytes are 409 crypt_not_sealed (docs/sync-api.md 15.2), sealed ones
// stored as sent.
func TestEndToEndFolderRefusesPlainBytes(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	f := must(t, c.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Vault"}), 201)
	id := int64(f.body["id"].(float64))
	if _, err := e.app.Pool.Exec(context.Background(), `INSERT INTO crypt_folders (entry_id, mode, state) VALUES ($1, 'e2ee', 'on')`, id); err != nil {
		t.Fatal(err)
	}
	h, err := sealstream.NewHeader(20, [16]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	sealed := append(append([]byte(nil), h.Raw...), bytes.Repeat([]byte{7}, 40)...)
	plain := []byte("plain text from a program without the keys")
	d := connectDevice(t, e, c, "Desktop")
	name := strings.Repeat("ab", 16)
	refused := func(what string, r resp) {
		t.Helper()
		if r.status != 409 || r.code() != "crypt_not_sealed" {
			t.Fatalf("%s: %d %s", what, r.status, r.raw)
		}
	}
	made := entryOfResp(t, must(t, d.create(itoa(id), name, sealed), 201))
	refused("sync create", d.create(itoa(id), strings.Repeat("cd", 16), plain))
	refused("sync replace", d.replace(made.id, made.etag, plain, 1_700_000_000_000_000))
	for i, res := range results(t, must(t, d.batchUp(batchBody(batchReplace(made.id, made.etag, plain), batchCreate(itoa(id), strings.Repeat("ef", 16), plain))), 200)) {
		if res["status"] != float64(409) || res["code"] != "crypt_not_sealed" {
			t.Fatalf("batch item %d: %v", i, res)
		}
	}
	if r := c.put("/Vault/"+name, string(plain)); r.status != 409 || !bytes.Contains(r.raw, []byte(`"crypt_not_sealed"`)) {
		t.Fatalf("web PUT: %d %s", r.status, r.raw)
	}
}
