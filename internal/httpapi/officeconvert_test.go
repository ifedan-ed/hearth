package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/office"
	"hearth/internal/pdfengine/pdftest"
)

// Office files to PDF go through Hearth Office (internal/office,
// convert.go). These tests stand in for the engine's server: its
// ConvertService, which fetches the source from Hearth by a one-use
// address and is signed with the engine's JWT secret. The real engine is
// tried by TestConvertToPDFRealEngine and by web/e2e/pdf.spec.ts, with
// scripts/office-engines.sh.

const convertSecret = "a-test-jwt-secret-of-at-least-32-chars"

// convertEngine is a stand-in for an office engine's converter.
type convertEngine struct {
	srv *httptest.Server
	// pdf is what a conversion answers with.
	pdf []byte
	mu  sync.Mutex
	// polls counts the requests per job key: the first answers "under
	// way", the next "done", as the real engine does for slow files.
	polls map[string]int
	// fetched is the source each job read from Hearth (its status when
	// the read was refused).
	fetched map[string]string
	// Run after dispatch, before the engine asks Hearth for the bytes.
	beforeFetch func() resp
	// errCode, when set, is the engine error every conversion ends in.
	errCode int
	// cut breaks the finished PDF off half way.
	cut bool
}

func newConvertEngine(t *testing.T) *convertEngine {
	t.Helper()
	ce := &convertEngine{polls: map[string]int{}, fetched: map[string]string{}}
	ce.srv = httptest.NewServer(http.HandlerFunc(ce.serve(t)))
	t.Cleanup(ce.srv.Close)
	return ce
}

func (ce *convertEngine) serve(t *testing.T) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/hosting/discovery":
			fmt.Fprintf(w, `<?xml version="1.0"?><wopi-discovery><net-zone name="external-http"><app name="Word"><action name="edit" ext="docx" urlsrc="http://%s/edit?"/></app></net-zone></wopi-discovery>`, r.Host)
		case r.URL.Path == "/converter":
			ce.convert(t, w, r)
		case strings.HasPrefix(r.URL.Path, "/cache/files/"):
			if r.URL.Query().Get("md5") != "x" {
				http.Error(w, "no", http.StatusForbidden)
				return
			}
			ce.mu.Lock()
			cut := ce.cut
			ce.mu.Unlock()
			if cut {
				w.Header().Set("Content-Length", fmt.Sprint(len(ce.pdf)))
				_, _ = w.Write(ce.pdf[:len(ce.pdf)/2])
				return
			}
			_, _ = w.Write(ce.pdf)
		default:
			http.NotFound(w, r)
		}
	}
}

// convert is ConvertService: the JWT checked as the real engine does
// (HS256 over the body, in the Authorization header), the source fetched
// from the address Hearth gave, then "under way" once and "done" with an
// address on a host that is not the engine's, which Hearth must not
// follow.
func (ce *convertEngine) convert(t *testing.T, w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(convertSecret), nil },
		jwt.WithValidMethods([]string{"HS256"})); err != nil || claims["url"] != body["url"] || claims["key"] != body["key"] {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": -8})
		return
	}
	if body["outputtype"] != "pdf" || body["async"] != true {
		t.Errorf("convert request: %s", raw)
	}
	key := body["key"].(string)
	ce.mu.Lock()
	ce.polls[key]++
	n := ce.polls[key]
	before := ce.beforeFetch
	code := ce.errCode
	ce.mu.Unlock()
	if n == 1 {
		if before != nil {
			if change := before(); change.status != 200 {
				t.Errorf("change before conversion: %d %s", change.status, change.raw)
			}
		}
		res, err := http.Get(body["url"].(string))
		got := ""
		if err == nil {
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			got = string(b)
			if res.StatusCode != 200 {
				got = fmt.Sprint(res.StatusCode)
			}
		}
		ce.mu.Lock()
		ce.fetched[key] = got
		ce.mu.Unlock()
		if got == "" || len(got) == 3 {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": -4})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"endConvert": false, "percent": 50})
		return
	}
	if code != 0 {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": code})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"endConvert": true, "percent": 100,
		"fileUrl": "http://elsewhere.invalid/cache/files/data/" + key + "/output.pdf?md5=x&filename=out.pdf"})
}

// Both the Space reader and Convert to PDF receive the same public
// status, code and safe message after the engine has fetched the source.
func (ce *convertEngine) checkErrors(t *testing.T, run func() resp) {
	t.Helper()
	for _, tc := range []struct {
		reply   int
		status  int
		code    string
		message string
	}{
		{-5, 422, "convert_protected", office.ErrConvertProtected.Message},
		{-6, 502, "convert_engine", office.ErrConvertEngine.Message},
		{-9, 422, "convert_failed", office.ErrConvertFailed.Message},
		{-10, 413, "convert_too_large", office.ErrConvertTooLarge.Message},
	} {
		ce.mu.Lock()
		ce.errCode = tc.reply
		ce.mu.Unlock()
		r := run()
		if r.status != tc.status || r.code() != tc.code || r.body["message"] != tc.message {
			t.Errorf("ConvertService error %d returned %d %q %q, want %d %q %q",
				tc.reply, r.status, r.code(), r.body["message"], tc.status, tc.code, tc.message)
		}
	}
	ce.mu.Lock()
	ce.errCode = 0
	ce.mu.Unlock()
}

// convertEnv is Hearth with the PDF engine and the given JWT secret, and
// a stand-in engine.
func convertEnv(t *testing.T, secret string) (*env, *convertEngine) {
	t.Helper()
	engine := os.Getenv("TEST_PDF_ENGINE")
	if engine == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	e := newEnv(t, func(c *config.Config) {
		c.PDF = config.PDF{Engine: engine, Limiter: jailtest.Program(t), Workers: 2, Timeout: 2 * time.Minute, MemoryMB: 2048}
		c.Office.JWTSecret = secret
	})
	return e, newConvertEngine(t)
}

// useEngine switches Office on or off and points it at an engine (its
// addresses both internal), with Hearth's own address for it and an
// address list.
func (e *env) useEngine(t *testing.T, on bool, internal, wopi string, allow []string) {
	t.Helper()
	if _, err := e.app.Office.Configure(context.Background(), on, office.EngineAddrs{URL: internal, InternalURL: internal}, wopi, allow); err != nil {
		t.Fatal(err)
	}
}

func bootConverts(t *testing.T, c *client) bool {
	t.Helper()
	me := must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	p, _ := me.body["pdf"].(map[string]any)
	return p["convert"] == true
}

func fileID(t *testing.T, c *client, p string) int64 {
	t.Helper()
	return pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(p), nil), 200).body["id"])
}

// A conversion must read the same approved bytes as Download even after
// several drafts and thinning, without creating an item in the library.
func TestSpaceOfficeReader(t *testing.T) {
	w := newSpaceWorld(t, func(c *config.Config) { c.Office.JWTSecret = convertSecret })
	ce := newConvertEngine(t)
	ce.pdf = []byte("%PDF-stand-in")
	w.e.useEngine(t, true, ce.srv.URL, w.e.base, nil)
	lib := must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{
		"title": "Review", "contentApproval": true, "showInFiles": false,
	}), 201)
	base := w.base + "/libraries/" + itoa(num(t, lib.body, "id"))
	file := base + "/content?path=/policy.docx"
	view := file + "&asPdf=1"
	must(t, w.member.do("PUT", file, []byte("first draft")), 200)
	must(t, w.visitor.do("GET", view, nil), 404)
	must(t, w.owner.do("POST", base+"/approve", map[string]any{"path": "/policy.docx", "on": true}), 200)
	for _, draft := range []string{"second draft", "third draft", "fourth draft"} {
		must(t, w.member.do("PUT", file, []byte(draft)), 200)
	}
	must(t, w.stranger.do("GET", view, nil), 404)
	for c, want := range map[*client]string{w.visitor: "first draft", w.member: "fourth draft"} {
		doc := must(t, c.do("GET", base+"/doc?path=/policy.docx", nil), 200)
		if got := num(t, doc.body, "size"); got != int64(len(want)) {
			t.Errorf("metadata size %d, want %d", got, len(want))
		}
		r := must(t, c.do("GET", view, nil), 200)
		if string(r.raw) != string(ce.pdf) || r.header.Get("Content-Type") != "application/pdf" {
			t.Fatalf("rendition: %s %s", r.header, r.raw)
		}
		ce.mu.Lock()
		if len(ce.fetched) != 1 {
			t.Errorf("expected one conversion, got %d", len(ce.fetched))
		}
		for key, got := range ce.fetched {
			if got != want {
				t.Errorf("engine read %q, want %q", got, want)
			}
			delete(ce.fetched, key)
		}
		ce.mu.Unlock()
	}
	if items := list(must(t, w.owner.do("GET", base+"?path=/", nil), 200), "items"); len(items) != 1 {
		t.Fatalf("view created a file: %v", items)
	}
	// A dispatched conversion must neither switch to a new approval nor
	// retain access after the reader loses their library grant.
	for _, change := range []func() resp{
		func() resp {
			return w.owner.do("POST", base+"/approve", map[string]any{"path": "/policy.docx", "on": true})
		},
		func() resp {
			return w.owner.do("PUT", w.base+"/permissions", map[string]any{
				"object": map[string]any{"kind": "library", "id": lib.body["id"]},
				"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}},
			})
		},
	} {
		ce.mu.Lock()
		ce.beforeFetch = change
		ce.mu.Unlock()
		must(t, w.visitor.do("GET", view, nil), 502)
		ce.mu.Lock()
		if len(ce.fetched) != 1 {
			t.Errorf("expected a refused fetch, got %d fetches", len(ce.fetched))
		}
		for key, got := range ce.fetched {
			if got != "404" {
				t.Errorf("stale conversion fetched %q, want 404", got)
			}
			delete(ce.fetched, key)
		}
		ce.mu.Unlock()
	}
	// The visitor has lost access. The owner still has the library grant.
	ce.mu.Lock()
	ce.beforeFetch = nil
	ce.mu.Unlock()
	ce.checkErrors(t, func() resp { return w.owner.do("GET", view, nil) })
}

// A reader who stops reading a library file's PDF holds none of the
// engine's two places, and an engine that breaks off is an error, not a
// PDF cut short.
func TestSpaceOfficeReaderSlow(t *testing.T) {
	w := newSpaceWorld(t, func(c *config.Config) { c.Office.JWTSecret = convertSecret })
	ce := newConvertEngine(t)
	// More than the connections' own buffers hold.
	ce.pdf = append([]byte("%PDF-"), make([]byte, 32<<20)...)
	w.e.useEngine(t, true, ce.srv.URL, w.e.base, nil)
	lib := must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Slow", "showInFiles": false}), 201)
	file := w.base + "/libraries/" + itoa(num(t, lib.body, "id")) + "/content?path=/plan.docx"
	must(t, w.member.do("PUT", file, []byte("a plan")), 200)
	for range 2 {
		res, err := w.member.hc.Get(w.e.base + file + "&asPdf=1")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || res.ContentLength != int64(len(ce.pdf)) {
			t.Fatalf("status %d, length %d of %d", res.StatusCode, res.ContentLength, len(ce.pdf))
		}
	}
	// Without a free place this waits a minute and is refused.
	if r := must(t, w.member.do("GET", file+"&asPdf=1", nil), 200); len(r.raw) != len(ce.pdf) {
		t.Fatalf("%d bytes of %d", len(r.raw), len(ce.pdf))
	}
	ce.mu.Lock()
	ce.cut = true
	ce.mu.Unlock()
	if r := w.member.do("GET", file+"&asPdf=1", nil); r.status < 500 {
		t.Fatalf("an engine that broke off: %d, %d bytes", r.status, len(r.raw))
	}
}

func TestConvertToPDFThroughHearthOffice(t *testing.T) {
	e, ce := convertEnv(t, convertSecret)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	newPDF(t, c, "/", "Made", "Converted by the engine.")
	ce.pdf = download(t, c, "/Made.pdf")
	c.putBytes("/Docs/report.docx", []byte("DOCX-BYTES"))
	id := fileID(t, c, "/Docs/report.docx")

	// Office off: no conversion, said plainly.
	e.useEngine(t, false, ce.srv.URL, e.base, nil)
	if bootConverts(t, c) {
		t.Fatal("boot says convert with Office off")
	}
	if r := must(t, c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": id}), 503); r.code() != "convert_off" {
		t.Fatal(r.raw)
	}

	// Hearth Office: the source fetched by its one-use address, the PDF
	// read from the engine's internal address (not the host it named).
	e.useEngine(t, true, ce.srv.URL, e.base, nil)
	if !bootConverts(t, c) {
		t.Fatal("boot does not say convert")
	}
	r := must(t, c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": id}), 200)
	if r.body["name"] != "report.pdf" || !strings.Contains(pdftest.Text(t, download(t, c, "/Docs/report.pdf")), "Converted by the engine.") {
		t.Fatalf("convert: %s", r.raw)
	}
	var key string
	for k, got := range ce.fetched {
		key = k
		if got != "DOCX-BYTES" {
			t.Fatalf("the engine read %q", got)
		}
	}
	if ce.polls[key] != 2 {
		t.Fatalf("polls: %v", ce.polls)
	}
	// The source address is gone once the conversion ended; a made-up
	// key is refused.
	for _, k := range []string{key, strings.Repeat("A", 32)} {
		if res, err := http.Get(e.base + "/api/v1/office/convert/" + k); err != nil || res.StatusCode != 401 {
			t.Fatalf("source %s: %v %v", k, res.StatusCode, err)
		}
	}

	ce.checkErrors(t, func() resp {
		return c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": id})
	})

	// Not an office file.
	c.put("/Docs/photo.png", "x")
	if r := must(t, c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": fileID(t, c, "/Docs/photo.png")}), 422); r.code() != "not_office" {
		t.Fatal(r.raw)
	}

	// The source is refused to an address the WOPI settings do not
	// allow: the engine cannot read it, and the person is told.
	e.useEngine(t, true, ce.srv.URL, e.base, []string{"10.99.0.0/16"})
	if r := must(t, c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": id}), 502); r.code() != "convert_engine" {
		t.Fatal(r.raw)
	}
	refused := false
	for _, got := range ce.fetched {
		refused = refused || got == "403"
	}
	if !refused {
		t.Fatalf("fetched: %v", ce.fetched)
	}
}

// Without the engine's JWT secret Hearth Office cannot be asked, so
// conversion is off.
func TestConvertToPDFNeedsTheSecret(t *testing.T) {
	e, ce := convertEnv(t, "")
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	e.useEngine(t, true, ce.srv.URL, e.base, nil)
	c.put("/a.docx", "x")
	if bootConverts(t, c) {
		t.Fatal("boot says convert without the secret")
	}
	if r := must(t, c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": fileID(t, c, "/a.docx")}), 503); r.code() != "convert_off" {
		t.Fatal(r.raw)
	}
}

// The real engine, when scripts/office-engines.sh has started it
// (TEST_OFFICE_URL, TEST_OFFICE_JWT_SECRET, and TEST_OFFICE_RELAY: the
// address on its network's gateway where this test listens and relays to
// its Hearth, which listens on 127.0.0.1 only): a document, a workbook, a
// presentation and an OpenDocument text, read back from the PDFs it made.
func TestConvertToPDFRealEngine(t *testing.T) {
	ho, secret, relay := os.Getenv("TEST_OFFICE_URL"), os.Getenv("TEST_OFFICE_JWT_SECRET"), os.Getenv("TEST_OFFICE_RELAY")
	if ho == "" || secret == "" || relay == "" {
		t.Skip("TEST_OFFICE_URL, TEST_OFFICE_JWT_SECRET and TEST_OFFICE_RELAY not set (scripts/office-engines.sh)")
	}
	e, _ := convertEnv(t, secret)
	ln, err := net.Listen("tcp", relay)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	target := "127.0.0.1" + strings.TrimPrefix(e.base, "http://localhost")
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				h, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer h.Close()
				go func() { _, _ = io.Copy(h, c) }()
				_, _ = io.Copy(c, h)
			}()
		}
	}()
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	// name: the words the PDF must hold at least.
	docs := map[string]int{"word-sample.docx": 20, "excel-sample.xlsx": 30, "powerpoint-sample.pptx": 30, "libreoffice-document.odt": 500}
	for name := range docs {
		b, err := os.ReadFile("../officerepair/testdata/originals/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if r := c.putBytes("/"+name, b); r.status >= 300 {
			t.Fatalf("upload %s: %d", name, r.status)
		}
	}
	e.useEngine(t, true, ho, "http://"+relay, nil)
	for name, least := range docs {
		started := time.Now()
		r := must(t, c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": fileID(t, c, "/"+name)}), 200)
		took := time.Since(started)
		got := pdftest.Text(t, download(t, c, r.body["path"].(string)))
		t.Logf("%s: %s, %d words", name, took.Round(time.Millisecond), len(strings.Fields(got)))
		if len(strings.Fields(got)) < least {
			t.Fatalf("%s: %q", name, got)
		}
	}
}
