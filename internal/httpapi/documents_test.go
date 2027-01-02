package httpapi_test

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
)

// documentsEnv is a Hearth with Typst (TEST_TYPST and its fonts); the
// tests skip without it.
func documentsEnv(t *testing.T) (*env, *client) {
	t.Helper()
	engine := os.Getenv("TEST_TYPST")
	if engine == "" {
		t.Skip("TEST_TYPST not set (scripts/fetch-typst.sh)")
	}
	e := newEnv(t, func(c *config.Config) {
		c.Typst = config.Typst{Engine: engine, Fonts: os.Getenv("TEST_TYPST_FONTS"), Jail: jailtest.Program(t), Workers: 2, Wait: 10 * time.Second, Threads: 2,
			Timeout: 30 * time.Second, MemoryMB: 1024, MaxInputMB: 16, MaxFiles: 100, MaxOutputMB: 32}
	})
	e.user("ann", false, "")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	return e, c
}

func put(t *testing.T, c *client, path, body string) int64 {
	t.Helper()
	r := must(t, c.do("PUT", "/api/v1/files/content?path="+url.QueryEscape(path), []byte(body)), 200)
	return int64(r.body["id"].(float64))
}

func TestDocumentExportAsThePerson(t *testing.T) {
	e, c := documentsEnv(t)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs/parts"}), 201)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Private"}), 201)
	put(t, c, "/Private/secret.txt", "ANN-PRIVATE")
	put(t, c, "/Docs/parts/one.typ", "Part one, from its own file.")
	id := put(t, c, "/Docs/report.typ", "= Report\n#include \"parts/one.typ\"\n#pagebreak()\nPage two.")

	// Download: a PDF of two pages, nothing saved.
	r := must(t, c.do("GET", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 200)
	if !bytes.HasPrefix(r.raw, []byte("%PDF-")) || r.header.Get("Content-Type") != "application/pdf" ||
		!strings.Contains(r.header.Get("Content-Disposition"), "report.pdf") {
		t.Fatalf("download: %s %q", r.header, r.raw[:min(20, len(r.raw))])
	}
	// Saved beside it, and again as a new version of the same PDF.
	s := must(t, c.do("POST", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 200).body
	if s["pages"].(float64) != 2 || s["file"].(map[string]any)["path"] != "/Docs/report.pdf" {
		t.Fatalf("save: %v", s)
	}
	// Changed first: the same source exported in the same second gives the
	// same bytes, and the same bytes are no new version (the test failed
	// on a quiet machine, where both exports fell in one second).
	put(t, c, "/Docs/report.typ", "= Report\n#include \"parts/one.typ\"\n#pagebreak()\nPage two, changed.")
	must(t, c.do("POST", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 200)
	if v := must(t, c.do("GET", "/api/v1/files/versions?path="+url.QueryEscape("/Docs/report.pdf"), nil), 200); !strings.Contains(string(v.raw), "\"id\"") {
		t.Fatalf("no version kept: %s", v.raw)
	}

	// Errors come back at their line.
	bad := put(t, c, "/Docs/bad.typ", "Fine\n#nosuch")
	b := must(t, c.do("GET", fmt.Sprintf("/api/v1/documents/%d/pdf", bad), nil), 422)
	if b.code() != "typst_error" || !strings.Contains(string(b.raw), `"line":2`) {
		t.Fatalf("error: %s", b.raw)
	}

	// The hostile cases through the API: nothing outside the folder is
	// read, whoever owns it.
	e.user("bob", false, "")
	bc := e.client()
	must(t, bc.signin("bob", pw), 200)
	put(t, bc, "/bob-secret.txt", "BOB-PRIVATE")
	for _, src := range []string{
		`#read("../Private/secret.txt")`, `#read("/Private/secret.txt")`, `#read("../../bob/files/bob-secret.txt")`,
		`#read("/../../../../bob-secret.txt")`, `#include "../Private/secret.txt"`, `#image("..//..//Private/secret.txt")`,
		`#read("/proc/self/environ")`, `#read("parts/../../Private/secret.txt")`,
	} {
		hid := put(t, c, "/Docs/evil.typ", src)
		r := c.do("GET", fmt.Sprintf("/api/v1/documents/%d/pdf", hid), nil)
		if r.status != 422 || bytes.Contains(r.raw, []byte("PRIVATE")) {
			t.Fatalf("%s: %d %s", src, r.status, r.raw)
		}
	}

	// Bob cannot export Ann's document, nor learn it is there.
	must(t, bc.do("GET", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 404)
	must(t, bc.do("POST", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 404)
	// Not a document.
	txt := put(t, c, "/Docs/a.txt", "x")
	must(t, c.do("GET", fmt.Sprintf("/api/v1/documents/%d/pdf", txt), nil), 422)
}

func TestDocumentExportOfASharedFolderIsTheReadersOwn(t *testing.T) {
	e, c := documentsEnv(t)
	bob := e.user("bob", false, "")
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	put(t, c, "/Docs/report.typ", "Shared report")
	shareTo(t, c, map[string]any{"path": "/Docs", "type": "user", "withId": bob.ID, "permissions": 1})
	bc := e.client()
	must(t, bc.signin("bob", pw), 200)
	st := must(t, bc.do("GET", "/api/v1/files/stat?path="+url.QueryEscape("/Docs/report.typ"), nil), 200)
	id := int64(st.body["id"].(float64))
	// He may read it, so he may download its PDF; he may not write there.
	must(t, bc.do("GET", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 200)
	must(t, bc.do("POST", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 403)
}

func TestMarkdownExport(t *testing.T) {
	_, c := documentsEnv(t)
	md := "# Title\n\nText with *emphasis*, `code`, a [link](https://example.com) and $5 and #read(\"/etc/passwd\") as words.\n\n" +
		"| a | b |\n|---|--:|\n| 1 | 2 |\n\n- one\n- two\n  1. nested\n\n```go\nfunc main() {}\n```\n\n> quoted\n\n![missing](../outside.png)\n\n" +
		"![gone](gone.png) ![hidden](.hidden.png) ![in the text](data:image/png;base64,iVBORw0KGgo=) ![](parts/)\n"
	id := put(t, c, "/notes.md", md)
	r := must(t, c.do("GET", fmt.Sprintf("/api/v1/documents/%d/pdf", id), nil), 200)
	if !bytes.HasPrefix(r.raw, []byte("%PDF-")) {
		t.Fatalf("not a PDF: %q", r.raw[:20])
	}
}

// The exports typst makes besides PDF (docs/typst-v2.md, step 5): one
// page as a PNG, several as a .zip of them, SVG, and HTML sent so that
// it can never run as a page of Hearth's; Markdown files and other
// formats are refused.
func TestDocumentExportsTypstMakes(t *testing.T) {
	_, c := documentsEnv(t)
	one := put(t, c, "/one.typ", "= One page")
	two := put(t, c, "/two.typ", "= One\n#pagebreak()\n= Two")
	md := put(t, c, "/n.md", "# Note")
	r := must(t, c.do("GET", fmt.Sprintf("/api/v1/documents/%d/export/png", one), nil), 200)
	if !bytes.HasPrefix(r.raw, []byte("\x89PNG")) || !strings.Contains(r.header.Get("Content-Disposition"), "one.png") {
		t.Fatalf("png: %s", r.header)
	}
	r = must(t, c.do("GET", fmt.Sprintf("/api/v1/documents/%d/export/svg", two), nil), 200)
	if !bytes.HasPrefix(r.raw, []byte("PK")) || !strings.Contains(r.header.Get("Content-Disposition"), "two-svg.zip") {
		t.Fatalf("svg zip: %s", r.header)
	}
	r = must(t, c.do("GET", fmt.Sprintf("/api/v1/documents/%d/export/html", two), nil), 200)
	if !strings.Contains(string(r.raw), "<h2") || r.header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("html: %s %s", r.header, r.raw[:min(200, len(r.raw))])
	}
	if r := c.do("GET", fmt.Sprintf("/api/v1/documents/%d/export/png", md), nil); r.status != 422 {
		t.Fatalf("markdown: %d", r.status)
	}
	if r := c.do("GET", fmt.Sprintf("/api/v1/documents/%d/export/docx", one), nil); r.status != 422 {
		t.Fatalf("docx: %d", r.status)
	}
}
