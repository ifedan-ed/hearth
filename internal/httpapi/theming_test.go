package httpapi_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"hearth/internal/theming"
)

// get fetches a page or file as the client, returning its body.
func (c *client) get(path string) (*http.Response, string) {
	c.e.t.Helper()
	res, err := c.hc.Get(c.e.base + path)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func tinyPNG() []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	return b.Bytes()
}

// Theming end to end: the admins' settings and images, a person's own
// appearance, what the page and the Nextcloud apps get, and who may
// change what.
func TestTheming(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("ada", false, "user")
	admin, ada, nobody := e.client(), e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)

	// The defaults are stored values, shown as they are.
	in := must(t, admin.do("GET", "/api/v1/theming", nil), 200).body
	if in["name"] != "Hearth" || in["primary"] != "#0082c9" || in["backgroundKind"] != "default" || in["userTheming"] != true {
		t.Fatalf("defaults: %v", in)
	}
	// A default instance's page links no theme stylesheet.
	if _, page := ada.get("/"); strings.Contains(page, "theme.css") {
		t.Fatal("default page links a theme stylesheet")
	}

	// The sign-in design: the split by default, one of three, nothing else.
	if in["signinDesign"] != "split" {
		t.Fatalf("default sign-in design: %v", in["signinDesign"])
	}
	in["signinDesign"] = "mesh"
	must(t, admin.do("PUT", "/api/v1/theming", in), 422)
	for _, d := range []string{"card", "photo", "split"} {
		in["signinDesign"] = d
		if got := must(t, admin.do("PUT", "/api/v1/theming", in), 200).body["signinDesign"]; got != d {
			t.Fatalf("sign-in design %s saved as %v", d, got)
		}
	}

	// Only admins change the instance; nobody signed out reads it.
	must(t, ada.do("PUT", "/api/v1/theming", in), 403)
	must(t, nobody.do("GET", "/api/v1/theming", nil), 401)
	in["primary"] = "#2E7D32;}"
	if r := admin.do("PUT", "/api/v1/theming", in); r.status != 422 {
		t.Fatalf("bad colour accepted: %d %s", r.status, r.raw)
	}
	in["primary"], in["name"], in["slogan"] = "#2e7d32", "Taylor Cloud", "Our files"
	in["imprintUrl"] = "javascript:alert(1)"
	if r := admin.do("PUT", "/api/v1/theming", in); r.status != 422 {
		t.Fatalf("bad link accepted: %d", r.status)
	}
	in["imprintUrl"] = "https://example.org/imprint"
	must(t, admin.do("PUT", "/api/v1/theming", in), 200)

	// Images: a PNG is taken, anything else refused; served cached and
	// sandboxed; an SVG with script never runs.
	must(t, admin.do("PUT", "/api/v1/theming/images/logo", []byte("not an image")), 422)
	up := must(t, admin.do("PUT", "/api/v1/theming/images/logo", tinyPNG()), 200).body
	v := up["images"].(map[string]any)["logo"].(string)
	res, _ := nobody.get("/api/v1/theming/images/logo?v=" + v)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("logo: %d %v", res.StatusCode, res.Header)
	}
	must(t, admin.do("PUT", "/api/v1/theming/images/favicon", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)), 200)
	// Kept sanitised (the script is gone) and still served sandboxed.
	if res, body := nobody.get("/api/v1/theming/images/favicon?v=x"); !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") ||
		res.Header.Get("Content-Type") != "image/svg+xml" || strings.Contains(body, "script") || !strings.Contains(body, "<svg") {
		t.Fatalf("svg: %v %s", res.Header, body)
	}
	// Something that is not a well-formed SVG is refused.
	must(t, admin.do("PUT", "/api/v1/theming/images/favicon", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><g>`)), 422)
	// A background image must exist before it is chosen.
	in["backgroundKind"] = "image"
	must(t, admin.do("PUT", "/api/v1/theming", in), 422)
	in["backgroundKind"] = "default"

	// Signed out: the page and the sign-in data carry the instance's look.
	_, page := nobody.get("/")
	for _, want := range []string{`/api/v1/theming/theme.css?v=`, `<link rel="icon" href="/api/v1/theming/images/favicon?v=`, `"name":"Taylor Cloud"`, `"slogan":"Our files"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %s:\n%s", want, page)
		}
	}
	_, css := nobody.get("/api/v1/theming/theme.css?v=1")
	if !strings.Contains(css, "--brand:#2e7d32") || !strings.Contains(css, "--accent-text:#ffffff") {
		t.Fatalf("css: %s", css)
	}

	// The Nextcloud apps' capabilities.
	caps := must(t, nobody.do("GET", "/ocs/v1.php/cloud/capabilities?format=json", nil), 200).body
	th := caps["ocs"].(map[string]any)["data"].(map[string]any)["capabilities"].(map[string]any)["theming"].(map[string]any)
	if th["name"] != "Taylor Cloud" || th["color"] != "#2e7d32" || th["url"] != e.base ||
		!strings.Contains(th["logo"].(string), "/api/v1/theming/images/logo?v="+v) || th["background-default"] != true {
		t.Fatalf("capabilities: %v", th)
	}

	// A person's own appearance: theme, font and colour, on their pages only.
	mine := must(t, ada.do("GET", "/api/v1/me/theming", nil), 200).body
	if mine["theme"] != "system" || mine["primary"] != "instance" {
		t.Fatalf("personal defaults: %v", mine)
	}
	mine["theme"], mine["dyslexiaFont"], mine["primary"] = "dark-contrast", true, "#6a1b9a"
	must(t, ada.do("PUT", "/api/v1/me/theming", mine), 200)
	_, page = ada.get("/files")
	if !strings.Contains(page, `data-theme="dark-contrast" data-font="dyslexia"`) {
		t.Fatalf("personal theme not on the page: %s", page[:200])
	}
	if _, css := ada.get("/api/v1/theming/theme.css?v=2"); !strings.Contains(css, "--brand:#6a1b9a") {
		t.Fatalf("personal css: %s", css)
	}
	if _, css := admin.get("/api/v1/theming/theme.css?v=2"); !strings.Contains(css, "--brand:#2e7d32") {
		t.Fatalf("someone else's colour leaked: %s", css)
	}
	mine["theme"] = "purple"
	must(t, ada.do("PUT", "/api/v1/me/theming", mine), 422)
	// A person's own background is retired: a page loaded before sends
	// it back with a save, which goes through and keeps nothing of it.
	mine["theme"], mine["background"], mine["hasImage"] = "light", "#123456", true
	if got := must(t, ada.do("PUT", "/api/v1/me/theming", mine), 200).body; got["background"] != nil || got["hasImage"] != nil {
		t.Fatalf("the retired background came back: %v", got)
	}
	delete(mine, "background")
	delete(mine, "hasImage")
	must(t, ada.do("PUT", "/api/v1/me/theming/background", tinyPNG()), 404)

	// The retired "App menu" setting: a page loaded before it went, or an
	// older client, still sends the field. The save goes through, nothing
	// is kept of it, and it is in no answer and not on the page.
	in["appMenu"] = "menu"
	if got := must(t, admin.do("PUT", "/api/v1/theming", in), 200).body; got["appMenu"] != nil {
		t.Fatalf("the retired app menu came back: %v", got["appMenu"])
	}
	delete(in, "appMenu")
	mine = must(t, ada.do("GET", "/api/v1/me/theming", nil), 200).body
	if _, has := mine["appMenu"]; has {
		t.Fatalf("personal theming still has the app menu: %v", mine)
	}
	mine["appMenu"] = "icons"
	if got := must(t, ada.do("PUT", "/api/v1/me/theming", mine), 200).body; got["appMenu"] != nil {
		t.Fatalf("the retired app menu came back: %v", got["appMenu"])
	}
	delete(mine, "appMenu")
	if _, page := ada.get("/files"); strings.Contains(page, "data-app-menu") {
		t.Fatal("the page still marks an app menu")
	}
	if me := must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body; me["theming"].(map[string]any)["appMenu"] != nil {
		t.Fatalf("boot still has the app menu: %v", me["theming"])
	}

	// The apps' order: Hearth's default as the migration wrote it, the
	// admins' change of it for everyone who has not made their own, a
	// person's own over it (order and hidden), another person untouched,
	// and reset back to the admins'.
	bootApps := func(c *client) (order, hidden []any) {
		a := must(t, c.do("GET", "/api/v1/auth/me", nil), 200).body["theming"].(map[string]any)["apps"].(map[string]any)
		return a["order"].([]any), a["hidden"].([]any)
	}
	ids := func(xs []any) string { return fmt.Sprint(xs) }
	if order, hidden := bootApps(ada); ids(order) != fmt.Sprint(theming.DefaultAppOrder) || len(hidden) != 0 {
		t.Fatalf("default apps: %v hidden %v", order, hidden)
	}
	if got := must(t, admin.do("GET", "/api/v1/theming", nil), 200).body["apps"].(map[string]any)["order"]; ids(got.([]any)) != fmt.Sprint(theming.DefaultAppOrder) {
		t.Fatalf("the admins' screen shows %v", got)
	}
	if a := must(t, ada.do("GET", "/api/v1/me/theming", nil), 200).body["apps"].(map[string]any); a["custom"] != false || len(a["order"].([]any)) != 0 {
		t.Fatalf("personal apps before any change: %v", a)
	}
	in["apps"] = map[string]any{"order": []string{"files", "home", "mail"}, "hidden": []string{"teams"}}
	must(t, admin.do("PUT", "/api/v1/theming", in), 200)
	for _, c := range []*client{ada, admin} {
		if order, hidden := bootApps(c); ids(order) != "[files home mail]" || ids(hidden) != "[teams]" {
			t.Fatalf("the admins' order not followed: %v hidden %v", order, hidden)
		}
	}
	mine = must(t, ada.do("GET", "/api/v1/me/theming", nil), 200).body
	mine["apps"] = map[string]any{"custom": true, "order": []string{"notes", "mail", "home"}, "hidden": []string{"mail"}}
	if got := must(t, ada.do("PUT", "/api/v1/me/theming", mine), 200).body["apps"].(map[string]any); got["custom"] != true || ids(got["order"].([]any)) != "[notes mail home]" {
		t.Fatalf("own apps as saved: %v", got)
	}
	if order, hidden := bootApps(ada); ids(order) != "[notes mail home]" || ids(hidden) != "[mail]" {
		t.Fatalf("own order: %v hidden %v", order, hidden)
	}
	if order, hidden := bootApps(admin); ids(order) != "[files home mail]" || ids(hidden) != "[teams]" {
		t.Fatalf("another person's apps changed: %v hidden %v", order, hidden)
	}
	// The page itself carries it, so the header is right at first paint.
	if _, page := ada.get("/"); !strings.Contains(page, `"apps":{"order":["notes","mail","home"],"hidden":["mail"]}`) {
		t.Fatal("the page does not carry the person's order")
	}
	for _, bad := range []map[string]any{
		{"custom": true, "order": []string{"mail", "mail"}, "hidden": []string{}},
		{"custom": true, "order": []string{"Mail"}, "hidden": []string{}},
		{"custom": true, "order": []string{}, "hidden": []string{"../x"}},
	} {
		mine["apps"] = bad
		must(t, ada.do("PUT", "/api/v1/me/theming", mine), 422)
	}
	// Reset: following the instance keeps no list of one's own.
	mine["apps"] = map[string]any{"custom": false, "order": []string{"notes"}, "hidden": []string{"mail"}}
	if got := must(t, ada.do("PUT", "/api/v1/me/theming", mine), 200).body["apps"].(map[string]any); got["custom"] != false || len(got["order"].([]any)) != 0 || len(got["hidden"].([]any)) != 0 {
		t.Fatalf("reset kept a list: %v", got)
	}
	if order, _ := bootApps(ada); ids(order) != "[files home mail]" {
		t.Fatalf("after reset: %v", order)
	}
	in["apps"] = map[string]any{"order": []string{"home", "home"}, "hidden": []string{}}
	must(t, admin.do("PUT", "/api/v1/theming", in), 422)
	in["apps"] = map[string]any{"order": theming.DefaultAppOrder, "hidden": []string{}}
	must(t, admin.do("PUT", "/api/v1/theming", in), 200)

	// Admins may keep people to the instance's colours.
	in["userTheming"] = false
	must(t, admin.do("PUT", "/api/v1/theming", in), 200)
	if _, css := ada.get("/api/v1/theming/theme.css?v=3"); !strings.Contains(css, "--brand:#2e7d32") {
		t.Fatalf("own colour despite the admins: %s", css)
	}
}
