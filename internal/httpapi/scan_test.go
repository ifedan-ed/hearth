package httpapi_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/scan/scantest"
)

// The virus scan warns and holds nothing back, through every HTTP route
// that hands out a file: the files API by path and the zip, WebDAV (the
// sync apps' route), a public link's API, listing and WebDAV. A
// file whose check is pending, and a file with a finding, reach everyone
// who may read it; the finding marks the file in listings and is listed
// for admins, who ignore it or delete the file (to the trash); its owner
// deletes it from the file's details. Background mode is the default the migration writes.
func TestScanAccessMatrix(t *testing.T) {
	clamd, err := scantest.Listen("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clamd.Close() })
	e := newEnv(t, func(c *config.Config) {
		c.Scan = config.Scan{Address: clamd.Addr(), Timeout: 30 * time.Second, RetryFor: 5 * time.Second}
	})
	e.user("dan", false, "user")
	eveU := e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	shareTo(t, d, map[string]any{"path": "/Team", "type": "user", "withId": eveU.ID, "permissions": 31})
	link := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Team", "type": "link"}), 201)
	token := link.body["url"].(string)[strings.LastIndex(link.body["url"].(string), "/")+1:]
	v := e.client()
	ap := must(t, ev.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "sync"}), 200)
	sync := e.client()
	sync.origin, sync.basic = "", []string{"eve", ap.body["secret"].(string)}

	body := func(c *client, path string) string {
		t.Helper()
		res, b := c.raw("GET", path, nil, nil)
		if res.StatusCode != 200 {
			return ""
		}
		return string(b)
	}
	propfind := func(c *client, path string) string {
		t.Helper()
		_, b := c.raw("PROPFIND", path, nil, map[string]string{"Depth": "1"})
		return string(b)
	}
	// every says each route serves name's content to those who may read it.
	every := func(when, name, want string) {
		t.Helper()
		for route, got := range map[string]string{
			"dan: content":        body(d, "/api/v1/files/content?path="+q("/Team/"+name)),
			"eve: content":        body(ev, "/api/v1/files/content?path="+q("/Team/"+name)),
			"eve: WebDAV":         body(sync, "/remote.php/dav/files/eve/Team/"+name),
			"link: content":       body(v, "/api/v1/public/"+token+"/content?path="+q("/"+name)),
			"link: public WebDAV": body(publicDAV(e, token), "/public.php/webdav/"+name),
		} {
			if got != want {
				t.Errorf("%s, %s: %q", when, route, got)
			}
		}
		if z := body(ev, "/api/v1/files/zip?path="+q("/Team")); !strings.Contains(z, name) {
			t.Errorf("%s: eve's zip of the folder lacks %s", when, name)
		}
		if !strings.Contains(propfind(sync, "/remote.php/dav/files/eve/Team/"), name) {
			t.Errorf("%s: eve's sync client does not list %s", when, name)
		}
		if lv := must(t, v.do("GET", "/api/v1/public/"+token+"/list?path=/", nil), 200); !strings.Contains(string(lv.raw), name) {
			t.Errorf("%s: the link does not list %s", when, name)
		}
	}

	// Waiting for its check: everyone has it at once.
	doc := "the minutes " + time.Now().String()
	if r := d.put("/Team/minutes.pdf", doc); r.status != 200 {
		t.Fatalf("upload: %d %s", r.status, r.raw)
	}
	if clamd.Streams() != 0 {
		t.Fatal("scanned while accepting in background mode")
	}
	var queued int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs WHERE kind = 'files.virus_check' AND lane = 'virus' AND state = 'pending'").Scan(&queued); err != nil || queued == 0 {
		t.Fatalf("no check queued for the jobs: %d %v", queued, err)
	}
	every("before its check", "minutes.pdf", doc)
	checkAll(t, e)
	every("after its check", "minutes.pdf", doc)

	// A virus: still everyone's, marked, listed for admins.
	if r := d.put("/Team/invoice.pdf", scantest.EICAR); r.status != 200 {
		t.Fatalf("an infected upload in background mode: %d %s", r.status, r.raw)
	}
	every("before the finding", "invoice.pdf", scantest.EICAR)
	checkAll(t, e)
	every("after the finding", "invoice.pdf", scantest.EICAR)
	for who, c := range map[string]*client{"dan": d, "eve": ev} {
		l := must(t, c.do("GET", "/api/v1/files/list?path=/Team", nil), 200)
		if !strings.Contains(string(l.raw), `"virus":{"findingId"`) {
			t.Fatalf("%s's list has no mark: %s", who, l.raw)
		}
	}
	e.user("root", true, "user")
	a := e.client()
	must(t, a.signin("root", pw), 200)
	sc := must(t, a.do("GET", "/api/v1/admin/scan", nil), 200)
	fs := sc.body["findings"].([]any)
	if len(fs) != 1 || sc.body["settings"].(map[string]any)["mode"] != "background" {
		t.Fatalf("admin view: %s", sc.raw)
	}
	id := itoa(int64(fs[0].(map[string]any)["id"].(float64)))
	// The owner's Delete names the finding of the file at the path.
	must(t, ev.do("DELETE", "/api/v1/files/findings/999999?path="+q("/Team/invoice.pdf"), nil), 404)
	// Ignore: the mark goes, the file stays.
	must(t, a.do("POST", "/api/v1/admin/scan/findings/"+id+"/ignore", nil), 204)
	if l := must(t, ev.do("GET", "/api/v1/files/list?path=/Team", nil), 200); strings.Contains(string(l.raw), `"virus"`) {
		t.Fatalf("an ignored finding still marks: %s", l.raw)
	}
	every("after Ignore", "invoice.pdf", scantest.EICAR)
	// A new finding, deleted by its owner from the details.
	if r := d.put("/Team/second.com", scantest.EICAR+" second"); r.status != 200 {
		t.Fatal(r.status)
	}
	checkAll(t, e)
	st := must(t, d.do("GET", "/api/v1/files/stat?path="+q("/Team/second.com"), nil), 200)
	fid := itoa(int64(st.body["virus"].(map[string]any)["findingId"].(float64)))
	must(t, d.do("DELETE", "/api/v1/files/findings/"+fid+"?path="+q("/Team/second.com"), nil), 204)
	must(t, d.do("GET", "/api/v1/files/stat?path="+q("/Team/second.com"), nil), 404)
	// It is in the trash, marked; restored, it is marked again.
	tr := must(t, d.do("GET", "/api/v1/trash", nil), 200)
	if !strings.Contains(string(tr.raw), `"virus":true`) {
		t.Fatalf("the trash has no mark: %s", tr.raw)
	}
	tid := itoa(int64(tr.body["items"].([]any)[0].(map[string]any)["id"].(float64)))
	must(t, d.do("POST", "/api/v1/trash/"+tid+"/restore", nil), 200)
	if st := must(t, ev.do("GET", "/api/v1/files/stat?path="+q("/Team/second.com"), nil), 200); st.body["virus"] == nil {
		t.Fatalf("restored without its mark: %s", st.raw)
	}
}

// publicDAV is a client of a public link's WebDAV (the token as the
// user name, as the sync apps send it).
func publicDAV(e *env, token string) *client {
	c := e.client()
	c.origin, c.basic = "", []string{token, ""}
	return c
}

// checkAll does what the scheduler's lanes do (this test runs no runner).
func checkAll(t *testing.T, e *env) {
	t.Helper()
	waiting, err := e.app.Files.PendingChecks(context.Background(), 100)
	if err != nil || len(waiting) == 0 {
		t.Fatalf("nothing waits: %v", err)
	}
	for _, p := range waiting {
		if err := e.app.Files.CheckFile(context.Background(), p.FileID); err != nil {
			t.Fatal(err)
		}
	}
}
