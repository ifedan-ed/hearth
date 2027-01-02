package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/files"
)

// linkServer is the outside server links point at: /book.txt a text,
// /big.bin 2 MB, /slow.txt a body that sends a little and then waits
// until the test lets it go.
func linkServer(t *testing.T) (*httptest.Server, chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/book.txt":
			_, _ = io.WriteString(w, "It was the best of times.\n")
		case "/big.bin":
			w.Header().Set("Content-Length", fmt.Sprint(2<<20))
			_, _ = w.Write(make([]byte, 2<<20))
		case "/chunked.bin":
			for i := 0; i < 4; i++ {
				_, _ = w.Write(make([]byte, 512<<10))
				w.(http.Flusher).Flush()
			}
		case "/slow.txt":
			_, _ = io.WriteString(w, strings.Repeat("s", 4096))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	return srv, release
}

func linksEnv(t *testing.T) *env {
	return newEnv(t, func(c *config.Config) { c.Files.LinkAllowPrivate = true })
}

// TestLinkUploads: a link is downloaded by its job into the folder named,
// as any upload (the file, its activity), with a notification and the
// audit entries; the name is free in the folder; the per-person limit;
// a queued upload cancelled; a guest refused.
func TestLinkUploads(t *testing.T) {
	e := linksEnv(t)
	srv, _ := linkServer(t)
	ada := e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	fu := files.User{ID: ada.ID, Username: "ada"}
	ctx := context.Background()
	if _, err := e.app.Files.Mkdir(ctx, fu, "/Inbox"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.app.Files.Write(ctx, fu, "/Inbox/book.txt", strings.NewReader("older"), 5, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	up := must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/Inbox"}), 201).body
	if up["state"] != "queued" || up["host"] != "127.0.0.1" {
		t.Fatalf("started: %v", up)
	}
	id := int64(up["id"].(float64))
	if err := e.app.Links.Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	got := must(t, c.do("GET", "/api/v1/files/links", nil), 200).body["uploads"].([]any)[0].(map[string]any)
	if got["state"] != "done" || got["name"] != "book (2).txt" || got["fileId"] == nil {
		t.Fatalf("done: %v", got)
	}
	if b := e.readFile(fu, "/Inbox/book (2).txt"); string(b) != "It was the best of times.\n" {
		t.Fatalf("the file: %q", b)
	}
	if string(e.readFile(fu, "/Inbox/book.txt")) != "older" {
		t.Fatal("the file of the same name was replaced")
	}
	notes := string(must(t, c.do("GET", "/api/v1/notifications", nil), 200).raw)
	if !strings.Contains(notes, "Downloaded book (2).txt") || !strings.Contains(notes, fmt.Sprintf("/files/id/%v", got["fileId"])) {
		t.Fatalf("notification: %s", notes)
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action IN ($1, $2) AND actor_id = $3`, "files.link_upload_started", "files.link_upload_done", ada.ID); n != 2 {
		t.Fatalf("audit entries: %d", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE details::text LIKE '%book.txt%'`); n != 0 {
		t.Fatal("the audit log holds the address's path")
	}

	// Three unfinished at most; a queued one cancelled frees its place.
	var ids []int64
	for i := 0; i < 3; i++ {
		ids = append(ids, int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/"}), 201).body["id"].(float64)))
	}
	must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/"}), 429)
	if st := must(t, c.do("POST", fmt.Sprintf("/api/v1/files/links/%d/cancel", ids[0]), nil), 200).body["state"]; st != "cancelled" {
		t.Fatalf("cancel queued: %v", st)
	}
	if err := e.app.Links.Run(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/book.txt"); err == nil {
		t.Fatal("a cancelled upload ran")
	}
	must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/"}), 201)
	// Not one's own: 404.
	e.user("bob", false, "user")
	bob := e.client()
	must(t, bob.signin("bob", pw), 200)
	must(t, bob.do("POST", fmt.Sprintf("/api/v1/files/links/%d/cancel", ids[1]), nil), 404)
	// Refusals as typed, before anything is queued.
	for u, code := range map[string]int{"ftp://example.com/a": 422, "https://u:p@example.com/": 422, "nothing": 422} {
		must(t, bob.do("POST", "/api/v1/files/links", map[string]any{"url": u, "folder": "/"}), code)
	}
	must(t, bob.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/Nowhere"}), 404)
	// Guests do not.
	e.user("gus", false, "guest")
	gus := e.client()
	must(t, gus.signin("gus", pw), 200)
	if r := gus.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/"}); r.status != 403 {
		t.Fatalf("guest: %d", r.status)
	}
}

// TestLinkUploadLimits: the admins' largest download (announced or not)
// and the room in the person's quota end an upload with their reason and
// leave no file; a running upload cancelled stops within its tick and
// leaves none either.
func TestLinkUploadLimits(t *testing.T) {
	e := linksEnv(t)
	srv, _ := linkServer(t)
	e.user("root", true, "user")
	ada := e.user("ada", false, "user")
	admin, c := e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, c.signin("ada", pw), 200)
	fu := files.User{ID: ada.ID, Username: "ada"}
	ctx := context.Background()
	run := func(url string) map[string]any {
		t.Helper()
		id := int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": url, "folder": "/"}), 201).body["id"].(float64))
		if err := e.app.Links.Run(ctx, id); err != nil {
			t.Fatal(err)
		}
		for _, u := range must(t, c.do("GET", "/api/v1/files/links", nil), 200).body["uploads"].([]any) {
			if m := u.(map[string]any); int64(m["id"].(float64)) == id {
				return m
			}
		}
		t.Fatal("upload not listed")
		return nil
	}
	if s := must(t, admin.do("GET", "/api/v1/admin/files/links", nil), 200).body["maxBytes"]; s != float64(5<<30) {
		t.Fatalf("default limit: %v", s)
	}
	must(t, admin.do("PUT", "/api/v1/admin/files/links", map[string]any{"maxBytes": 1 << 20}), 200)
	must(t, admin.do("PUT", "/api/v1/admin/files/links", map[string]any{"maxBytes": 10}), 422)
	must(t, c.do("PUT", "/api/v1/admin/files/links", map[string]any{"maxBytes": 1 << 30}), 403)
	for _, p := range []string{"/big.bin", "/chunked.bin"} {
		if u := run(srv.URL + p); u["state"] != "failed" || u["error"] != "The file is larger than 1 MB" {
			t.Fatalf("%s over the admins' limit: %v", p, u)
		}
	}
	must(t, admin.do("PUT", "/api/v1/admin/files/links", map[string]any{"maxBytes": 1 << 30}), 200)
	if err := e.app.Files.SetUserQuota(ctx, audit.Actor{Name: "test"}, ada.ID, 1<<20); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/big.bin", "/chunked.bin"} {
		if u := run(srv.URL + p); u["state"] != "failed" || u["error"] != "Not enough storage space" {
			t.Fatalf("%s over the quota: %v", p, u)
		}
	}
	if u := run(srv.URL + "/missing.pdf"); u["state"] != "failed" || u["error"] != "The link answered 404 Not Found" {
		t.Fatalf("404: %v", u)
	}
	notes := string(must(t, c.do("GET", "/api/v1/notifications", nil), 200).raw)
	if !strings.Contains(notes, "was not downloaded: Not enough storage space") {
		t.Fatalf("failure notification: %s", notes)
	}

	// Cancel while it runs.
	id := int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/slow.txt", "folder": "/"}), 201).body["id"].(float64))
	ran := make(chan error, 1)
	go func() { ran <- e.app.Links.Run(ctx, id) }()
	deadline := time.Now().Add(10 * time.Second)
	for e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND received > 0`, id) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the download never reported progress")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st := must(t, c.do("POST", fmt.Sprintf("/api/v1/files/links/%d/cancel", id), nil), 200).body["state"]; st != "cancelling" {
		t.Fatalf("cancel running: %v", st)
	}
	select {
	case err := <-ran:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled download kept running")
	}
	if st := e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND state = 'cancelled'`, id); st != 1 {
		t.Fatal("not cancelled")
	}
	_, ls, err := e.app.Files.List(ctx, fu, "/")
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 0 {
		t.Fatalf("files left behind: %v", ls)
	}
}

// TestUploadFolder: the setting starts at the top of one's files,
// follows the folder through a rename, says when it is gone, and refuses
// a file or a folder one may not add to.
func TestUploadFolder(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	fu := files.User{ID: ada.ID, Username: "ada"}
	ctx := context.Background()
	if f := must(t, c.do("GET", "/api/v1/me/upload-folder", nil), 200).body; f["path"] != "/" || f["id"] != float64(0) {
		t.Fatalf("default: %v", f)
	}
	if _, err := e.app.Files.Mkdir(ctx, fu, "/Inbox"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.app.Files.Write(ctx, fu, "/a.txt", strings.NewReader("a"), 1, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	must(t, c.do("PUT", "/api/v1/me/upload-folder", map[string]any{"path": "/a.txt"}), 409)
	must(t, c.do("PUT", "/api/v1/me/upload-folder", map[string]any{"path": "/Nope"}), 404)
	must(t, c.do("PUT", "/api/v1/me/upload-folder", map[string]any{"path": "/Inbox"}), 200)
	if _, _, err := e.app.Files.Move(ctx, fu, "/Inbox", "/Incoming", false, nil); err != nil {
		t.Fatal(err)
	}
	if f := must(t, c.do("GET", "/api/v1/me/upload-folder", nil), 200).body; f["path"] != "/Incoming" {
		t.Fatalf("after a rename: %v", f)
	}
	if err := e.app.Files.Delete(ctx, fu, "/Incoming", nil); err != nil {
		t.Fatal(err)
	}
	if f := must(t, c.do("GET", "/api/v1/me/upload-folder", nil), 200).body; f["gone"] != true {
		t.Fatalf("after a delete: %v", f)
	}
	if f := must(t, c.do("PUT", "/api/v1/me/upload-folder", map[string]any{"path": "/"}), 200).body; f["path"] != "/" {
		t.Fatalf("back to the top: %v", f)
	}

	// Home's answer carries it for the layouts with Upload (it shows
	// beside the button), and not for Today, which has none.
	homeFolder := func(layout string) any {
		return must(t, c.do("GET", "/api/v1/home?layout="+layout, nil), 200).body["uploadFolder"]
	}
	if f, _ := homeFolder("files").(map[string]any); f["path"] != "/" {
		t.Fatalf("Home, the top: %v", f)
	}
	if _, err := e.app.Files.Mkdir(ctx, fu, "/Docs"); err != nil {
		t.Fatal(err)
	}
	must(t, c.do("PUT", "/api/v1/me/upload-folder", map[string]any{"path": "/Docs"}), 200)
	for _, l := range []string{"files", "overview"} {
		if f, _ := homeFolder(l).(map[string]any); f["path"] != "/Docs" {
			t.Fatalf("Home %s: %v", l, f)
		}
	}
	if f := homeFolder("today"); f != nil {
		t.Fatalf("Today has no Upload: %v", f)
	}
}

// TestLinkUploadRefusesPrivate: on a deployment's settings the server
// never reaches a local address: refused as typed, and when a name
// resolves to it ("localhost") the job ends with the refusal.
func TestLinkUploadRefusesPrivate(t *testing.T) {
	e := newEnv(t)
	srv, _ := linkServer(t)
	e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	if r := string(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/"}), 422).raw); !strings.Contains(r, "open internet") {
		t.Fatalf("as typed: %s", r)
	}
	url := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/book.txt"
	id := int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": url, "folder": "/"}), 201).body["id"].(float64))
	if err := e.app.Links.Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	u := must(t, c.do("GET", "/api/v1/files/links", nil), 200).body["uploads"].([]any)[0].(map[string]any)
	if u["state"] != "failed" || u["error"] != "That address is not on the open internet" {
		t.Fatalf("by name: %v", u)
	}
}

// TestLinkUploadRunsApart: starting an upload answers at once and fetches
// nothing (the link's server sees no request until the job runs); a run
// stopped as a deploy stops it hands the job back with the upload still
// running and no file, and the next run downloads it from the start; a
// run that outlasts the job's bound ends failed with its reason (not
// retried for hours) and a notification.
func TestLinkUploadRunsApart(t *testing.T) {
	e := linksEnv(t)
	var gets atomic.Int32
	hold := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := gets.Add(1)
		w.Header().Set("Content-Length", "8192")
		_, _ = w.Write(make([]byte, 4096))
		w.(http.Flusher).Flush()
		if n == 1 || r.URL.Path == "/stalls.bin" {
			// The first fetch (and every fetch of /stalls.bin) waits.
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write(make([]byte, 4096))
	}))
	t.Cleanup(func() { close(hold); srv.Close() })
	ada := e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	fu := files.User{ID: ada.ID, Username: "ada"}
	ctx := context.Background()

	began := time.Now()
	id := int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/data.bin", "folder": "/"}), 201).body["id"].(float64))
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("starting took %v", took)
	}
	if n := gets.Load(); n != 0 {
		t.Fatalf("the request fetched the link (%d requests)", n)
	}

	// A deploy's stop: the job's context ends while the body waits.
	stop, cancel := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { ran <- e.app.Links.Run(stop, id) }()
	deadline := time.Now().Add(10 * time.Second)
	for e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND received > 0`, id) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the download never reported progress")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	if err := <-ran; !errors.Is(err, context.Canceled) {
		t.Fatalf("a stopped run must hand its job back: %v", err)
	}
	if n := e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND state = 'running'`, id); n != 1 {
		t.Fatal("the upload did not stay running for the next instance")
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/data.bin"); err == nil {
		t.Fatal("a stopped run left a file")
	}
	if err := e.app.Links.Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if b := e.readFile(fu, "/data.bin"); len(b) != 8192 {
		t.Fatalf("after the restart: %d bytes", len(b))
	}

	// Over the job's bound.
	id = int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/stalls.bin", "folder": "/"}), 201).body["id"].(float64))
	short, cancel2 := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel2()
	if err := e.app.Links.Run(short, id); err != nil {
		t.Fatalf("a run over its bound must end, not be retried: %v", err)
	}
	u := must(t, c.do("GET", "/api/v1/files/links", nil), 200).body["uploads"].([]any)[0].(map[string]any)
	if u["state"] != "failed" || u["error"] != "The download took longer than 3 hours" {
		t.Fatalf("over the bound: %v", u)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/stalls.bin"); err == nil {
		t.Fatal("a run over its bound left a file")
	}
}

// TestLinkUploadsWaitForTheLane: the server-wide cap. Five downloads
// started by two people (three and two, within the per-person three) run
// at most linkupload.LaneWidth (4) at once through the jobs runner; the
// fifth waits as "queued" (the panel's "Waiting") and starts when one of
// the four ends.
func TestLinkUploadsWaitForTheLane(t *testing.T) {
	e := linksEnv(t)
	var mu sync.Mutex
	gates := map[string]chan struct{}{}
	gate := func(name string) chan struct{} {
		mu.Lock()
		defer mu.Unlock()
		if gates[name] == nil {
			gates[name] = make(chan struct{})
		}
		return gates[name]
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "8192")
		_, _ = w.Write(make([]byte, 4096))
		w.(http.Flusher).Flush()
		select {
		case <-gate(r.URL.Path):
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(make([]byte, 4096))
	}))
	defer srv.Close()
	e.runJobs()

	e.user("ada", false, "user")
	e.user("bob", false, "user")
	ada, bob := e.client(), e.client()
	must(t, ada.signin("ada", pw), 200)
	must(t, bob.signin("bob", pw), 200)
	start := func(c *client, name string) int64 {
		return int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/" + name, "folder": "/"}), 201).body["id"].(float64))
	}
	ids := []int64{start(ada, "a1.bin"), start(ada, "a2.bin"), start(ada, "a3.bin"), start(bob, "b1.bin")}
	count := func(state string) int64 {
		return e.dbCount(`SELECT count(*) FROM link_uploads WHERE state = $1`, state)
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s (running %d, queued %d, done %d)", what, count("running"), count("queued"), count("done"))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait("four running", func() bool { return count("running") == 4 })
	last := start(bob, "b2.bin")
	// The fifth waits while the four hold the lane.
	time.Sleep(1500 * time.Millisecond)
	if r, q := count("running"), count("queued"); r != 4 || q != 1 {
		t.Fatalf("running %d, queued %d: the lane's width is not held", r, q)
	}
	if st := e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND state = 'queued'`, last); st != 1 {
		t.Fatal("the fifth did not wait")
	}
	// One ends; the fifth takes its place.
	close(gate("/a1.bin"))
	wait("the first done", func() bool {
		return e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND state = 'done'`, ids[0]) == 1
	})
	wait("the fifth running", func() bool {
		return e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND state = 'running'`, last) == 1
	})
	if r := count("running"); r > 4 {
		t.Fatalf("%d running", r)
	}
	for _, n := range []string{"/a2.bin", "/a3.bin", "/b1.bin", "/b2.bin"} {
		close(gate(n))
	}
	wait("all done", func() bool { return count("done") == 5 })
}

// TestFilesListCarriesUnfinishedLinks: Files' first listing, asked with
// X-Hearth-Links, carries one's downloads still waiting or running (state,
// name, bytes, size), never another person's or a finished one, and costs
// exactly one statement more; a listing without the header is as before
// (no links, a 304 still answered); one with it is never a 304 (the
// downloads are not in the ETag).
func TestFilesListCarriesUnfinishedLinks(t *testing.T) {
	e := linksEnv(t)
	srv, _ := linkServer(t)
	e.user("ada", false, "user")
	e.user("bob", false, "user")
	ada, bob := e.client(), e.client()
	must(t, ada.signin("ada", pw), 200)
	must(t, bob.signin("bob", pw), 200)
	start := func(c *client) int64 {
		return int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/"}), 201).body["id"].(float64))
	}
	done := start(ada)
	if err := e.app.Links.Run(context.Background(), done); err != nil {
		t.Fatal(err)
	}
	waiting := start(ada)
	start(bob)
	// One running: its row as the job left it after its first tick.
	running := start(ada)
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE link_uploads SET state = 'running', received = 4096, total = 8192, name = 'big.bin' WHERE id = $1`, running); err != nil {
		t.Fatal(err)
	}

	list := func(links bool, etag string) (int, http.Header, map[string]any, int64) {
		t.Helper()
		req, _ := http.NewRequest("GET", e.base+"/api/v1/files/list?path=/", nil)
		if links {
			req.Header.Set("X-Hearth-Links", "true")
		}
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		before := db.QueryCount()
		res, err := ada.hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		cost := db.QueryCount() - before
		var body map[string]any
		_ = json.NewDecoder(res.Body).Decode(&body)
		return res.StatusCode, res.Header, body, cost
	}
	status, h, plain, plainCost := list(false, "")
	if status != 200 || plain["links"] != nil {
		t.Fatalf("a plain listing: %d %v", status, plain["links"])
	}
	if s, _, _, _ := list(false, h.Get("ETag")); s != 304 {
		t.Fatalf("a plain listing's 304: %d", s)
	}
	status, _, with, withCost := list(true, h.Get("ETag"))
	if status != 200 {
		t.Fatalf("with links and a matching ETag: %d, want 200", status)
	}
	got := with["links"].([]any)
	if len(got) != 2 {
		t.Fatalf("links: %v", got)
	}
	first, second := got[0].(map[string]any), got[1].(map[string]any)
	if int64(first["id"].(float64)) != waiting || first["state"] != "queued" {
		t.Fatalf("the waiting one: %v", first)
	}
	if int64(second["id"].(float64)) != running || second["state"] != "running" || second["name"] != "big.bin" ||
		second["received"] != float64(4096) || second["total"] != float64(8192) {
		t.Fatalf("the running one: %v", second)
	}
	// The cost: the plain listing's statements and exactly one more.
	t.Logf("statements: %d plain, %d with links", plainCost, withCost)
	if withCost != plainCost+1 {
		t.Fatalf("statements: %d plain, %d with links (want one more)", plainCost, withCost)
	}
}

// TestLinkUploadResumesAfterRestart: a deploy's stop keeps what was
// downloaded; the next run asks the server for the rest only (a Range
// from the byte reached, with If-Range), and the file is whole. The
// staged bytes are gone once it is done.
func TestLinkUploadResumesAfterRestart(t *testing.T) {
	e := linksEnv(t)
	data := make([]byte, 8<<20)
	for i := range data {
		data[i] = byte(i*7 + i>>9)
	}
	var mu sync.Mutex
	var ranges []string
	var throttle atomic.Int64
	throttle.Store(int64(20 * time.Millisecond))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(slowWriter{w, time.Duration(throttle.Load())}, r, "data.bin", time.Time{}, strings.NewReader(string(data)))
	}))
	t.Cleanup(srv.Close)
	ada := e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	fu := files.User{ID: ada.ID, Username: "ada"}
	id := int64(must(t, c.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/data.bin", "folder": "/"}), 201).body["id"].(float64))
	stop, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- e.app.Links.Run(stop, id) }()
	deadline := time.Now().Add(15 * time.Second)
	for e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND received > 0`, id) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the download never reported progress")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	if err := <-ran; !errors.Is(err, context.Canceled) {
		t.Fatalf("a stopped run must hand its job back: %v", err)
	}
	throttle.Store(0)
	if err := e.app.Links.Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if b := e.readFile(fu, "/data.bin"); string(b) != string(data) {
		t.Fatalf("the file differs: %d bytes", len(b))
	}
	mu.Lock()
	last := ranges[len(ranges)-1]
	mu.Unlock()
	if !strings.HasPrefix(last, "bytes=") || strings.HasPrefix(last, "bytes=0-") {
		t.Fatalf("the second run did not resume: %q", ranges)
	}
}

// slowWriter pauses after each write (a throttled server).
type slowWriter struct {
	http.ResponseWriter
	pause time.Duration
}

func (s slowWriter) Write(p []byte) (int, error) {
	n, err := s.ResponseWriter.Write(p)
	time.Sleep(s.pause)
	return n, err
}

// TestLinkUploadLeftBehindEnds: an upload whose end was never written and
// whose job is over ends with the daily sweep; one whose job still waits
// stays.
func TestLinkUploadLeftBehindEnds(t *testing.T) {
	e := linksEnv(t)
	srv, _ := linkServer(t)
	e.user("ada", false, "user")
	ada := e.client()
	must(t, ada.signin("ada", pw), 200)
	waiting := int64(must(t, ada.do("POST", "/api/v1/files/links", map[string]any{"url": srv.URL + "/book.txt", "folder": "/"}), 201).body["id"].(float64))
	ctx := context.Background()
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO link_uploads (user_id, url, state) SELECT id, 'https://example.org/lost', 'running' FROM users WHERE username = 'ada'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `UPDATE link_uploads SET created_at = now() - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Links.SweepJob().Handler(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if n := e.dbCount(`SELECT count(*) FROM link_uploads WHERE url = $1 AND state = 'failed' AND finished_at IS NOT NULL`, "https://example.org/lost"); n != 1 {
		t.Fatal("the lost upload still counts as downloading")
	}
	if n := e.dbCount(`SELECT count(*) FROM link_uploads WHERE id = $1 AND state = 'queued'`, waiting); n != 1 {
		t.Fatal("an upload still waiting was ended")
	}
}
