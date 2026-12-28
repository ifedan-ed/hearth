package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"net/url"
	"strings"
	"testing"

	"hearth/internal/audit"
)

// officePicture asks for a picture for the editor and takes its data:
// address apart.
func officePicture(t *testing.T, c *client, id int64) (string, []byte) {
	t.Helper()
	u := must(t, c.do("GET", fmt.Sprintf("/api/v1/office/pictures/%d", id), nil), 200).body["url"].(string)
	head, data, ok := strings.Cut(u, ";base64,")
	b, err := base64.StdEncoding.DecodeString(data)
	if !ok || err != nil {
		t.Fatalf("not a data: address: %.60s %v", u, err)
	}
	return strings.TrimPrefix(head, "data:"), b
}

// TestOfficePicturesOffered: the editor has "From Hearth" for someone who
// edits with Files of their own; not for a reader, a guest or a link's
// visitor, who may edit but have none.
func TestOfficePicturesOffered(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	greta := o.user("greta", false, "guest")
	al, g := o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, g.signin("greta", pw), 200)
	id := upload(t, al, "/memo.docx", "memo")
	offered := func(token string, write, want bool) {
		t.Helper()
		info := wantStatus(t, "CheckFileInfo", o.wopi(t, "GET", id, "", token, nil, nil), 200).json()
		if info["UserCanWrite"] != write || info["EnableInsertRemoteImage"] != want || info["HearthFileLinkPostMessage"] != want {
			t.Fatalf("want write %v, offered %v: %v", write, want, info)
		}
	}
	token, _ := o.open(t, al, id, "edit")
	offered(token, true, true)
	token, _ = o.open(t, al, id, "view")
	offered(token, false, false)

	sid := int64(must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "user", "withId": greta.ID, "permissions": 3}), 201).body["id"].(float64))
	must(t, g.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200)
	token, _ = o.open(t, g, id, "edit")
	offered(token, true, false)

	link := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "link", "permissions": 3}), 201).body["token"].(string)
	s := must(t, o.client().do("POST", "/api/v1/public/"+link+"/office/open", map[string]any{"mode": "edit", "path": "/", "visitor": "visitor-123456", "name": "Ann"}), 200)
	offered(s.body["fields"].(map[string]any)["access_token"].(string), true, false)
}

// TestOfficePictureKinds: a JPEG or PNG goes in as it is, what office
// programs do not show is drawn as one of them, and what is no picture or
// not the person's is refused.
func TestOfficePictureKinds(t *testing.T) {
	e, c := picturesEnv(t)
	jpg := testPicture(t, "camera.jpg")
	id, _ := putPicture(t, c, "/camera.jpg", jpg)
	if mime, b := officePicture(t, c, id); mime != "image/jpeg" || !bytes.Equal(b, jpg) {
		t.Fatalf("a JPEG was changed: %s, %d bytes of %d", mime, len(b), len(jpg))
	}
	for name, want := range map[string]string{"scene.heic": "image/jpeg", "scene.webp": "", "scene.avif": "", "scene.tiff": "", "scene.bmp": ""} {
		id, _ := putPicture(t, c, "/"+name, testPicture(t, name))
		mime, b := officePicture(t, c, id)
		if mime != "image/jpeg" && mime != "image/png" || want != "" && mime != want {
			t.Fatalf("%s went in as %s", name, mime)
		}
		if _, _, err := image.Decode(bytes.NewReader(b)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	id, _ = putPicture(t, c, "/d.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"><script>alert(1)</script><rect width="20" height="20" fill="#f00"/></svg>`))
	mime, b := officePicture(t, c, id)
	img, _, err := image.Decode(bytes.NewReader(b))
	if mime != "image/png" || err != nil || img.Bounds().Dx() != 2048 || img.Bounds().Dy() != 1024 {
		t.Fatalf("an SVG: %s %v", mime, err)
	}
	if _, _, _, a := img.At(2000, 500).RGBA(); a != 0 {
		t.Fatal("an SVG's transparent part was filled")
	}

	// A broken picture is refused here, in words, not sent to the editor;
	// one with another kind's name goes in as what it is.
	id2, _ := putPicture(t, c, "/broken.png", []byte("not a picture"))
	if r := must(t, c.do("GET", fmt.Sprintf("/api/v1/office/pictures/%d", id2), nil), 422); r.body["message"] == "" {
		t.Fatalf("a broken picture: %v", r.body)
	}
	id2, _ = putPicture(t, c, "/webp.png", testPicture(t, "scene.webp"))
	if _, b := officePicture(t, c, id2); !bytes.HasPrefix(b, []byte("\xff\xd8")) && !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Fatal("a WebP named .png went in as it was")
	}

	txt, _ := putPicture(t, c, "/a.txt", []byte("hello"))
	must(t, c.do("GET", fmt.Sprintf("/api/v1/office/pictures/%d", txt), nil), 422)
	e.user("bob", false, "")
	bob := e.client()
	must(t, bob.signin("bob", pw), 200)
	must(t, bob.do("GET", fmt.Sprintf("/api/v1/office/pictures/%d", id), nil), 404)
	must(t, e.client().do("GET", fmt.Sprintf("/api/v1/office/pictures/%d", id), nil), 401)
}

// TestOfficePictureViewOnly: a picture a person is shown with a watermark
// only does not leave through a document; their own does.
func TestOfficePictureViewOnly(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	e.user("owner", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin, n, o := e.client(), e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, n.signin("nurse", pw), 200)
	must(t, o.signin("owner", pw), 200)
	must(t, o.putBytes("/Docs/p.png", whitePNG(t)), 200)
	must(t, n.putBytes("/own.png", whitePNG(t)), 200)
	sid := int64(must(t, o.do("POST", "/api/v1/shares", map[string]any{"path": "/Docs", "type": "user", "withId": nurse.ID, "permissions": 1}), 201).body["id"].(float64))
	placed := must(t, n.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200).body["path"].(string)
	idOf := func(p string) int64 {
		return int64(must(t, n.do("GET", "/api/v1/files/stat?path="+url.QueryEscape(p), nil), 200).body["id"].(float64))
	}
	shared, own := idOf(placed+"/p.png"), idOf("/own.png")
	officePicture(t, n, shared)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkViews": true})
	r := must(t, n.do("GET", fmt.Sprintf("/api/v1/office/pictures/%d", shared), nil), 403)
	if r.body["code"] != "view_only" {
		t.Fatalf("refusal: %v", r.body)
	}
	officePicture(t, n, own)
}
