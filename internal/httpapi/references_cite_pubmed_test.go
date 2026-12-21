package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"hearth/internal/ncbi"
	"hearth/internal/references"
)

// The panel needs the library's stored version of a paper, both when
// the record is new and when somebody has corrected it since adding it.
func TestReferencesCitationAddPubMed(t *testing.T) {
	fixture, err := os.ReadFile("../ncbi/testdata/efetch.xml")
	if err != nil {
		t.Fatal(err)
	}
	source := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/efetch.fcgi") {
			http.NotFound(rw, r)
			return
		}
		_, _ = rw.Write(fixture)
	}))
	t.Cleanup(source.Close)
	lit, err := ncbi.New(ncbi.Config{Tool: "hearth-test", EutilsURL: source.URL, IDConvURL: source.URL + "/idconv",
		CrossrefURL: source.URL, DataCiteURL: source.URL, OpenAlexURL: source.URL, OpenLibraryURL: source.URL, AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	*e.app.References = *references.New(e.app.Pool, e.app.Files, lit, nil, nil, e.base)
	e.user("dan", false, "user")
	dan := e.client()
	must(t, dan.signin("dan", pw), 200)
	libs := must(t, dan.do("GET", "/api/v1/references/libraries", nil), 200).body["libraries"].([]any)
	url := fmt.Sprintf("/api/v1/references/libraries/%d/pubmed", num(t, libs[0].(map[string]any), "id"))
	add := func(suffix string) map[string]any {
		t.Helper()
		return must(t, dan.do("POST", url+suffix, map[string]any{"pmids": []string{"31194879"}}), 200).body
	}
	check := func(exists bool) map[string]any {
		t.Helper()
		body := add("?cite=true")
		p := body["papers"].([]any)[0].(map[string]any)
		id := num(t, p, "id")
		if p["pmid"] != "31194879" || p["exists"] != exists {
			t.Fatalf("returned paper %v", p)
		}
		want := must(t, dan.do("POST", "/api/v1/references/resolve", map[string]any{"ids": []int64{id}}), 200).body["records"]
		if !reflect.DeepEqual(body["records"], want) {
			t.Fatalf("added citations differ from resolving record %d", id)
		}
		record := body["records"].(map[string]any)[itoa(id)].(map[string]any)
		if num(t, record, "id") != id || !strings.Contains(record["uri"].(string), "/references/items/") {
			t.Fatalf("missing citation id or URI for %d", id)
		}
		return record
	}
	fresh := check(false)
	edited := fresh["csl"].(map[string]any)
	edited["title"] = edited["title"].(string) + ": a local subtitle"
	edited["event-place"] = "Kampala"
	id := num(t, fresh, "id")
	update := func() {
		t.Helper()
		must(t, dan.do("PATCH", "/api/v1/references/items/"+itoa(id), map[string]any{"csl": edited}), 200)
	}
	update()
	reused := check(true)
	stored := reused["csl"].(map[string]any)
	if num(t, reused, "id") != id || stored["title"] != edited["title"] || stored["event-place"] != "Kampala" {
		t.Fatal("reused record lost the editor's changes")
	}
	normal := add("")
	if _, found := normal["records"]; found {
		t.Fatal("citation data returned without asking")
	}
	// A completely unrelated title must not be cited on the strength
	// of its identical PMID alone (dupIndex.find).
	edited["title"] = "How to navigate the northern oceans by the stars"
	update()
	if conflict := check(false); num(t, conflict, "id") == id {
		t.Fatal("the conflicting title was reused")
	}
}
