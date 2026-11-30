package httpapi_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/files"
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
