package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/net/webdav"

	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/storage/external"
)

func TestExternalMounts(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "media")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "song.txt"), []byte("la la"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) { c.Files.LocalRoots = []string{root} })
	e.user("admin", true, "user")
	mem := e.user("mem", false, "user")
	a, m := e.client(), e.client()
	must(t, a.signin("admin", pw), 200)
	must(t, m.signin("mem", pw), 200)

	// Members are not offered server folders, and cannot sneak one in.
	kinds := must(t, m.do("GET", "/api/v1/me/mounts/kinds", nil), 200)
	if strings.Contains(string(kinds.raw), `"name":"local"`) {
		t.Fatal("server folders offered to a member")
	}
	must(t, m.do("POST", "/api/v1/me/mounts", map[string]any{"name": "Root", "kind": "local", "params": map[string]string{"path": "/"}}), 403)
	// Admins only inside the allowed roots.
	must(t, a.do("POST", "/api/v1/admin/mounts", map[string]any{"name": "Etc", "kind": "local", "params": map[string]string{"path": "/etc"}}), 422)
	r := must(t, a.do("POST", "/api/v1/admin/mounts", map[string]any{"name": "Media", "kind": "local", "readOnly": true,
		"params": map[string]string{"path": shared}}), 201)
	id := itoa(int64(r.body["id"].(float64)))
	if st := must(t, a.do("POST", "/api/v1/admin/mounts/"+id+"/check", nil), 200); st.body["status"] != "ok" {
		t.Fatalf("check: %s", st.raw)
	}

	ctx := context.Background()
	u := files.User{ID: mem.ID, Username: "mem"}
	_, list, err := e.app.Files.List(ctx, u, "/")
	if err != nil || len(list) != 1 || list[0].Name != "Media" || list[0].Mount != files.MountExternal {
		t.Fatalf("member's root: %+v %v", list, err)
	}
	rd, _, err := e.app.Files.Read(ctx, u, "/Media/song.txt", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	rd.Close()
	if _, _, err := e.app.Files.Write(ctx, u, "/Media/new.txt", strings.NewReader("x"), 1, files.WriteOptions{}); !errors.Is(err, files.ErrForbidden) {
		t.Fatalf("wrote into a read-only mount: %v", err)
	}

	// A personal cloud drive: secrets kept and never returned; the consent
	// address goes to the provider with our callback.
	p := must(t, m.do("POST", "/api/v1/me/mounts", map[string]any{"name": "Drive", "kind": "dropbox",
		"params": map[string]string{"client_id": "abc"}, "secret": map[string]string{"client_secret": "very-secret-value"}}), 201)
	if strings.Contains(string(p.raw), "very-secret-value") || !strings.Contains(string(p.raw), `"client_secret"`) {
		t.Fatalf("secret handling: %s", p.raw)
	}
	pid := itoa(int64(p.body["id"].(float64)))
	c := must(t, m.do("POST", "/api/v1/me/mounts/"+pid+"/connect", nil), 200)
	if u := c.body["url"].(string); !strings.HasPrefix(u, "https://www.dropbox.com/") || !strings.Contains(u, "mounts%2Foauth%2Fcallback") {
		t.Fatalf("consent address: %s", u)
	}
	// Someone else's mount does not exist for them.
	must(t, a.do("DELETE", "/api/v1/admin/mounts/"+pid, nil), 404)
	must(t, m.do("DELETE", "/api/v1/me/mounts/"+pid, nil), 204)
	must(t, a.do("DELETE", "/api/v1/admin/mounts/"+id, nil), 204)
	if _, err := e.app.Files.Stat(ctx, u, "/Media"); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("removed mount still shown: %v", err)
	}
	log := must(t, a.do("GET", "/api/v1/admin/audit?limit=200", nil), 200)
	if strings.Contains(string(log.raw), "very-secret-value") || !strings.Contains(string(log.raw), "mount_created") {
		t.Fatal("audit log wrong")
	}
}

// davStub is a WebDAV server with one empty folder, counting what
// reaches it.
func davStub(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/</d:href><d:propstat>` +
			`<d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// TestOwnMountsReachOnlyTheInternet: a member's own mount naming an
// address inside the server's network (here: this machine) is never
// connected to, by the check or by Files, and the check says why. The
// same address mounted by an admin works: storage on the local network
// is the admins' to mount.
func TestOwnMountsReachOnlyTheInternet(t *testing.T) {
	e := newEnv(t)
	e.user("admin", true, "user")
	mem := e.user("mem", false, "user")
	a, m := e.client(), e.client()
	must(t, a.signin("admin", pw), 200)
	must(t, m.signin("mem", pw), 200)
	dav, hits := davStub(t)
	in := map[string]any{"name": "Inside", "kind": "webdav", "params": map[string]string{"url": dav.URL}}

	own := must(t, m.do("POST", "/api/v1/me/mounts", in), 201)
	id := itoa(int64(own.body["id"].(float64)))
	if st := must(t, m.do("POST", "/api/v1/me/mounts/"+id+"/check", nil), 200); st.body["status"] != external.NotOnInternet {
		t.Fatalf("a member's mount of a local address: %s", st.raw)
	}
	u := files.User{ID: mem.ID, Username: "mem"}
	// Files opens the mount by itself (the opener reads whose it is):
	// whatever it answers for a mount that cannot be reached, nothing
	// arrives at the address.
	_, _, _ = e.app.Files.List(context.Background(), u, "/Inside")
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requests reached the local address through a member's mount", n)
	}
	must(t, m.do("DELETE", "/api/v1/me/mounts/"+id, nil), 204)

	all := must(t, a.do("POST", "/api/v1/admin/mounts", in), 201)
	aid := itoa(int64(all.body["id"].(float64)))
	if st := must(t, a.do("POST", "/api/v1/admin/mounts/"+aid+"/check", nil), 200); st.body["status"] != "ok" {
		t.Fatalf("an admin's mount of a local address: %s", st.raw)
	}
	if _, _, err := e.app.Files.List(context.Background(), u, "/Inside"); err != nil || hits.Load() == 0 {
		t.Fatalf("the admin's mount, as a member: %v (%d requests)", err, hits.Load())
	}
}

// TestGuestsMakeNoMounts: external storage is a member's. A guest's
// browser, freshly signed in, can neither make a mount nor change,
// connect or remove one.
func TestGuestsMakeNoMounts(t *testing.T) {
	e := newEnv(t)
	e.user("gus", false, "guest")
	g := e.client()
	must(t, g.signin("gus", pw), 200)
	in := map[string]any{"name": "Mine", "kind": "webdav", "params": map[string]string{"url": "https://dav.example.com/"}}
	must(t, g.do("POST", "/api/v1/me/mounts", in), 403)
	must(t, g.do("PUT", "/api/v1/me/mounts/1", in), 403)
	must(t, g.do("POST", "/api/v1/me/mounts/1/connect", nil), 403)
	must(t, g.do("POST", "/api/v1/me/mounts/1/check", nil), 403)
	must(t, g.do("DELETE", "/api/v1/me/mounts/1", nil), 403)
	must(t, g.do("GET", "/api/v1/me/mounts", nil), 403)
}

// TestMountOAuthCallbackEscapesTheError: the provider's error text goes
// into the page's address as one escaped value. Unescaped, a link could
// carry parameters of its own into it ("&connected=...") or a fragment.
func TestMountOAuthCallbackEscapesTheError(t *testing.T) {
	e := newEnv(t)
	e.user("mem", false, "user")
	m := e.client()
	must(t, m.signin("mem", pw), 200)
	m.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	const text = "access_denied&connected=Forged Name#top"
	r := must(t, m.do("GET", "/api/v1/mounts/oauth/callback?error="+url.QueryEscape(text), nil), 302)
	want := "/settings/storage?error=" + url.QueryEscape(text)
	if got := r.header.Get("Location"); got != want {
		t.Fatalf("Location %q, want %q", got, want)
	}
}

// TestUnlistedStays: a folder of outside storage that holds something
// Files does not show (here a name that is none for Hearth; on Google
// Drive a document) is not deleted by a device, through the sync API or
// WebDAV. A person's own Delete takes it, and the answer says so.
func TestUnlistedStays(t *testing.T) {
	e := newEnv(t)
	e.user("admin", true, "user")
	a := e.client()
	must(t, a.signin("admin", pw), 200)
	ctx := context.Background()
	far := webdav.NewMemFS()
	put := func(p string) {
		t.Helper()
		f, err := far.OpenFile(ctx, p, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte("x"))
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"/Trip", "/Plain"} {
		if err := far.Mkdir(ctx, d, 0o700); err != nil {
			t.Fatal(err)
		}
		put(d + "/ticket.txt")
	}
	put(`/Trip/hid\den.txt`)
	srv := httptest.NewServer(&webdav.Handler{FileSystem: far, LockSystem: webdav.NewMemLS()})
	t.Cleanup(srv.Close)
	must(t, a.do("POST", "/api/v1/admin/mounts", map[string]any{"name": "Far", "kind": "webdav", "params": map[string]string{"url": srv.URL}}), 201)

	dev := connectDevice(t, e, a, "Laptop")
	mount := ""
	for _, x := range must(t, dev.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any) {
		if m := x.(map[string]any); m["kind"] == "external" {
			mount = m["id"].(string)
		}
	}
	if mount == "" {
		t.Fatal("the mount is not listed")
	}
	u, err := e.app.Users.ByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	fu := files.User{ID: u.ID, Username: "admin"}
	ids := map[string]string{}
	for _, d := range []string{"/Far", "/Far/Trip", "/Far/Plain"} {
		n, _, err := e.app.Files.List(ctx, fu, d)
		if err != nil {
			t.Fatal(err)
		}
		ids[d] = itoa(n.ID)
	}
	cursor := must(t, dev.do("GET", "/api/v1/sync/tree?mount="+url.QueryEscape(mount), nil), 200).body["cursor"].(string)
	since := map[string]string{"X-Hearth-If-Unchanged-Since": cursor}
	if r := dev.raw("DELETE", "/api/v1/sync/files/"+ids["/Far/Trip"], nil, since); r.status != 403 || r.code() != "kept_folder" {
		t.Errorf("the sync API's delete: %d %s", r.status, r.raw)
	}
	dav := "/remote.php/dav/files/admin"
	must(t, dev.raw("DELETE", dav+"/Far/Trip", nil, nil), 403)
	must(t, dev.raw("MOVE", dav+"/Far/Trip", nil, map[string]string{"Destination": e.base + dav + "/Trip"}), 403)
	for _, depth := range []string{"0", "infinity"} {
		must(t, dev.raw("COPY", dav+"/Far/Plain", nil, map[string]string{"Destination": e.base + dav + "/Far/Trip", "Depth": depth}), 403)
	}
	if _, err := far.Stat(ctx, `/Trip/hid\den.txt`); err != nil {
		t.Fatalf("what Files does not show: %v", err)
	}
	if _, err := far.Stat(ctx, "/Trip/ticket.txt"); err != nil {
		t.Fatalf("what it shows: %v", err)
	}
	must(t, dev.raw("DELETE", "/api/v1/sync/files/"+ids["/Far/Plain"], nil, since), 200)
	if r := must(t, a.do("DELETE", "/api/v1/files?path=/Far/Trip", nil), 200); r.body["unlisted"] != true {
		t.Errorf("one's own delete: %s", r.raw)
	}
}
