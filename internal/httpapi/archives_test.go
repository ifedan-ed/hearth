package httpapi_test

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestArchives runs compress, contents, extract and cancel through the
// API with the jobs runner going, as the web app uses them: a wrong
// password is refused at once, another person's job is not found, and
// what the jobs make is in Files when they say done.
func TestArchives(t *testing.T) {
	e := newEnv(t)
	e.user("ana", false, "user")
	e.user("bo", false, "user")
	ana, bo := e.client(), e.client()
	must(t, ana.signin("ana", pw), 200)
	must(t, bo.signin("bo", pw), 200)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()

	must(t, ana.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Docs"}), 201)
	must(t, ana.do("PUT", "/api/v1/files/content?path=/Docs/a.txt", []byte("alpha")), 200)

	job := must(t, ana.do("POST", "/api/v1/files/archives/compress", map[string]any{"paths": []string{"/Docs"}, "name": "Docs", "password": "s3cret!"}), 200).body
	if done := waitArchive(t, ana, num(t, job, "id")); done["result"] != "/Docs.zip" {
		t.Fatalf("compress: %v", done)
	}
	list := must(t, ana.do("POST", "/api/v1/files/archives/contents", map[string]any{"path": "/Docs.zip"}), 200).body
	if list["encrypted"] != true || len(list["items"].([]any)) != 2 {
		t.Fatalf("contents: %v", list)
	}
	must(t, bo.do("POST", "/api/v1/files/archives/contents", map[string]any{"path": "/Docs.zip"}), 404)
	r := must(t, ana.do("POST", "/api/v1/files/archives/extract", map[string]any{"path": "/Docs.zip", "into": "folder", "password": "wrong"}), 403)
	if r.body["code"] != "archive_wrong_password" {
		t.Fatalf("wrong password: %v", r.body)
	}
	job = must(t, ana.do("POST", "/api/v1/files/archives/extract", map[string]any{"path": "/Docs.zip", "into": "folder", "password": "s3cret!"}), 200).body
	id := num(t, job, "id")
	must(t, bo.do("POST", fmt.Sprintf("/api/v1/files/archives/jobs/%d/cancel", id), nil), 404)
	if done := waitArchive(t, ana, id); done["result"] != "/Docs (2)" {
		t.Fatalf("extract: %v", done)
	}
	if got := must(t, ana.do("GET", "/api/v1/files/content?path=/Docs%20(2)/Docs/a.txt", nil), 200); string(got.raw) != "alpha" {
		t.Fatalf("extracted %q", got.raw)
	}
	// The admins' limits: members may not read or set them.
	must(t, ana.do("GET", "/api/v1/admin/archives", nil), 403)
}

// waitArchive waits for a job of c's to end, and answers it done.
func waitArchive(t *testing.T, c *client, id int64) map[string]any {
	t.Helper()
	for range 300 {
		for _, raw := range list(must(t, c.do("GET", "/api/v1/files/archives/jobs", nil), 200), "jobs") {
			j := obj(raw)
			if num(t, j, "id") != id {
				continue
			}
			switch j["state"] {
			case "done":
				return j
			case "failed", "cancelled":
				t.Fatalf("job %v", j)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("job did not end")
	return nil
}
