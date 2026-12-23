package webdav_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/sealstream"
)

// A WebDAV client has no keys: what it sends into an end-to-end folder is
// refused under a random name too, by PUT, by an upload in chunks and by
// the empty file a LOCK makes (files.ErrCryptNotSealed).
func TestEndToEndFolderRefusesPlainBytes(t *testing.T) {
	e := newEnv(t)
	u, s := e.user("dan")
	const top = "/remote.php/dav/files/dan"
	want(t, e.do("MKCOL", top+"/Vault", "dan", s, "", nil), 201)
	if _, err := e.app.Pool.Exec(context.Background(), `INSERT INTO crypt_folders (entry_id, mode, state)
		SELECT id, 'e2ee', 'on' FROM fs_entries WHERE storage_key = 'home:' || $1::bigint AND path = 'Vault'`, u.ID); err != nil {
		t.Fatal(err)
	}
	h, err := sealstream.NewHeader(20, [16]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	sealed := string(h.Raw) + strings.Repeat("x", 40)
	name := top + "/Vault/" + strings.Repeat("ab", 16)
	want(t, e.do("PUT", name, "dan", s, sealed, nil), 201)

	refused := func(what string, r resp) {
		t.Helper()
		if r.status != 409 {
			t.Fatalf("%s: %d %s", what, r.status, r.body)
		}
	}
	refused("PUT over it", e.do("PUT", name, "dan", s, "plain text from a client", nil))
	refused("PUT beside it", e.do("PUT", top+"/Vault/"+strings.Repeat("cd", 16), "dan", s, "plain text from a client", nil))
	refused("LOCK of a new name", e.do("LOCK", top+"/Vault/"+strings.Repeat("ef", 16), "dan", s,
		`<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockinfo>`, nil))
	const up = "/remote.php/dav/uploads/dan/plain-1"
	want(t, e.do("MKCOL", up, "dan", s, "", nil), 201)
	want(t, e.do("PUT", up+"/0000000000000000", "dan", s, "plain text from a client", nil), 201)
	refused("an upload in chunks", e.do("MOVE", up+"/.file", "dan", s, "", map[string]string{"Destination": e.base + name}))

	if r := want(t, e.do("GET", name, "dan", s, "", nil), 200); r.body != sealed {
		t.Fatalf("the file changed: %q", r.body)
	}
}
