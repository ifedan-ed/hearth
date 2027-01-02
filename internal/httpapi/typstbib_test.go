package httpapi_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// TestTypstBibliographyFromReferences: "Use my References library" in a
// Typst document (internal/typstbib). The library is written as a
// BibLaTeX file beside the document with each record's key; the document
// cites them and exports; an unchanged library writes nothing (no new
// version), a new record is in the file at the next refresh; a collection
// keeps only its records; a file of that name not Hearth's is not
// overwritten; someone with no standing in the library cannot link it.
func TestTypstBibliographyFromReferences(t *testing.T) {
	e, c := documentsEnv(t)
	libs := must(t, c.do("GET", "/api/v1/references/libraries", nil), 200).body["libraries"].([]any)
	lib := int64(libs[0].(map[string]any)["id"].(float64))
	rec := func(title, family string, year int) int64 {
		return num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/items", lib), map[string]any{"csl": map[string]any{
			"type": "article-journal", "title": title, "container-title": "The Lancet",
			"author": []map[string]any{{"family": family, "given": "A."}}, "issued": map[string]any{"date-parts": [][]int{{year}}}}}), 201).body, "id")
	}
	a := rec("Rheumatic heart disease in Uganda", "Okello", 2017)
	b := rec("Penicillin prophylaxis after echocardiography", "Beaton", 2022)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Paper"}), 201)
	doc := put(t, c, "/Paper/main.typ", "= Paper\n")

	l := must(t, c.do("POST", "/api/v1/typst/bibliographies", map[string]any{"document": doc, "library": lib}), 200).body
	keys := l["keys"].(map[string]any)
	ka, kb := keys[fmt.Sprint(a)].(string), keys[fmt.Sprint(b)].(string)
	if l["name"] != "references.bib" || len(keys) != 2 || !strings.HasPrefix(ka, "okello2017") || !strings.HasPrefix(kb, "beaton2022") {
		t.Fatalf("link: %v", l)
	}
	bib := string(must(t, c.do("GET", "/api/v1/files/content?path="+url.QueryEscape("/Paper/references.bib"), nil), 200).raw)
	if !strings.Contains(bib, "{"+ka+",") || !strings.Contains(bib, "Penicillin prophylaxis") {
		t.Fatalf("file:\n%s", bib)
	}

	// The document cites by key in a typst style and exports.
	put(t, c, "/Paper/main.typ", fmt.Sprintf("= Paper\nAs shown @%s and @%s.\n#bibliography(\"references.bib\", style: \"vancouver\")\n", ka, kb))
	s := must(t, c.do("POST", fmt.Sprintf("/api/v1/documents/%d/pdf", doc), nil), 200).body
	if s["pages"].(float64) != 1 {
		t.Fatalf("export: %v", s)
	}

	versions := func() int {
		return len(must(t, c.do("GET", "/api/v1/files/versions?path="+url.QueryEscape("/Paper/references.bib"), nil), 200).body["versions"].([]any))
	}
	before := versions()
	must(t, c.do("POST", "/api/v1/typst/bibliographies/refresh", map[string]any{"document": doc}), 200)
	if versions() != before {
		t.Fatal("an unchanged library wrote the file again")
	}
	cc := rec("Secondary prophylaxis adherence", "Musoke", 2024)
	r := must(t, c.do("POST", "/api/v1/typst/bibliographies/refresh", map[string]any{"document": doc}), 200).body["bibliographies"].([]any)
	kc := r[0].(map[string]any)["keys"].(map[string]any)[fmt.Sprint(cc)].(string)
	if versions() != before+1 || !strings.Contains(string(must(t, c.do("GET", "/api/v1/files/content?path="+url.QueryEscape("/Paper/references.bib"), nil), 200).raw), kc) {
		t.Fatal("a new record did not reach the file")
	}

	// No space for the file: its keys are still given, and the document
	// still exports with the file as it was.
	space := func(quota any) {
		if _, err := e.app.Pool.Exec(t.Context(), "UPDATE users SET quota_bytes = $1 WHERE username = 'ann'", quota); err != nil {
			t.Fatal(err)
		}
		e.app.Files.Invalidate()
	}
	space(1)
	full := rec("Valve surgery outcomes", "Sliwa", 2025)
	r = must(t, c.do("POST", "/api/v1/typst/bibliographies/refresh", map[string]any{"document": doc}), 200).body["bibliographies"].([]any)
	if r[0].(map[string]any)["keys"].(map[string]any)[fmt.Sprint(full)] == nil || versions() != before+1 {
		t.Fatalf("with no space: %v", r)
	}
	space(nil)

	// A collection keeps only its records.
	coll := num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/collections", lib), map[string]any{"name": "RHD"}), 201).body, "id")
	must(t, c.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/batch", lib), map[string]any{"ids": []int64{a}, "addTo": coll}), 204)
	cl := must(t, c.do("POST", "/api/v1/typst/bibliographies", map[string]any{"document": doc, "library": lib, "collection": coll, "name": "rhd.bib"}), 200).body
	if k := cl["keys"].(map[string]any); len(k) != 1 || k[fmt.Sprint(a)] != ka {
		t.Fatalf("collection keys %v", k)
	}

	// A file not Hearth's is never overwritten; odd names are refused.
	put(t, c, "/Paper/mine.bib", "@book{x, title={Mine}}")
	if r := c.do("POST", "/api/v1/typst/bibliographies", map[string]any{"document": doc, "library": lib, "name": "mine.bib"}); r.status != 409 {
		t.Fatalf("overwrote mine.bib: %d", r.status)
	}
	for _, n := range []string{"../out.bib", ".hidden.bib", "refs.typ"} {
		if r := c.do("POST", "/api/v1/typst/bibliographies", map[string]any{"document": doc, "library": lib, "name": n}); r.status != 422 {
			t.Fatalf("%s: %d", n, r.status)
		}
	}

	// Someone with no standing in the library cannot link it, even to a
	// document of their own.
	e.user("bob", false, "")
	bc := e.client()
	must(t, bc.signin("bob", pw), 200)
	bdoc := put(t, bc, "/b.typ", "x")
	if r := bc.do("POST", "/api/v1/typst/bibliographies", map[string]any{"document": bdoc, "library": lib}); r.status != 404 {
		t.Fatalf("bob linked ann's library: %d", r.status)
	}

	// Unlinked, the file stays and is no longer kept.
	id := int64(cl["id"].(float64))
	must(t, c.do("DELETE", fmt.Sprintf("/api/v1/typst/bibliographies/%d", id), nil), 204)
	r = must(t, c.do("POST", "/api/v1/typst/bibliographies/refresh", map[string]any{"document": doc}), 200).body["bibliographies"].([]any)
	if len(r) != 1 || r[0].(map[string]any)["name"] != "references.bib" {
		t.Fatalf("after unlink: %v", r)
	}
	must(t, c.do("GET", "/api/v1/files/content?path="+url.QueryEscape("/Paper/rhd.bib"), nil), 200)
}
