package httpapi_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"hearth/internal/config"
	"hearth/internal/files"
)

// serverMounts are the mounts of each kind the test environment has a
// real server for (scripts/lib/external-servers.sh: `x86run go-test
// WORKTREE --external ./internal/httpapi`), as Administration and Settings
// > External storage send them: the form's fields as strings, the
// secrets apart, by the field names the kinds list gives.
func serverMounts(t *testing.T) map[string]map[string]any {
	host := func(env string) (string, string) {
		h, p, _ := strings.Cut(os.Getenv(env), ":")
		return h, p
	}
	out := map[string]map[string]any{}
	if os.Getenv("TEST_WEBDAV_URL") != "" {
		out["webdav"] = map[string]any{"params": map[string]string{"url": os.Getenv("TEST_WEBDAV_URL"), "username": os.Getenv("TEST_WEBDAV_USER")},
			"secret": map[string]string{"password": os.Getenv("TEST_WEBDAV_PASSWORD")}}
	}
	if os.Getenv("TEST_SFTP_ADDR") != "" {
		h, p := host("TEST_SFTP_ADDR")
		params := map[string]string{"host": h, "port": p, "username": os.Getenv("TEST_SFTP_USER"), "root": os.Getenv("TEST_SFTP_ROOT")}
		if k := os.Getenv("TEST_SFTP_HOSTKEY"); k != "" {
			params["host_key"] = k
		} else {
			params["insecure_host_key"] = "true"
		}
		out["sftp"] = map[string]any{"params": params, "secret": map[string]string{"password": os.Getenv("TEST_SFTP_PASSWORD")}}
	}
	if os.Getenv("TEST_SMB_ADDR") != "" {
		h, p := host("TEST_SMB_ADDR")
		out["smb"] = map[string]any{"params": map[string]string{"host": h, "port": p, "share": os.Getenv("TEST_SMB_SHARE"), "username": os.Getenv("TEST_SMB_USER")},
			"secret": map[string]string{"password": os.Getenv("TEST_SMB_PASSWORD")}}
	}
	if os.Getenv("TEST_FTP_ADDR") != "" {
		h, p := host("TEST_FTP_ADDR")
		out["ftp"] = map[string]any{"params": map[string]string{"host": h, "port": p, "username": os.Getenv("TEST_FTP_USER")},
			"secret": map[string]string{"password": os.Getenv("TEST_FTP_PASSWORD")}}
	}
	if os.Getenv("TEST_REFERENCE_URL") != "" {
		out["nextcloud"] = map[string]any{"params": map[string]string{"url": os.Getenv("TEST_REFERENCE_URL"), "username": os.Getenv("TEST_REFERENCE_USER")},
			"secret": map[string]string{"app_password": os.Getenv("TEST_REFERENCE_PASSWORD")}}
	}
	if ep := os.Getenv("TEST_S3_ENDPOINT"); ep != "" {
		bucket := "hearth-mounts"
		// A fresh S3 server has no bucket: an admin points a mount at one
		// that exists.
		mc, err := minio.New(ep, &minio.Options{Creds: credentials.NewStaticV4(os.Getenv("TEST_S3_ACCESS_KEY"), os.Getenv("TEST_S3_SECRET_KEY"), "")})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if ok, err := mc.BucketExists(ctx, bucket); err != nil {
			t.Fatal(err)
		} else if !ok {
			if err := mc.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		out["s3"] = map[string]any{"params": map[string]string{"endpoint": ep, "bucket": bucket, "access_key": os.Getenv("TEST_S3_ACCESS_KEY"),
			"use_ssl": "false", "prefix": "mounts"}, "secret": map[string]string{"secret_key": os.Getenv("TEST_S3_SECRET_KEY")}}
	}
	return out
}

// TestMountsOnRealServers goes through external storage as the manual
// describes it (docs/manual/admin/storage.md, "Adding external storage";
// user/settings.md, "External storage"), for every kind that names a
// server, against real servers: an admin adds the mount for one group
// only, Check says it works, a member of the group sees the folder in
// Files and makes a folder, writes, reads, renames and deletes a file
// there, someone outside the group does not see it, and a read-only
// mount refuses writing. Then a member adds the same server as their own
// mount (EXTERNAL_OWN_ALLOW_PRIVATE on, as the servers are on this
// machine) and does the same. Secrets never come back in the answers.
func TestMountsOnRealServers(t *testing.T) {
	kinds := serverMounts(t)
	if len(kinds) == 0 {
		t.Skip("no TEST_* storage servers: x86run go-test WORKTREE --external ./internal/httpapi")
	}
	e := newEnv(t, func(c *config.Config) { c.Files.OwnStorageAllowPrivate = true })
	e.user("admin", true, "user")
	mem := e.user("mem", false, "user")
	out := e.user("out", false, "user")
	a, m := e.client(), e.client()
	must(t, a.signin("admin", pw), 200)
	must(t, m.signin("mem", pw), 200)
	g := must(t, a.do("POST", "/api/v1/admin/groups", map[string]any{"name": "Storage"}), 201)
	gid := int64(g.body["id"].(float64))
	must(t, a.do("PATCH", "/api/v1/admin/users/"+itoa(mem.ID), map[string]any{"groupIds": []int64{gid}}), 200)

	ctx := context.Background()
	member := files.User{ID: mem.ID, Username: "mem"}
	outsider := files.User{ID: out.ID, Username: "out"}
	for kind, form := range kinds {
		t.Run(kind, func(t *testing.T) {
			// Each run in its own folder of the server, so the admin's
			// and the member's mounts of one server never meet.
			ensureFolder := func(name string) {
				if kind == "s3" {
					return // a prefix needs no folder
				}
				body := map[string]any{"name": "setup-" + kind, "kind": kind, "params": form["params"], "secret": form["secret"]}
				r := must(t, a.do("POST", "/api/v1/admin/mounts", body), 201)
				id := itoa(int64(r.body["id"].(float64)))
				if _, err := e.app.Files.Mkdir(ctx, files.User{ID: mustID(t, e, "admin"), Username: "admin"}, "/setup-"+kind+"/"+name); err != nil && !errors.Is(err, files.ErrExists) {
					t.Fatalf("making %s: %v", name, err)
				}
				must(t, a.do("DELETE", "/api/v1/admin/mounts/"+id, nil), 204)
			}
			in := func(name, folder string, readOnly bool, groups []int64) map[string]any {
				params := map[string]string{}
				for k, v := range form["params"].(map[string]string) {
					params[k] = v
				}
				switch kind {
				case "s3":
					params["prefix"] = params["prefix"] + "/" + folder
				case "webdav":
					params["url"] = strings.TrimSuffix(params["url"], "/") + "/" + folder
				case "sftp":
					params["root"] = strings.Trim(params["root"]+"/"+folder, "/")
				default:
					params["root"] = folder
				}
				b := map[string]any{"name": name, "kind": kind, "params": params, "secret": form["secret"], "readOnly": readOnly}
				if groups != nil {
					b["groupIds"] = groups
				}
				return b
			}
			for _, f := range []string{"for-group", "own"} {
				ensureFolder(f)
			}

			// The admin's mount, for the group only.
			name := "Shared " + kind
			r := must(t, a.do("POST", "/api/v1/admin/mounts", in(name, "for-group", false, []int64{gid})), 201)
			for _, v := range form["secret"].(map[string]string) {
				if strings.Contains(string(r.raw), v) {
					t.Fatalf("a secret came back: %s", r.raw)
				}
			}
			id := itoa(int64(r.body["id"].(float64)))
			if st := must(t, a.do("POST", "/api/v1/admin/mounts/"+id+"/check", nil), 200); st.body["status"] != "ok" {
				t.Fatalf("check: %s", st.raw)
			}
			workIn(t, e, member, "/"+name)
			if _, err := e.app.Files.Stat(ctx, outsider, "/"+name); !errors.Is(err, files.ErrNotFound) {
				t.Fatalf("someone outside the group sees the mount: %v", err)
			}

			// Read-only: what is there is read, nothing is written.
			r = must(t, a.do("PUT", "/api/v1/admin/mounts/"+id, in(name, "for-group", true, []int64{gid})), 200)
			if r.body["readOnly"] != true {
				t.Fatalf("read-only not kept: %s", r.raw)
			}
			if _, _, err := e.app.Files.Write(ctx, member, "/"+name+"/refused.txt", strings.NewReader("x"), 1, files.WriteOptions{}); !errors.Is(err, files.ErrForbidden) {
				t.Fatalf("wrote into a read-only mount: %v", err)
			}
			must(t, a.do("DELETE", "/api/v1/admin/mounts/"+id, nil), 204)
			if _, err := e.app.Files.Stat(ctx, member, "/"+name); !errors.Is(err, files.ErrNotFound) {
				t.Fatalf("removed mount still shown: %v", err)
			}

			// The member's own mount of the same server.
			own := "Mine " + kind
			r = must(t, m.do("POST", "/api/v1/me/mounts", in(own, "own", false, nil)), 201)
			oid := itoa(int64(r.body["id"].(float64)))
			if st := must(t, m.do("POST", "/api/v1/me/mounts/"+oid+"/check", nil), 200); st.body["status"] != "ok" {
				t.Fatalf("own check: %s", st.raw)
			}
			workIn(t, e, member, "/"+own)
			if _, err := e.app.Files.Stat(ctx, outsider, "/"+own); !errors.Is(err, files.ErrNotFound) {
				t.Fatalf("someone else sees a member's own mount: %v", err)
			}
			must(t, m.do("DELETE", "/api/v1/me/mounts/"+oid, nil), 204)
		})
	}
}

// mustID is a user's id by name.
func mustID(t *testing.T, e *env, name string) int64 {
	t.Helper()
	u, err := e.app.Users.ByUsername(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

// workIn does in a mounted folder what a person does in Files: a folder,
// a file written into it, read back (whole and a part), renamed, listed,
// and both deleted.
func workIn(t *testing.T, e *env, u files.User, root string) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.app.Files.Stat(ctx, u, root); err != nil {
		t.Fatalf("%s not in Files: %v", root, err)
	}
	dir := root + "/Reports"
	if _, err := e.app.Files.Mkdir(ctx, u, dir); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	const text = "a line written through Hearth"
	if _, _, err := e.app.Files.Write(ctx, u, dir+"/note.txt", strings.NewReader(text), int64(len(text)), files.WriteOptions{}); err != nil {
		t.Fatalf("write: %v", err)
	}
	read := func(p string, off, n int64) string {
		rd, _, err := e.app.Files.Read(ctx, u, p, off, n)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		defer rd.Close()
		b, _ := io.ReadAll(rd)
		return string(b)
	}
	if got := read(dir+"/note.txt", 0, -1); got != text {
		t.Fatalf("read back %q", got)
	}
	if got := read(dir+"/note.txt", 2, 4); got != "line" {
		t.Fatalf("a part read back %q", got)
	}
	if _, _, err := e.app.Files.Move(ctx, u, dir+"/note.txt", dir+"/renamed.txt", false, nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	_, list, err := e.app.Files.List(ctx, u, dir)
	if err != nil || len(list) != 1 || list[0].Name != "renamed.txt" || list[0].Size != int64(len(text)) {
		t.Fatalf("listing after the rename: %+v %v", list, err)
	}
	if err := e.app.Files.Delete(ctx, u, dir+"/renamed.txt", nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := e.app.Files.Delete(ctx, u, dir, nil); err != nil {
		t.Fatalf("delete the folder: %v", err)
	}
	if _, err := e.app.Files.Stat(ctx, u, dir); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("deleted folder still there: %v", err)
	}
}
