package httpapi_test

import (
	"encoding/json"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/config"
	"hearth/internal/httpapi"
)

// noteMux is a ServeMux that also notes every pattern put on it, so a
// test can list the routes the API serves (net/http's mux lists none).
type noteMux struct {
	*http.ServeMux
	patterns []string
}

func (m *noteMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, h)
}

// outsideAPI are the routes httpapi serves beyond Prefix, each a
// protocol with its own published shape rather than Hearth's API: they
// are left out of the OpenAPI document on purpose. A new one is added
// here with its reason, or moved under the API.
var outsideAPI = map[string]string{
	"/ocm-provider":    "Open Cloud Mesh discovery (OCM's own specification)",
	"/.well-known/ocm": "Open Cloud Mesh discovery (OCM's own specification)",
	"/ocm/":            "Open Cloud Mesh shares and notifications from other servers, and connected servers' searches for people (internal/ocm, internal/shares)",
	"/.well-known/apple-app-site-association": "Apple's association file for the native apps",
	"/.well-known/assetlinks.json":            "Android's association file for the native apps",
	"/app-install/":                           "iOS's ad hoc installer (manifest.plist and the IPA)",
}

// docRoutes builds the API on a noteMux, with the routes the server
// mounts beside it (SCIM, OCM, the native apps' files), and its OpenAPI
// document.
func docRoutes(t *testing.T) (*noteMux, *huma.OpenAPI) {
	t.Helper()
	mux := &noteMux{ServeMux: http.NewServeMux()}
	api := httpapi.New(mux, httpapi.Deps{Config: &config.Config{}, Log: slog.Default()})
	api.MountSCIM(mux)
	api.MountOCM(mux)
	api.MountNativeApps(mux)
	return mux, httpapi.Document()
}

// operations is every operation in the document by method and path.
func operations(doc *huma.OpenAPI) map[string]*huma.Operation {
	out := map[string]*huma.Operation{}
	for path, item := range doc.Paths {
		for method, op := range map[string]*huma.Operation{"GET": item.Get, "POST": item.Post, "PUT": item.Put,
			"PATCH": item.Patch, "DELETE": item.Delete, "HEAD": item.Head, "OPTIONS": item.Options} {
			if op != nil {
				out[method+" "+path] = op
			}
		}
	}
	return out
}

var pathParam = regexp.MustCompile(`\{([^}.]+)(\.\.\.)?\}`)

// TestEveryRouteDocumented walks the routes the API puts on its mux and
// holds them to the OpenAPI document both ways: every route under
// /api/v1 is an operation in the document (a route mounted by hand
// beside Huma, as SCIM's, has to be written into it), and every
// operation in the document is served at its path. Each operation also
// states how it is signed (security, with schemes the document
// defines), its access rule, a summary and a tag, and a 200 or 206
// answer says its media type.
func TestEveryRouteDocumented(t *testing.T) {
	mux, doc := docRoutes(t)
	ops := operations(doc)

	served := 0
	for _, p := range mux.patterns {
		method, path, ok := strings.Cut(p, " ")
		if !ok {
			method, path = "", p
		}
		rel, inAPI := strings.CutPrefix(path, httpapi.Prefix)
		if !inAPI {
			known := false
			for pre := range outsideAPI {
				known = known || strings.HasPrefix(path, pre)
			}
			if !known {
				t.Errorf("%s is served outside %s and is not in outsideAPI", p, httpapi.Prefix)
			}
			continue
		}
		// Huma's own copies of the document.
		if strings.HasPrefix(rel, "/openapi") {
			continue
		}
		if method == "" {
			t.Errorf("%s answers every method: an API route names its method", p)
			continue
		}
		if ops[method+" "+rel] == nil {
			t.Errorf("%s is served but missing from the OpenAPI document", p)
		}
		served++
	}

	keys := make([]string, 0, len(ops))
	for k := range ops {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		op := ops[k]
		method, path, _ := strings.Cut(k, " ")
		url := httpapi.Prefix + pathParam.ReplaceAllStringFunc(path, func(m string) string {
			if strings.HasSuffix(m, "...}") {
				return "a/b"
			}
			return "1"
		})
		if _, pat := mux.Handler(httptest.NewRequest(method, url, nil)); pat != method+" "+httpapi.Prefix+path {
			t.Errorf("%s is in the document but %s is answered by %q", k, url, pat)
		}
		if op.Security == nil {
			t.Errorf("%s states no security (an open operation states an empty list)", k)
		}
		for _, req := range op.Security {
			for name := range req {
				if doc.Components.SecuritySchemes[name] == nil {
					t.Errorf("%s names the security scheme %q, which the document does not define", k, name)
				}
			}
		}
		if a, _ := op.Extensions["x-access"].(string); a == "" {
			t.Errorf("%s has no x-access", k)
		}
		if op.Summary == "" || len(op.Tags) == 0 {
			t.Errorf("%s has no summary or no tag", k)
		}
		for _, code := range []string{"200", "206"} {
			if r := op.Responses[code]; r != nil && len(r.Content) == 0 {
				t.Errorf("%s answers %s with no media type", k, code)
			}
		}
	}
	if served < 500 {
		t.Fatalf("only %d routes under %s noted: is the API built on the mux given?", served, httpapi.Prefix)
	}
	t.Logf("%d routes, %d operations", served, len(ops))
}

// contractSkip are the operations the contract test does not call with
// a browser's session: they answer someone else (an office engine, the
// sync clients, a reverse proxy, a sign-in in progress) or stream for
// as long as the connection stays open.
var contractSkip = []string{"wopi", "engine", "sync", "sync-open", "sync-hello", "sync-register", "mail-console-gate",
	"pending", "setup", "sign-link", "provider-post", "web-ticket"}

// hasScheme says whether one of an operation's ways of signing is name.
func hasScheme(op *huma.Operation, name string) bool {
	return slices.ContainsFunc(op.Security, func(req map[string][]string) bool { _, ok := req[name]; return ok })
}

// TestAPIContract calls every operation that takes no path parameter and
// no required query parameter with GET, signed in as an admin's browser,
// and checks the answer against the OpenAPI document: its status is one
// the operation lists (or an error, in the ApiError shape), its media
// type is one listed, and a JSON body validates against the schema
// (types, required fields, no fields the schema lacks, [] never null).
// The same operations are then called with each other way of signing,
// and an operation must take exactly the ways its security lists: an
// app password only where appPassword is listed, the app's Bearer
// session where appSession is, nothing where the list is not empty.
func TestAPIContract(t *testing.T) {
	e := newEnv(t)
	e.user("ada", true, "user")
	browser := e.client()
	must(t, browser.signin("ada", pw), 200)
	app := e.appClient()
	must(t, app.signin("ada", pw), 200)
	ap := must(t, browser.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "contract", "scope": "dav"}), 200)
	device := e.client()
	device.origin, device.basic = "", []string{"ada", ap.body["secret"].(string)}
	anon := e.client()
	for _, c := range []*client{browser, app, device, anon} {
		c.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}

	doc := httpapi.Document()
	reg := doc.Components.Schemas
	ops := operations(doc)
	keys := make([]string, 0, len(ops))
	for k := range ops {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	checked, bodies := 0, 0
	for _, k := range keys {
		op := ops[k]
		method, path, _ := strings.Cut(k, " ")
		access, _ := op.Extensions["x-access"].(string)
		if method != "GET" || strings.Contains(path, "{") || slices.Contains(contractSkip, access) ||
			strings.HasPrefix(path, "/scim/") || slices.ContainsFunc(op.Parameters, func(p *huma.Param) bool { return p.Required }) {
			continue
		}
		if r := op.Responses["200"]; r != nil && r.Content["text/event-stream"] != nil {
			continue
		}
		url := httpapi.Prefix + path
		r := browser.do(method, url, nil)
		bodies += checkAnswer(t, reg, k, op, r)
		checked++

		// The other ways of signing.
		open := len(op.Security) == 0
		if r := anon.do(method, url, nil); !open && r.status != 401 && r.status != 403 {
			t.Errorf("%s with no credentials: %d, but its security is %v", k, r.status, op.Security)
		}
		r = device.do(method, url, nil)
		refused := r.status == 401 || r.code() == "browser_only"
		switch {
		case open:
		case hasScheme(op, "appPassword") && refused:
			t.Errorf("%s lists appPassword but refused one: %d %s", k, r.status, r.raw)
		case !hasScheme(op, "appPassword") && !refused && r.status != 403:
			t.Errorf("%s does not list appPassword but took one: %d", k, r.status)
		}
		if hasScheme(op, "appSession") {
			if r := app.do(method, url, nil); r.status == 401 || r.code() == "app_only" {
				t.Errorf("%s lists appSession but refused the app's session: %d %s", k, r.status, r.raw)
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only %d operations called", checked)
	}
	t.Logf("%d operations called, %d JSON bodies validated", checked, bodies)
}

// checkAnswer holds one answer to its operation's document; it says
// whether a JSON body was validated.
func checkAnswer(t *testing.T, reg huma.Registry, k string, op *huma.Operation, r resp) int {
	t.Helper()
	code := strconv.Itoa(r.status)
	want := op.Responses[code]
	if want == nil {
		if r.status < 400 {
			t.Errorf("%s answered %d, which the document does not list: %.300s", k, r.status, r.raw)
			return 0
		}
		want = op.Responses["default"]
		if want == nil {
			t.Errorf("%s answered %d and lists no error answer", k, r.status)
			return 0
		}
	}
	if len(want.Content) == 0 {
		if len(r.raw) > 0 && r.status != http.StatusNoContent && r.status/100 != 3 {
			t.Errorf("%s answered %d with a body the document does not describe: %.200s", k, r.status, r.raw)
		}
		return 0
	}
	ct, _, _ := mime.ParseMediaType(r.header.Get("Content-Type"))
	var mt *huma.MediaType
	for name, m := range want.Content {
		if name == ct || (strings.HasSuffix(name, "/*") && strings.HasPrefix(ct, strings.TrimSuffix(name, "*"))) {
			mt = m
		}
	}
	if mt == nil {
		t.Errorf("%s answered %d as %q, not a media type the document lists", k, r.status, ct)
		return 0
	}
	if (ct != "application/json" && ct != "application/problem+json") || mt.Schema == nil {
		return 0
	}
	var v any
	if err := json.Unmarshal(r.raw, &v); err != nil {
		t.Errorf("%s answered %d with JSON that does not parse: %v", k, r.status, err)
		return 0
	}
	res := &huma.ValidateResult{}
	huma.Validate(reg, mt.Schema, huma.NewPathBuffer([]byte{}, 0), huma.ModeReadFromServer, v, res)
	for _, err := range res.Errors {
		t.Errorf("%s answered %d against its schema: %v", k, r.status, err)
	}
	return 1
}
