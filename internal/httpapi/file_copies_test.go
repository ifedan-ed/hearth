package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/testpdf"
)

// The ways to a file's bytes beside Files' own content route (an older
// version, a card's attachment, a space's library) follow the same
// policies: what a person only reads carries their mark, and every read
// is in the audit.

// boardWith is a board of owner's shared with reader to read, with path
// attached to its one card; it answers the attachment's address.
func boardWith(t *testing.T, owner *client, reader int64, path string) string {
	t.Helper()
	board := num(t, must(t, owner.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Ward", "color": "#31CC7C"}), 201).body, "id")
	stack := num(t, must(t, owner.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "To do"}), 200).body, "id")
	card := num(t, must(t, owner.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", stack), map[string]any{"title": "Read this"}), 201).body, "id")
	must(t, owner.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/acl", board), map[string]any{
		"subject": map[string]any{"kind": "user", "id": reader}, "edit": false, "share": false, "manage": false}), 200)
	att := must(t, owner.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/attachments", card), map[string]any{"path": path}), 201).body
	return "/api/v1/deck/attachments/" + itoa(num(t, att, "id"))
}

// firstVersion is the address of the oldest kept version of a file at path.
func firstVersion(t *testing.T, c *client, path string) string {
	t.Helper()
	vs := list(must(t, c.do("GET", "/api/v1/files/versions?path="+url.QueryEscape(path), nil), 200), "versions")
	if len(vs) == 0 {
		t.Fatal("no version kept")
	}
	return "/api/v1/files/versions/" + itoa(num(t, obj(vs[len(vs)-1]), "id")) + "/content?path=" + url.QueryEscape(path)
}

// TestWatermarkOtherWays: under a policy marking views, an older version
// and a card's attachment and its picture are marked for someone who may
// not change the file, and as stored for its owner.
func TestWatermarkOtherWays(t *testing.T) {
	e := watermarkEnv(t)
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	owner := e.user("owner", false, "user")
	ward := groupID(t, e, "Ward 4")
	for _, id := range []int64{nurse.ID, owner.ID} {
		if err := e.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, id, []int64{ward}); err != nil {
			t.Fatal(err)
		}
	}
	admin, n, o := e.client(), e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkViews": true})
	must(t, n.signin("nurse", pw), 200)
	must(t, o.signin("owner", pw), 200)

	old, now, pic := testpdf.Book(2, 3, map[int]string{1: "First draft"}), testpdf.Book(2, 3, map[int]string{1: "Second draft"}), whitePNG(t)
	must(t, o.putBytes("/Docs/a.pdf", old), 200)
	must(t, o.putBytes("/Docs/a.pdf", now), 200)
	must(t, o.putBytes("/Docs/p.png", pic), 200)
	sid := num(t, must(t, o.do("POST", "/api/v1/shares", map[string]any{"path": "/Docs", "type": "user", "withId": nurse.ID, "permissions": 1}), 201).body, "id")
	placed := must(t, n.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200).body["path"].(string)

	get := func(c *client, path string) []byte {
		t.Helper()
		res, b := c.raw("GET", path, nil, nil)
		if res.StatusCode != 200 {
			t.Fatalf("GET %s: %d %s", path, res.StatusCode, b)
		}
		return b
	}
	if b := get(n, firstVersion(t, n, placed+"/a.pdf")); !marked(t, b, "nurse") {
		t.Error("an older version was handed out without the reader's mark")
	}
	if b := get(o, firstVersion(t, o, "/Docs/a.pdf")); !bytes.Equal(b, old) {
		t.Error("the owner's own version was changed")
	}
	pdf, png := boardWith(t, o, nurse.ID, "/Docs/a.pdf"), boardWith(t, o, nurse.ID, "/Docs/p.png")
	if b := get(n, pdf+"/content"); !marked(t, b, "nurse") {
		t.Error("a card's PDF was handed out without the reader's mark")
	}
	if b := get(n, png+"/content"); greyPixels(t, b) == 0 {
		t.Error("a card's picture was handed out without the reader's mark")
	}
	if b := get(n, png+"/preview?w=1024"); greyPixels(t, b) == 0 {
		t.Error("a card's cover was handed out without the reader's mark")
	}
	if b := get(o, pdf+"/content"); !bytes.Equal(b, now) {
		t.Error("the owner's own attachment was changed")
	}
}

// TestWatermarkInPhotos: under the same policy, Photos shows a picture that
// was shared to look at with the mark, and its owner's without.
func TestWatermarkInPhotos(t *testing.T) {
	e := watermarkEnv(t, func(c *config.Config) {
		c.Photos = config.Photos{Enabled: true, RateDay: 1000, RateNight: 1000}
		c.Jobs = config.Jobs{PauseMemory: 100, PauseCPU: 100, TimeZone: time.UTC}
	})
	e.runJobs()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	owner := e.user("owner", false, "user")
	ward := groupID(t, e, "Ward 4")
	for _, id := range []int64{nurse.ID, owner.ID} {
		if err := e.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, id, []int64{ward}); err != nil {
			t.Fatal(err)
		}
	}
	admin, n, o := e.client(), e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkViews": true})
	must(t, n.signin("nurse", pw), 200)
	must(t, o.signin("owner", pw), 200)
	must(t, o.putBytes("/Docs/p.png", whitePNG(t)), 200)
	sid := num(t, must(t, o.do("POST", "/api/v1/shares", map[string]any{"path": "/Docs", "type": "user", "withId": nurse.ID, "permissions": 1}), 201).body, "id")
	placed := must(t, n.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200).body["path"].(string)
	waitFolder(t, n, placed, 1)
	waitFolder(t, o, "/Docs", 1)
	for _, tier := range []string{"grid", "preview"} {
		at := "/api/v1/photos/" + itoa(fileID(t, o, "/Docs/p.png")) + "/tier/" + tier
		for c, want := range map[*client]bool{n: true, o: false} {
			res, b := c.raw("GET", at, nil, nil)
			if res.StatusCode != 200 {
				t.Fatalf("%s: %d %s", tier, res.StatusCode, b)
			}
			if got := greyPixels(t, b) > 0; got != want {
				t.Errorf("%s: marked %v, want %v", tier, got, want)
			}
		}
	}
}

// TestReadAuditOtherWays: an older version, a card's attachment and a
// file of a space's library are in the audit of reads.
func TestReadAuditOtherWays(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	e.user("owner", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin, n, o := e.client(), e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "auditReads": true})
	must(t, n.signin("nurse", pw), 200)
	must(t, o.signin("owner", pw), 200)
	e.app.ReadAudit.Refresh(ctx)

	must(t, n.put("/history.txt", "one"), 200)
	must(t, n.put("/history.txt", "two"), 200)
	must(t, n.do("GET", firstVersion(t, n, "/history.txt"), nil), 200)
	must(t, o.put("/card.txt", "on a card"), 200)
	must(t, n.do("GET", boardWith(t, o, nurse.ID, "/card.txt")+"/content", nil), 200)
	space := "/api/v1/spaces/" + itoa(num(t, must(t, n.do("POST", "/api/v1/spaces", map[string]any{"title": "Ward", "template": "blank"}), 201).body, "id"))
	shelf := space + "/libraries/" + itoa(num(t, must(t, n.do("POST", space+"/libraries", map[string]any{"title": "Shelf"}), 201).body, "id")) + "/content?path=/shelf.txt"
	must(t, n.do("PUT", shelf, []byte("in a library")), 200)
	must(t, n.do("GET", shelf+"&download=true", nil), 200)

	e.app.ReadAudit.Flush(ctx)
	seen := map[string]bool{}
	for _, r := range list(must(t, admin.do("GET", "/api/v1/admin/audit/reads?username=nurse", nil), 200), "reads") {
		seen[obj(r)["targetName"].(string)] = true
	}
	for _, name := range []string{"history.txt", "card.txt", "shelf.txt"} {
		if !seen[name] {
			t.Errorf("reading %s is not in the audit", name)
		}
	}
}
