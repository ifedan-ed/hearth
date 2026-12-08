package httpapi_test

import (
	"context"
	"fmt"
	"net/url"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/files"
)

// TestMountOfThisServer: a member mounts, over WebDAV and as "Hearth or
// compatible server", a folder another person keeps on this same Hearth
// (with that person's app password), and writes through it again and
// again. Every write must land under its own name, promptly: a write is
// a PUT to a temporary name and a MOVE onto the real one
// (internal/storage/treefs), both answered by this server's WebDAV.
func TestMountOfThisServer(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Files.OwnStorageAllowPrivate = true })
	ownerU := e.user("keeper", false, "user")
	e.user("mem", false, "user")
	o, m := e.client(), e.client()
	must(t, o.signin("keeper", pw), 200)
	must(t, m.signin("mem", pw), 200)
	ctx := context.Background()
	keeper := files.User{ID: ownerU.ID, Username: "keeper"}
	if _, err := e.app.Files.Mkdir(ctx, keeper, "/Shared"); err != nil {
		t.Fatal(err)
	}
	ap := must(t, o.do("POST", "/api/v1/me/app-passwords", map[string]any{"name": "Mount", "scope": "dav"}), 200)
	secret, login := ap.body["secret"].(string), ap.body["loginName"].(string)
	for kind, b := range map[string]map[string]any{
		"webdav": {"params": map[string]string{"url": e.base + "/remote.php/dav/files/keeper/Shared", "username": login},
			"secret": map[string]string{"password": secret}},
		"nextcloud": {"params": map[string]string{"url": e.base, "username": login, "root": "Shared"},
			"secret": map[string]string{"app_password": secret}},
	} {
		t.Run(kind, func(t *testing.T) {
			b["name"], b["kind"] = "Keeper "+kind, kind
			r := must(t, m.do("POST", "/api/v1/me/mounts", b), 201)
			id := itoa(int64(r.body["id"].(float64)))
			if st := must(t, m.do("POST", "/api/v1/me/mounts/"+id+"/check", nil), 200); st.body["status"] != "ok" {
				t.Fatalf("check: %s", st.raw)
			}
			// As Files' upload sends it: the browser's time and "do not
			// overwrite", through the API, half the time over one that
			// was just listed (as Files lists a folder before an upload).
			m.hc.Timeout = 20 * time.Second
			root := url.PathEscape("/Keeper " + kind)
			for i := range 20 {
				if i%2 == 0 {
					must(t, m.do("GET", "/api/v1/files/list?path="+root, nil), 200)
				}
				start := time.Now()
				q := url.Values{"path": {fmt.Sprintf("/Keeper %s/%s-%d.txt", kind, kind, i)}, "mtime": {strconv.FormatInt(time.Now().Unix(), 10)}, "overwrite": {"false"}}
				// A write that hangs leaves every goroutine's stack in the
				// log, to show what it waits for.
				dump := time.AfterFunc(10*time.Second, func() {
					var b strings.Builder
					_ = pprof.Lookup("goroutine").WriteTo(&b, 2)
					t.Logf("write %d still waiting after 10s; goroutines:\n%s", i, b.String())
				})
				r := m.do("PUT", "/api/v1/files/content?"+q.Encode(), []byte("written through the mount"))
				dump.Stop()
				if r.status >= 300 {
					t.Fatalf("write %d after %v: %d %s", i, time.Since(start), r.status, r.raw)
				}
				if d := time.Since(start); d > 5*time.Second {
					t.Fatalf("write %d took %v", i, d)
				}
				if _, err := e.app.Files.Stat(ctx, keeper, fmt.Sprintf("/Shared/%s-%d.txt", kind, i)); err != nil {
					t.Fatalf("write %d not at the keeper's: %v", i, err)
				}
			}
			m.hc.Timeout = 0
			must(t, m.do("DELETE", "/api/v1/me/mounts/"+id, nil), 204)
		})
	}
}

// TestMountOfThisServerUnderLoad: many writes at once through a mount
// of this same Hearth, more than the whole ceiling of holds. Each outer
// write holds the mount's place while this server's WebDAV makes the
// inner write, which needs a hold of its own: before external storage
// had a ceiling of its own, the outer writes filled the room and every
// inner one waited for them for good. Now the outer ones count under
// the ceiling of holds over other servers and the inner ones under this
// server's, and all of them land.
func TestMountOfThisServerUnderLoad(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Files.OwnStorageAllowPrivate = true })
	ownerU := e.user("keeper", false, "user")
	e.user("mem", false, "user")
	o, m := e.client(), e.client()
	must(t, o.signin("keeper", pw), 200)
	must(t, m.signin("mem", pw), 200)
	ctx := context.Background()
	keeper := files.User{ID: ownerU.ID, Username: "keeper"}
	if _, err := e.app.Files.Mkdir(ctx, keeper, "/Shared"); err != nil {
		t.Fatal(err)
	}
	ap := must(t, o.do("POST", "/api/v1/me/app-passwords", map[string]any{"name": "Mount", "scope": "dav"}), 200)
	must(t, m.do("POST", "/api/v1/me/mounts", map[string]any{"name": "Keeper", "kind": "webdav",
		"params": map[string]string{"url": e.base + "/remote.php/dav/files/keeper/Shared", "username": ap.body["loginName"].(string)},
		"secret": map[string]string{"password": ap.body["secret"].(string)}}), 201)
	mem, err := e.app.Users.ByUsername(ctx, "mem")
	if err != nil {
		t.Fatal(err)
	}
	member := files.User{ID: mem.ID, Username: "mem"}
	const n = 24
	errs := make(chan error, n)
	wctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for i := range n {
		go func() {
			_, _, err := e.app.Files.Write(wctx, member, fmt.Sprintf("/Keeper/load-%d.txt", i), strings.NewReader("at once"), 7, files.WriteOptions{})
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			var b strings.Builder
			_ = pprof.Lookup("goroutine").WriteTo(&b, 1)
			t.Fatalf("a write through the mount: %v\n%s", err, b.String())
		}
	}
	_, list, err := e.app.Files.List(ctx, keeper, "/Shared")
	if err != nil || len(list) != n {
		t.Fatalf("the keeper has %d files (%v), want %d", len(list), err, n)
	}
}

// TestMountOfItselfSeesNoMounts: a member mounts their own files on this
// same Hearth. Through the mount they see their own storage, never their
// mounts (internal/files FromMount): the mount does not show inside
// itself, so it can never call itself round and round; writing through
// it lands in their own files.
func TestMountOfItselfSeesNoMounts(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Files.OwnStorageAllowPrivate = true })
	memU := e.user("mem", false, "user")
	m := e.client()
	must(t, m.signin("mem", pw), 200)
	ctx := context.Background()
	member := files.User{ID: memU.ID, Username: "mem"}
	ap := must(t, m.do("POST", "/api/v1/me/app-passwords", map[string]any{"name": "Loop", "scope": "dav"}), 200)
	must(t, m.do("POST", "/api/v1/me/mounts", map[string]any{"name": "Loop", "kind": "webdav",
		"params": map[string]string{"url": e.base + "/remote.php/dav/files/mem", "username": ap.body["loginName"].(string)},
		"secret": map[string]string{"password": ap.body["secret"].(string)}}), 201)
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, list, err := e.app.Files.List(lctx, member, "/Loop")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range list {
		if n.Name == "Loop" {
			t.Fatal("the mount shows inside itself")
		}
	}
	if _, _, err := e.app.Files.Write(lctx, member, "/Loop/through.txt", strings.NewReader("round"), 5, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Files.Stat(ctx, member, "/through.txt"); err != nil {
		t.Fatalf("not in their own files: %v", err)
	}
	if _, err := e.app.Files.Stat(lctx, member, "/Loop/Loop/through.txt"); err == nil {
		t.Fatal("the mount reached itself through itself")
	}
}
