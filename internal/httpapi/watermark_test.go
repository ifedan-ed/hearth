package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/testpdf"
)

// watermarkEnv is Hearth with both engines, as a deployed one has them
// (TEST_PDF_ENGINE, TEST_IMAGE_ENGINE).
func watermarkEnv(t *testing.T, tweak ...func(*config.Config)) *env {
	t.Helper()
	engine := os.Getenv("TEST_PDF_ENGINE")
	if engine == "" || os.Getenv("TEST_IMAGE_ENGINE") == "" {
		t.Skip("TEST_PDF_ENGINE and TEST_IMAGE_ENGINE not set (scripts/build-pdf-engine.sh, scripts/build-image-engine.sh)")
	}
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	return newEnv(t, append(tweak, func(c *config.Config) {
		c.PDF = config.PDF{Engine: engine, Limiter: jailtest.Program(t), Workers: 2, Timeout: 2 * time.Minute, MemoryMB: 2048,
			FontsDir: os.Getenv("TEST_PDF_FONTS")}
	})...)
}

// pdfText is a PDF's text as pdftotext reads it. A diagonal mark comes
// out in pieces: marked reads it with the spaces taken out.
func pdfText(t *testing.T, data []byte) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "x.pdf")
	if err := os.WriteFile(f, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", f, "-").Output()
	if err != nil {
		t.Fatalf("pdftotext: %v", err)
	}
	return string(out)
}

// marked says whether a PDF's text carries the mark naming who.
func marked(t *testing.T, data []byte, who string) bool {
	t.Helper()
	flat := strings.Join(strings.Fields(pdfText(t, data)), "")
	return strings.Contains(flat, strings.ReplaceAll(who, " ", "")+"·20") && strings.Contains(flat, "UTC")
}

// whitePNG is a plain white picture.
func whitePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// greyPixels counts the pixels of a picture that are not white: what a
// mark drew.
func greyPixels(t *testing.T, data []byte) int {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	n := 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if c := color.GrayModel.Convert(img.At(x, y)).(color.Gray); c.Y < 240 {
				n++
			}
		}
	}
	return n
}

// TestWatermarkPolicy: under a group's policy that marks views, the PDFs
// and pictures its members open without the right to change them (the
// content, previews and zips) carry their name and the time; their own
// files, and everyone outside the group, get the bytes as stored; a copy
// asked for again in the same minute is not drawn again; a policy that
// marks links marks what the members' links show (the link's id) and a
// download counts once; end-to-end files are handed out untouched.
func TestWatermarkPolicy(t *testing.T) {
	e := watermarkEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	clerk := e.user("clerk", false, "user")
	e.user("owner", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin, n, c, o := e.client(), e.client(), e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, n.signin("nurse", pw), 200)
	must(t, c.signin("clerk", pw), 200)
	must(t, o.signin("owner", pw), 200)

	doc := testpdf.Book(2, 3, map[int]string{1: "Discharge summary"})
	pic := whitePNG(t)
	must(t, o.putBytes("/Docs/a.pdf", doc), 200)
	must(t, o.putBytes("/Docs/p.png", pic), 200)
	must(t, o.putBytes("/Docs/notes.txt", []byte("plain text")), 200)
	// Shared view only with both, each adding it to their files.
	placed := map[*client]string{}
	for _, w := range []struct {
		c  *client
		id int64
	}{{n, nurse.ID}, {c, clerk.ID}} {
		sid := int64(must(t, o.do("POST", "/api/v1/shares", map[string]any{"path": "/Docs", "type": "user", "withId": w.id, "permissions": 1}), 201).body["id"].(float64))
		placed[w.c] = must(t, w.c.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200).body["path"].(string)
	}
	must(t, n.putBytes("/Mine/own.pdf", doc), 200)

	get := func(w *client, path string) ([]byte, string) {
		t.Helper()
		res, b := w.raw("GET", path, nil, nil)
		if res.StatusCode != 200 {
			t.Fatalf("GET %s: %d %s", path, res.StatusCode, b)
		}
		return b, res.Header.Get("Content-Type")
	}
	content := func(w *client, p string) []byte {
		b, _ := get(w, "/api/v1/files/content?path="+url.QueryEscape(p))
		return b
	}

	// No policy: as stored.
	if b := content(n, placed[n]+"/a.pdf"); !bytes.Equal(b, doc) {
		t.Fatal("marked without a policy")
	}
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkViews": true})
	pols := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200).body["policies"].([]any)
	if p := pols[0].(map[string]any); p["watermarkViews"] != true {
		t.Fatalf("policy as listed: %v", p)
	}

	runs := e.app.Watermarks.Runs()
	copyN := content(n, placed[n]+"/a.pdf")
	if !marked(t, copyN, "nurse") || !strings.Contains(pdfText(t, copyN), "Discharge summary") {
		t.Fatalf("the nurse's copy: %q", pdfText(t, copyN))
	}
	// A range is answered whole (each part would need the same copy).
	res, b := n.raw("GET", "/api/v1/files/content?path="+url.QueryEscape(placed[n]+"/a.pdf"), nil, map[string]string{"Range": "bytes=0-9"})
	if res.StatusCode != 200 || !bytes.Equal(b, copyN) || res.Header.Get("Accept-Ranges") != "" {
		t.Fatalf("a range under a mark: %d %d bytes %q", res.StatusCode, len(b), res.Header.Get("Accept-Ranges"))
	}
	if got := e.app.Watermarks.Runs() - runs; got != 1 {
		t.Fatalf("the same copy in the same minute was drawn %d times", got)
	}
	// Their own file, and the clerk outside the group: as stored.
	if b := content(n, "/Mine/own.pdf"); !bytes.Equal(b, doc) {
		t.Fatal("the nurse's own file was marked")
	}
	if b := content(c, placed[c]+"/a.pdf"); !bytes.Equal(b, doc) {
		t.Fatal("the clerk's copy was marked")
	}
	// Other kinds are not marked.
	if b := content(n, placed[n]+"/notes.txt"); string(b) != "plain text" {
		t.Fatalf("text marked: %q", b)
	}

	// Pictures: the copy differs and carries grey; previews too.
	mp := content(n, placed[n]+"/p.png")
	if bytes.Equal(mp, pic) || greyPixels(t, mp) < 500 || greyPixels(t, pic) != 0 {
		t.Fatalf("the picture's mark: %d grey pixels", greyPixels(t, mp))
	}
	prev := func(w *client, p string) ([]byte, string) {
		res, b := w.raw("GET", "/api/v1/files/preview?w=256&h=256&path="+url.QueryEscape(p), nil, nil)
		if res.StatusCode != 200 {
			t.Fatalf("preview %s: %d", p, res.StatusCode)
		}
		return b, res.Header.Get("ETag")
	}
	np, ntag := prev(n, placed[n]+"/p.png")
	cp, ctag := prev(c, placed[c]+"/p.png")
	if bytes.Equal(np, cp) || greyPixels(t, np) <= greyPixels(t, cp) || ntag != "" || ctag == "" {
		t.Fatalf("previews: marked %d grey (tag %q), plain %d (tag %q)", greyPixels(t, np), ntag, greyPixels(t, cp), ctag)
	}

	// A zip of the shared folder: its PDF is marked.
	zb, _ := get(n, "/api/v1/files/zip?path="+url.QueryEscape(placed[n]))
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/a.pdf") {
			r, _ := f.Open()
			data, _ := io.ReadAll(r)
			r.Close()
			found = marked(t, data, "nurse")
		}
	}
	if !found {
		t.Fatal("the zip's PDF is not marked")
	}

	// Links: the nurse's link of their own file, under a policy marking
	// links, names the link; a clerk's link is as stored.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkLinks": true})
	lk := must(t, n.do("POST", "/api/v1/shares", map[string]any{"path": "/Mine/own.pdf", "type": "link"}), 201)
	token, linkID := lk.body["token"].(string), int64(lk.body["id"].(float64))
	visitor := e.client()
	lb, _ := get(visitor, "/api/v1/public/"+token+"/content?download=true")
	if !marked(t, lb, "Public link "+itoa(linkID)) {
		t.Fatalf("the link's copy: %q", pdfText(t, lb))
	}
	if r := must(t, n.do("GET", "/api/v1/shares?path="+url.QueryEscape("/Mine/own.pdf"), nil), 200); !strings.Contains(string(r.raw), `"downloadCount":1`) {
		t.Fatalf("the marked download is counted once: %s", r.raw)
	}
	// Views are no longer marked under this policy.
	if b := content(n, placed[n]+"/a.pdf"); !bytes.Equal(b, doc) {
		t.Fatal("views marked under a links-only policy")
	}
	must(t, c.putBytes("/Out/c.pdf", doc), 200)
	ct := must(t, c.do("POST", "/api/v1/shares", map[string]any{"path": "/Out/c.pdf", "type": "link"}), 201).body["token"].(string)
	if b, _ := get(visitor, "/api/v1/public/"+ct+"/content"); !bytes.Equal(b, doc) {
		t.Fatal("a link of someone outside the group was marked")
	}

	// End to end: sealed bytes (their header, under the random names
	// end-to-end files have) are handed out as they are, never refused.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkViews": true, "watermarkLinks": true})
	must(t, o.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Sealed", "e2ee": true}), 201)
	sealed := []byte(sealedHead + "%PDF-1.7 sealed bytes the server cannot read")
	must(t, o.putBytes("/Sealed/0123456789abcdef0123456789abcdef", sealed), 200)
	ssid := int64(must(t, o.do("POST", "/api/v1/shares", map[string]any{"path": "/Sealed", "type": "user", "withId": nurse.ID, "permissions": 1}), 201).body["id"].(float64))
	sp := must(t, n.do("POST", "/api/v1/shares/"+itoa(ssid)+"/place", nil), 200).body["path"].(string)
	if b := content(n, sp+"/0123456789abcdef0123456789abcdef"); !bytes.Equal(b, sealed) {
		t.Fatal("an end-to-end file was changed")
	}
}

// TestWatermarkOffice: under a policy marking views with Office's switch,
// a member's document opened view only is in secure view with their name
// and the time (as the PDFs' mark); editing it, and people outside the
// group, are not; without the Office switch nothing changes in Office.
func TestWatermarkOffice(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("root", true, "user")
	al := o.user("alice", false, "user")
	o.user("bob", false, "user")
	ward := groupID(t, o.env, "Ward 4")
	if err := o.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, al.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin, a, b := o.client(), o.client(), o.client()
	must(t, admin.signin("root", pw), 200)
	must(t, a.signin("alice", pw), 200)
	must(t, b.signin("bob", pw), 200)
	aid := upload(t, a, "/a.docx", "a")
	bid := upload(t, b, "/b.docx", "b")
	secure := func(c *client, id int64, mode string) (bool, string) {
		_, s := o.open(t, c, id, mode)
		return s["secure"] == true, s["fields"].(map[string]any)["docs_api_config"].(string)
	}
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkViews": true})
	if on, _ := secure(a, aid, "view"); on {
		t.Fatal("secure view without the Office switch")
	}
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkViews": true, "watermarkOffice": true})
	on, cfg := secure(a, aid, "view")
	if !on || !strings.Contains(cfg, `"text":"alice"`) || !strings.Contains(cfg, `"text":"20`) || !strings.Contains(cfg, ` UTC"`) || !strings.Contains(cfg, `"download":false`) {
		t.Fatalf("view only under the policy: %v %s", on, cfg)
	}
	if on, _ := secure(a, aid, "edit"); on {
		t.Fatal("secure view while editing")
	}
	if on, _ := secure(b, bid, "view"); on {
		t.Fatal("secure view outside the group")
	}
}
