package httpapi_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/files"
)

// testKeys is an end-to-end identity as a device would set one up: a
// public bundle of the server's shape (its X-Wing part random, which the
// server never reads) and the Ed25519 key that signs metadata.
type testKeys struct {
	public []byte
	sign   ed25519.PrivateKey
}

func newTestKeys(t *testing.T) testKeys {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xwing := make([]byte, 1216)
	_, _ = rand.Read(xwing)
	bundle := append(append([]byte("HRTP\x01"), xwing...), pub...)
	return testKeys{public: bundle, sign: priv}
}

// register stores the identity for the client's account.
func (k testKeys) register(t *testing.T, c *client) {
	t.Helper()
	must(t, c.do("POST", "/api/v1/crypt/identity", map[string]any{"public": k.public, "sealedPrivate": []byte("sealed"),
		"passWrap": []byte("pass"), "recoveryWrap": []byte("recovery")}), 201)
}

// envelope is a folder's metadata at counter, signed as the core signs it
// (internal/e2ee CheckEnvelope reads the same).
func (k testKeys) envelope(folder int64, counter int64) []byte {
	body, _ := json.Marshal(map[string]any{"folder": strconv.FormatInt(folder, 10), "counter": counter, "gen": 1})
	fp := sha256.Sum256(k.public)
	sig := ed25519.Sign(k.sign, append([]byte("hearth folder metadata v1\x00"), body...))
	env, _ := json.Marshal(map[string]any{"v": 1, "body": body, "signer": hex.EncodeToString(fp[:]), "sig": sig})
	return env
}

// TestE2EEPolicy: a group's "required" holds its members to end-to-end
// folders at the top of their files through every door (the web API,
// WebDAV, the sync API), while folders inside, other people, guests'
// and Hearth's own modules' folders are untouched; a folder made end to
// end is marked at birth and takes its owner's first metadata once;
// "default" refuses nothing; the strictest policy wins; Boot carries it
// with no statement; the admin sees how many plain folders were there
// before.
func TestE2EEPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	e.user("clerk", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	c := e.client()
	must(t, c.signin("nurse", pw), 200)
	clerk := e.client()
	must(t, clerk.signin("clerk", pw), 200)
	mkdir := func(c *client, path string, e2ee bool) resp {
		return c.do("POST", "/api/v1/files/folder", map[string]any{"path": path, "e2ee": e2ee})
	}
	// Made before any policy: plain, and stays so.
	must(t, mkdir(c, "/Before", false), 201)

	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "e2ee": "required"})
	if r := must(t, c.do("GET", "/api/v1/auth/me", nil), 200); r.body["e2ee"] != "required" {
		t.Fatalf("boot: %s", r.raw)
	}
	if r := mkdir(c, "/Plain", false); r.status != 403 || r.code() != "e2ee_required" {
		t.Fatalf("plain top folder under required: %d %s", r.status, r.raw)
	}
	// Every door: WebDAV and the sync API refuse it too.
	ap := must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "laptop"}), 200)
	dav := e.client()
	dav.origin, dav.basic = "", []string{"nurse", ap.body["secret"].(string)}
	if res, b := dav.raw("MKCOL", "/remote.php/dav/files/nurse/ByDAV", nil, nil); res.StatusCode != 403 {
		t.Fatalf("WebDAV MKCOL under required: %d %s", res.StatusCode, b)
	}
	d := connectDevice(t, e, c, "Laptop")
	root := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any)[0].(map[string]any)["root"].(string)
	if r := d.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "BySync"}); r.status != 403 || r.code() != "e2ee_required" {
		t.Fatalf("sync mkdir under required: %d %s", r.status, r.raw)
	}
	// Inside a folder that was there before: not a new top folder.
	must(t, mkdir(c, "/Before/Inside", false), 201)
	// Hearth's own folders (Notes, Photos) are made through Mkdir.
	if _, err := e.app.Files.Mkdir(ctx, files.User{ID: nurse.ID, Username: nurse.Username}, "/Module"); err != nil {
		t.Fatalf("a module's folder: %v", err)
	}
	// Someone the policy does not cover.
	must(t, mkdir(clerk, "/Plain", false), 201)

	// End to end at birth: marked before anyone can write a plain file.
	f := must(t, mkdir(c, "/Ward notes", true), 201)
	if cr, _ := must(t, c.do("GET", "/api/v1/crypt/folder?path="+q("/Ward notes"), nil), 200).body["crypt"].(map[string]any); cr["mode"] != "e2ee" || cr["own"] != true {
		t.Fatalf("not end to end at birth: %v", cr)
	}
	id := int64(f.body["id"].(float64))
	if r := c.put("/Ward notes/plain.txt", "plain"); r.status == 200 || r.status == 201 {
		t.Fatalf("a plain file in a folder end to end at birth: %d", r.status)
	}
	if r := c.do("GET", "/api/v1/crypt/metadata?path="+q("/Ward notes"), nil); r.status != 409 || r.code() != "crypt_unset" {
		t.Fatalf("metadata before the first: %d %s", r.status, r.raw)
	}
	keys := newTestKeys(t)
	keys.register(t, c)
	must(t, c.do("PUT", "/api/v1/crypt/folder", map[string]any{"path": "/Ward notes", "mode": "e2ee", "envelope": keys.envelope(id, 1)}), 200)
	if r := must(t, c.do("GET", "/api/v1/crypt/metadata?path="+q("/Ward notes"), nil), 200); r.body["counter"] != float64(1) {
		t.Fatalf("first metadata: %s", r.raw)
	}
	// Once only: a second first metadata changes nothing.
	must(t, c.do("PUT", "/api/v1/crypt/folder", map[string]any{"path": "/Ward notes", "mode": "e2ee", "envelope": keys.envelope(id, 1)}), 200)
	// Not inside another end-to-end folder, and not someone else's.
	must(t, mkdir(c, "/Ward notes/"+hex.EncodeToString(make([]byte, 16)), true), 409)

	// Default refuses nothing; required from everyone is stricter than
	// the group's default.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "e2ee": "default"})
	if r := must(t, c.do("GET", "/api/v1/auth/me", nil), 200); r.body["e2ee"] != "default" {
		t.Fatalf("boot: %s", r.raw)
	}
	must(t, mkdir(c, "/Plain", false), 201)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "e2ee": "required"})
	must(t, mkdir(c, "/Plain 2", false), 403)
	must(t, mkdir(clerk, "/Plain 2", false), 403)

	// The admin sees the plain folders made before: nurse's Before,
	// Module and Plain; clerk's Plain.
	pols := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200).body["policies"].([]any)
	plain := map[float64]float64{}
	for _, p := range pols {
		p := p.(map[string]any)
		plain[p["groupId"].(float64)], _ = p["plainFolders"].(float64)
	}
	if plain[0] != 4 || plain[float64(ward)] != 3 {
		t.Fatalf("plain folders: %v", plain)
	}
	// Not a policy that exists.
	must(t, admin.do("PUT", "/api/v1/admin/security/policies/0", map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "e2ee": "always"}), 422)

	// No policy: as before.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(ward), nil), 204)
	must(t, mkdir(c, "/Plain 2", false), 201)
	if r := must(t, c.do("GET", "/api/v1/auth/me", nil), 200); r.body["e2ee"] != nil {
		t.Fatalf("boot without a policy: %s", r.raw)
	}
}
