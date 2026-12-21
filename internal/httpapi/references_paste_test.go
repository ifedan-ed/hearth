package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"hearth/internal/ncbi"
	"hearth/internal/preprints"
	"hearth/internal/references"
)

// A verified DOI that is already in the library returns the saved record.
// The response must say that none of the new form's fields were saved.
func TestReferencesCreateReused(t *testing.T) {
	const doi = "10.1234/verified"
	source := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/works/"+doi+"/"):
			fmt.Fprint(rw, `{"DOI":"10.1234/verified","title":"The verified title","type":"journal-article"}`)
		case r.URL.Path == "/idconv":
			fmt.Fprint(rw, `{"status":"ok","records":[]}`)
		default:
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(source.Close)
	lit, err := ncbi.New(ncbi.Config{Tool: "hearth-test", EutilsURL: source.URL, IDConvURL: source.URL + "/idconv",
		CrossrefURL: source.URL, DataCiteURL: source.URL, OpenAlexURL: source.URL, OpenLibraryURL: source.URL, AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	arxiv := preprints.New(preprints.Config{ArxivURL: source.URL, EuropePMCURL: source.URL, AllowPrivate: true})
	e := newEnv(t)
	// The handlers already hold this service. Supply only local sources
	// before making the first request.
	*e.app.References = *references.New(e.app.Pool, e.app.Files, lit, arxiv, nil, e.base)
	e.user("dan", false, "user")
	dan := e.client()
	must(t, dan.signin("dan", pw), 200)
	libs := must(t, dan.do("GET", "/api/v1/references/libraries", nil), 200).body["libraries"].([]any)
	base := fmt.Sprintf("/api/v1/references/libraries/%d", num(t, libs[0].(map[string]any), "id"))
	create := func(value string) map[string]any {
		t.Helper()
		return must(t, dan.do("POST", base+"/items", map[string]any{
			"csl":  map[string]string{"type": "article-journal", "DOI": doi, "event-place": value},
			"tags": []string{value}, "extra": map[string]string{"note": value},
		}), 201).body
	}
	fresh := create("original")
	if _, ok := fresh["existing"]; ok || !reflect.DeepEqual(fresh["tags"], []any{"original"}) ||
		!reflect.DeepEqual(fresh["extra"], map[string]any{"note": "original"}) || fresh["csl"].(map[string]any)["event-place"] != "original" {
		t.Fatalf("new record %v", fresh)
	}
	reused := create("draft")
	if reused["existing"] != true {
		t.Errorf("missing reuse marker on %v", reused)
	}
	delete(reused, "existing")
	item := fmt.Sprintf("/api/v1/references/items/%d", num(t, fresh, "id"))
	stored := must(t, dan.do("GET", item, nil), 200).body
	if !reflect.DeepEqual(reused, fresh) || !reflect.DeepEqual(stored, fresh) {
		t.Errorf("first %v, reused %v, stored %v", fresh, reused, stored)
	}
	paste := func(text string) map[string]any {
		t.Helper()
		return must(t, dan.do("POST", base+"/identifiers", map[string]string{"text": text}), 200).body
	}
	if got := paste(doi + " bad-id"); got["duplicates"] != 1.0 || !reflect.DeepEqual(got["retry"], []any{"bad-id"}) {
		t.Errorf("pasted duplicate and invalid input %v", got)
	}
	got := paste(doi)
	if _, ok := got["retry"]; ok || got["duplicates"] != 1.0 {
		t.Errorf("pasted duplicate %v", got)
	}
}
