package httpapi_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The device's side of an end-to-end link as the server sees it: random
// bytes in the shapes the core makes (docs/encryption.md, "Public links
// (end to end)"). The server never opens any of them, so random bytes
// behind the right magic are what a real link looks like to it.
type testLink struct {
	token    string
	proof    []byte
	manifest []byte
	keep     []byte
	salt     []byte
}

func newTestLink(t *testing.T, password bool) testLink {
	t.Helper()
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	b := make([]byte, 22)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	l := testLink{token: string(b), proof: random(32), manifest: append([]byte("HRTL\x01"), random(300)...), keep: append([]byte("HRTN\x01"), random(92)...)}
	if password {
		l.salt = random(16)
	}
	return l
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func (l testLink) body(path string, gen int64, extra map[string]any) map[string]any {
	v := sha256.Sum256(l.proof)
	m := map[string]any{"path": path, "token": l.token, "gen": gen, "verifier": v[:], "manifest": l.manifest, "keep": l.keep, "download": true}
	if l.salt != nil {
		m["salt"] = l.salt
	}
	for k, x := range extra {
		m[k] = x
	}
	return m
}

// envelopeGen is a folder's metadata at counter and generation, signed as
// the core signs it.
func (k testKeys) envelopeGen(folder, counter, gen int64) []byte {
	body, _ := json.Marshal(map[string]any{"folder": strconv.FormatInt(folder, 10), "counter": counter, "gen": gen})
	fp := sha256.Sum256(k.public)
	sig := ed25519.Sign(k.sign, append([]byte("hearth folder metadata v1\x00"), body...))
	env, _ := json.Marshal(map[string]any{"v": 1, "body": body, "signer": hex.EncodeToString(fp[:]), "sig": sig})
	return env
}

// TestE2EELinks: a member makes a link of a file and of a folder inside
// an end-to-end folder; the server keeps exactly the sealed bytes it was
// given and hands them only to the right proof, with the ladder behind a
// password; the bytes come in ranges, below the linked item only; the
// link's page and API send no Referer and load nothing from elsewhere;
// revoking, an end, a new folder generation and the organisation's
// policy each stop a link.
func TestE2EELinks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	e.user("ann", false, "user")
	e.user("bob", false, "user")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	bob := e.client()
	must(t, bob.signin("bob", pw), 200)
	keys := newTestKeys(t)
	keys.register(t, c)

	// An end-to-end folder with a file and a subfolder with a file.
	f := must(t, c.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Vault", "e2ee": true}), 201)
	folder := int64(f.body["id"].(float64))
	must(t, c.do("PUT", "/api/v1/crypt/folder", map[string]any{"path": "/Vault", "mode": "e2ee", "envelope": keys.envelope(folder, 1)}), 200)
	name := func() string { return hex.EncodeToString(random(16)) }
	file, sub, inner := name(), name(), name()
	sealedFile := append([]byte("HRTH\x01\x01\x14\x00"), random(4000)...)
	if r := c.put("/Vault/"+file, string(sealedFile)); r.status != 201 && r.status != 200 {
		t.Fatalf("upload: %d %s", r.status, r.raw)
	}
	must(t, c.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Vault/" + sub}), 201)
	innerBytes := append([]byte("HRTH\x01\x01\x14\x00"), random(100)...)
	c.put("/Vault/"+sub+"/"+inner, string(innerBytes))
	if r := c.put("/Plain.txt", "plain"); r.status >= 300 {
		t.Fatalf("plain upload: %d", r.status)
	}

	// Making: only inside an end-to-end folder, only by someone who
	// reaches the item, only at the folder's generation, only sealed
	// shapes.
	fl := newTestLink(t, false)
	if r := c.do("POST", "/api/v1/crypt/links", fl.body("/Plain.txt", 1, nil)); r.status != 422 || r.code() != "elink_not_e2ee" {
		t.Fatalf("a link outside an end-to-end folder: %d %s", r.status, r.raw)
	}
	if r := bob.do("POST", "/api/v1/crypt/links", fl.body("/Vault/"+file, 1, nil)); r.status != 404 {
		t.Fatalf("a link by someone who cannot see the item: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/api/v1/crypt/links", fl.body("/Vault/"+file, 2, nil)); r.status != 409 || r.code() != "elink_stale" {
		t.Fatalf("a link at another generation: %d %s", r.status, r.raw)
	}
	plain := fl.body("/Vault/"+file, 1, map[string]any{"manifest": []byte(`{"v":1,"entries":{}}`)})
	if r := c.do("POST", "/api/v1/crypt/links", plain); r.status != 422 || r.code() != "elink_invalid" {
		t.Fatalf("an unsealed manifest: %d %s", r.status, r.raw)
	}
	made := must(t, c.do("POST", "/api/v1/crypt/links", fl.body("/Vault/"+file, 1, nil)), 200)
	if made.body["hasPassword"] != false || made.body["dir"] != false || made.body["mine"] != true {
		t.Fatalf("made: %s", made.raw)
	}
	// The same token twice is refused, never a second row.
	must(t, c.do("POST", "/api/v1/crypt/links", fl.body("/Vault/"+file, 1, nil)), 409)

	// Stored: exactly the sealed bytes and the verifier, never the proof.
	var manifest, keep, verifier []byte
	if err := e.app.Pool.QueryRow(ctx, `SELECT manifest, keep, verifier FROM e2ee_links WHERE token = $1`, fl.token).Scan(&manifest, &keep, &verifier); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(fl.proof)
	if !bytes.Equal(manifest, fl.manifest) || !bytes.Equal(keep, fl.keep) || !bytes.Equal(verifier, want[:]) {
		t.Fatal("the server changed what it was given")
	}
	var found int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM e2ee_links WHERE position($1::bytea IN manifest || keep || verifier) > 0`, fl.proof).Scan(&found); err != nil || found != 0 {
		t.Fatalf("the proof is stored: %d %v", found, err)
	}
	// Members see the link with the folder's metadata (its keep, to seal
	// its manifest again), and in the list.
	md := must(t, c.do("GET", "/api/v1/crypt/metadata?path="+q("/Vault"), nil), 200)
	if ls, _ := md.body["links"].([]any); len(ls) != 1 || ls[0].(map[string]any)["name"] != file || ls[0].(map[string]any)["keep"] != base64.StdEncoding.EncodeToString(fl.keep) {
		t.Fatalf("metadata's links: %s", md.raw)
	}
	if ls := must(t, c.do("GET", "/api/v1/crypt/links?path="+q("/Vault"), nil), 200).body["links"].([]any); len(ls) != 1 {
		t.Fatalf("links: %v", ls)
	}

	// A visitor: the facts, nothing sealed or secret in them.
	v := e.client()
	info := must(t, v.do("GET", "/api/v1/elink/"+fl.token, nil), 200)
	if info.body["hasPassword"] != false || info.body["download"] != true || info.body["manifest"] != nil || info.body["verifier"] != nil {
		t.Fatalf("info: %s", info.raw)
	}
	// Bytes before the unlock: refused.
	if res, _ := v.raw("GET", "/api/v1/elink/"+fl.token+"/content", nil, nil); res.StatusCode != 401 {
		t.Fatalf("bytes without the unlock: %d", res.StatusCode)
	}
	if r := v.do("POST", "/api/v1/elink/"+fl.token+"/unlock", map[string]any{"proof": random(32)}); r.status != 403 || r.code() != "wrong_password" {
		t.Fatalf("a wrong proof: %d %s", r.status, r.raw)
	}
	u := must(t, v.do("POST", "/api/v1/elink/"+fl.token+"/unlock", map[string]any{"proof": fl.proof}), 200)
	if got, _ := base64.StdEncoding.DecodeString(u.body["manifest"].(string)); !bytes.Equal(got, fl.manifest) {
		t.Fatalf("unlock's manifest: %s", u.raw)
	}
	if ck := u.header.Get("Set-Cookie"); !strings.Contains(ck, "Path=/api/v1/elink/"+fl.token) || !strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "SameSite=Strict") {
		t.Fatalf("cookie: %s", ck)
	}
	res, b := v.raw("GET", "/api/v1/elink/"+fl.token+"/content", nil, nil)
	if res.StatusCode != 200 || !bytes.Equal(b, sealedFile) || res.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("content: %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	res, b = v.raw("GET", "/api/v1/elink/"+fl.token+"/content", nil, map[string]string{"Range": "bytes=100-199"})
	if res.StatusCode != 206 || !bytes.Equal(b, sealedFile[100:200]) || res.Header.Get("Content-Range") != "bytes 100-199/"+strconv.Itoa(len(sealedFile)) {
		t.Fatalf("a range: %d %s", res.StatusCode, res.Header.Get("Content-Range"))
	}
	// Only the unlock reads the sealed manifest, which may be large: the
	// rest works where a statement that asks for it fails.
	rename := func(from, to string) {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, "ALTER TABLE e2ee_links RENAME COLUMN "+from+" TO "+to); err != nil {
			t.Fatal(err)
		}
	}
	rename("manifest", "manifest_away")
	must(t, v.do("GET", "/api/v1/elink/"+fl.token, nil), 200)
	if res, _ := v.raw("GET", "/api/v1/elink/"+fl.token+"/content", nil, map[string]string{"Range": "bytes=0-9"}); res.StatusCode != 206 {
		t.Fatalf("a range asked for the manifest: %d", res.StatusCode)
	}
	must(t, c.do("GET", "/api/v1/crypt/links?path="+q("/Vault"), nil), 200)
	rename("manifest_away", "manifest")
	// A file's link has no path below it.
	if res, _ := v.raw("GET", "/api/v1/elink/"+fl.token+"/content?path="+sub, nil, nil); res.StatusCode != 422 {
		t.Fatalf("a path below a file's link: %d", res.StatusCode)
	}
	// Another link's cookie opens nothing here.
	if res, _ := e.client().raw("GET", "/api/v1/elink/"+fl.token+"/content", nil, map[string]string{"Cookie": "hearth_elink_" + fl.token + "=" + strings.Repeat("0", 64)}); res.StatusCode != 401 {
		t.Fatalf("a made-up cookie: %d", res.StatusCode)
	}

	// The link's page: its facts in the boot, its own policy, no Referer.
	res, b = v.raw("GET", "/e/"+fl.token, nil, nil)
	if res.StatusCode != 200 || !bytes.Contains(b, []byte(`"elink":{"info":`)) {
		t.Fatalf("page: %d %s", res.StatusCode, b)
	}
	for _, h := range []http.Header{res.Header, u.header} {
		csp := h.Get("Content-Security-Policy")
		if h.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(csp, "connect-src 'self';") || strings.Contains(csp, "https:") || !strings.Contains(csp, "frame-src 'none'") {
			t.Fatalf("headers: %q %q", h.Get("Referrer-Policy"), csp)
		}
	}
	// A page of the app keeps its own.
	if res, _ := v.raw("GET", "/", nil, nil); res.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("the app's Referrer-Policy: %q", res.Header.Get("Referrer-Policy"))
	}

	// A folder's link with a password: the bytes below it by server
	// names only, never above it or by other names.
	dl := newTestLink(t, true)
	must(t, c.do("POST", "/api/v1/crypt/links", dl.body("/Vault/"+sub, 1, map[string]any{"download": false})), 200)
	dinfo := must(t, v.do("GET", "/api/v1/elink/"+dl.token, nil), 200)
	if dinfo.body["hasPassword"] != true || dinfo.body["salt"] != base64.StdEncoding.EncodeToString(dl.salt) || dinfo.body["download"] != false {
		t.Fatalf("folder link info: %s", dinfo.raw)
	}
	// Wrong proofs (a wrong password) are counted: the ladder closes.
	var closed bool
	for i := 0; i < 6 && !closed; i++ {
		r := v.do("POST", "/api/v1/elink/"+dl.token+"/unlock", map[string]any{"proof": random(32)})
		closed = r.status == 429
		if !closed && r.status != 403 {
			t.Fatalf("wrong password %d: %d %s", i, r.status, r.raw)
		}
	}
	if !closed {
		t.Fatal("wrong passwords are not counted")
	}
	if r := v.do("POST", "/api/v1/elink/"+dl.token+"/unlock", map[string]any{"proof": dl.proof}); r.status != 429 {
		t.Fatalf("the right proof while the ladder waits: %d", r.status)
	}
	// The wait over (its keys gone; the sessions stay).
	waits, err := e.app.KV.Do(ctx, e.app.KV.B().Keys().Pattern("*tries*").Build()).AsStrSlice()
	if err != nil || len(waits) == 0 {
		t.Fatalf("the ladder's keys: %v %v", waits, err)
	}
	if err := e.app.KV.Do(ctx, e.app.KV.B().Del().Key(waits...).Build()).Error(); err != nil {
		t.Fatal(err)
	}
	must(t, v.do("POST", "/api/v1/elink/"+dl.token+"/unlock", map[string]any{"proof": dl.proof}), 200)
	if res, b := v.raw("GET", "/api/v1/elink/"+dl.token+"/content?path="+inner, nil, nil); res.StatusCode != 200 || !bytes.Equal(b, innerBytes) {
		t.Fatalf("a file below the folder's link: %d", res.StatusCode)
	}
	for _, p := range []string{"", "..", "../" + file, file, "x/" + inner, strings.ToUpper(inner)} {
		if res, _ := v.raw("GET", "/api/v1/elink/"+dl.token+"/content?path="+q(p), nil, nil); res.StatusCode == 200 {
			t.Fatalf("%q read through the folder's link", p)
		}
	}

	// Options and revoking: the maker or the folder's owner, nobody else.
	id := itoa(int64(made.body["id"].(float64)))
	must(t, bob.do("DELETE", "/api/v1/crypt/links/"+id, nil), 404)
	soon := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	if r := must(t, c.do("PATCH", "/api/v1/crypt/links/"+id, map[string]any{"download": false, "expiresAt": soon}), 200); r.body["download"] != false || r.body["expiresAt"] == nil {
		t.Fatalf("options: %s", r.raw)
	}
	must(t, c.do("DELETE", "/api/v1/crypt/links/"+id, nil), 204)
	for _, p := range []string{"", "/content"} {
		if r := v.do("GET", "/api/v1/elink/"+fl.token+p, nil); r.status != 404 {
			t.Fatalf("revoked link%s: %d", p, r.status)
		}
	}
	if res, b := v.raw("GET", "/e/"+fl.token, nil, nil); !bytes.Contains(b, []byte(`"error":"link_not_found"`)) {
		t.Fatalf("revoked link's page: %d %s", res.StatusCode, b)
	}

	// An end: a link past it is gone, alike.
	el := newTestLink(t, false)
	must(t, c.do("POST", "/api/v1/crypt/links", el.body("/Vault/"+file, 1, map[string]any{"expiresAt": soon})), 200)
	if r := c.do("POST", "/api/v1/crypt/links", newTestLink(t, false).body("/Vault/"+file, 1, map[string]any{"expiresAt": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)})); r.status != 422 {
		t.Fatalf("a link ending in the past: %d", r.status)
	}
	must(t, v.do("GET", "/api/v1/elink/"+el.token, nil), 200)
	if _, err := e.app.Pool.Exec(ctx, `UPDATE e2ee_links SET expires_at = now() - interval '1 second' WHERE token = $1`, el.token); err != nil {
		t.Fatal(err)
	}
	must(t, v.do("GET", "/api/v1/elink/"+el.token, nil), 404)
	must(t, v.do("POST", "/api/v1/elink/"+el.token+"/unlock", map[string]any{"proof": el.proof}), 404)

	// The organisation's policy, at making and at every opening.
	pl := newTestLink(t, false)
	must(t, c.do("POST", "/api/v1/crypt/links", pl.body("/Vault/"+file, 1, nil)), 200)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "linkPassword": true, "linkDays": 7})
	if r := c.do("POST", "/api/v1/crypt/links", newTestLink(t, false).body("/Vault/"+file, 1, nil)); r.status != 422 || r.code() != "link_password_required" {
		t.Fatalf("a link without a password under the policy: %d %s", r.status, r.raw)
	}
	must(t, v.do("GET", "/api/v1/elink/"+pl.token, nil), 404)
	ok := must(t, c.do("POST", "/api/v1/crypt/links", newTestLink(t, true).body("/Vault/"+file, 1, nil)), 200)
	end, _ := time.Parse(time.RFC3339, ok.body["expiresAt"].(string))
	if d := time.Until(end); d < 6*24*time.Hour || d > 7*24*time.Hour+time.Minute {
		t.Fatalf("end at the policy's limit: %s", ok.raw)
	}
	pols := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200).body["policies"].([]any)
	// Stopped: pl (no password) and dl (no end within 7 days); el has
	// ended already and the one just made meets the policy.
	if p := pols[0].(map[string]any); p["linksStopped"] != float64(2) {
		t.Fatalf("links stopped: %v", p["linksStopped"])
	}
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noLinks": true})
	if r := c.do("POST", "/api/v1/crypt/links", newTestLink(t, true).body("/Vault/"+file, 1, nil)); r.status != 403 || r.code() != "links_off" {
		t.Fatalf("a link under no links: %d %s", r.status, r.raw)
	}
	must(t, v.do("GET", "/api/v1/elink/"+dl.token, nil), 404)
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	must(t, v.do("GET", "/api/v1/elink/"+pl.token, nil), 200)

	// A new folder generation (someone removed) ends every older link in
	// the statement that stores it; a stale device cannot write a
	// manifest to one.
	must(t, c.do("PUT", "/api/v1/crypt/metadata", map[string]any{"path": "/Vault", "counter": 2, "envelope": keys.envelopeGen(folder, 2, 1)}), 200)
	must(t, v.do("GET", "/api/v1/elink/"+pl.token, nil), 200)
	must(t, c.do("PUT", "/api/v1/crypt/links/"+itoa(int64(ok.body["id"].(float64)))+"/manifest", map[string]any{"path": "/Vault", "manifest": append([]byte("HRTL\x01"), random(64)...)}), 204)
	must(t, c.do("PUT", "/api/v1/crypt/metadata", map[string]any{"path": "/Vault", "counter": 3, "envelope": keys.envelopeGen(folder, 3, 2)}), 200)
	for _, tok := range []string{pl.token, dl.token, ok.body["token"].(string)} {
		must(t, v.do("GET", "/api/v1/elink/"+tok, nil), 404)
	}
	var left int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM e2ee_links WHERE folder_id = $1`, folder).Scan(&left); err != nil || left != 0 {
		t.Fatalf("links after a new generation: %d %v", left, err)
	}
	// Deleting the item takes its links with it (after a new one at gen 2).
	nl := newTestLink(t, false)
	must(t, c.do("POST", "/api/v1/crypt/links", nl.body("/Vault/"+file, 2, nil)), 200)
	must(t, c.do("DELETE", "/api/v1/files?path="+q("/Vault/"+file), nil), 204)
	if r := v.do("POST", "/api/v1/elink/"+nl.token+"/unlock", map[string]any{"proof": nl.proof}); r.status != 404 {
		t.Fatalf("a link of a deleted file: %d %s", r.status, r.raw)
	}
}

// TestE2EELinkMadeWhileTheKeyChanges: a link made at the moment the folder
// gets a new key never outlives the old one, whichever is stored first.
func TestE2EELinkMadeWhileTheKeyChanges(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	keys := newTestKeys(t)
	keys.register(t, c)
	f := must(t, c.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Vault", "e2ee": true}), 201)
	folder := int64(f.body["id"].(float64))
	must(t, c.do("PUT", "/api/v1/crypt/folder", map[string]any{"path": "/Vault", "mode": "e2ee", "envelope": keys.envelope(folder, 1)}), 200)

	// while runs do beside an open transaction that has made change, until
	// do waits for it (or has gone past it), then commits.
	while := func(change string, args []any, do func() int) int {
		t.Helper()
		tx, err := e.app.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(ctx, "SELECT 1 FROM crypt_metadata WHERE entry_id = $1 FOR UPDATE", folder); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, change, args...); err != nil {
			t.Fatal(err)
		}
		done := make(chan int, 1)
		go func() { done <- do() }()
		for {
			select {
			case st := <-done:
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				return st
			case <-time.After(20 * time.Millisecond):
			}
			if e.dbCount(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%crypt_metadata%'`) > 0 {
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				return <-done
			}
		}
	}

	// The new key first: the link is refused.
	late := newTestLink(t, false)
	if st := while("UPDATE crypt_metadata SET counter = 2, envelope = $2 WHERE entry_id = $1", []any{folder, keys.envelopeGen(folder, 2, 2)},
		func() int { return c.do("POST", "/api/v1/crypt/links", late.body("/Vault", 1, nil)).status }); st != 409 {
		t.Errorf("a link of the old key: %d", st)
	}
	// The link first: the new key ends it.
	early := newTestLink(t, false)
	if st := while(`INSERT INTO e2ee_links (token, folder_id, entry_id, gen, is_dir, verifier, manifest, keep, download, created_by)
		SELECT $2, $1, $1, 2, true, sha256('x'), 'm', 'k', true, id FROM users WHERE username = 'ann'`, []any{folder, early.token},
		func() int {
			return c.do("PUT", "/api/v1/crypt/metadata", map[string]any{"path": "/Vault", "counter": 3, "envelope": keys.envelopeGen(folder, 3, 3)}).status
		}); st != 200 {
		t.Errorf("the new key: %d", st)
	}
	if n := e.dbCount("SELECT count(*) FROM e2ee_links WHERE folder_id = $1", folder); n != 0 {
		t.Errorf("%d links outlived their key", n)
	}
}
