package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// refWorld is dan with his team "Cardiology" (ann its admin, mel a member,
// gus a guest in it) and carol, who is in nothing.
type refWorld struct {
	e                         *env
	dan, ann, mel, gus, carol *client
	ids                       map[string]int64
	mine, team                int64
}

func newRefWorld(t *testing.T) *refWorld {
	e := newEnv(t)
	w := &refWorld{e: e, ids: map[string]int64{}}
	for _, n := range []string{"dan", "ann", "mel", "carol"} {
		w.ids[n] = e.user(n, false, "user").ID
	}
	w.ids["gus"] = e.user("gus", false, "guest").ID
	for n, c := range map[string]**client{"dan": &w.dan, "ann": &w.ann, "mel": &w.mel, "gus": &w.gus, "carol": &w.carol} {
		*c = e.client()
		must(t, (*c).signin(n, pw), 200)
	}
	team := int64(must(t, w.dan.do("POST", "/api/v1/teams", map[string]any{"name": "Cardiology"}), 201).body["team"].(map[string]any)["id"].(float64))
	for n, role := range map[string]string{"ann": "admin", "mel": "member", "gus": "member"} {
		must(t, w.dan.do("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, w.ids[n]), map[string]string{"role": role}), 200)
	}
	libs := must(t, w.dan.do("GET", "/api/v1/references/libraries", nil), 200).body["libraries"].([]any)
	for _, l := range libs {
		m := l.(map[string]any)
		if m["team"] == nil {
			w.mine = int64(m["id"].(float64))
		} else {
			w.team = int64(m["id"].(float64))
		}
	}
	if w.mine == 0 || w.team == 0 {
		t.Fatalf("libraries %v", libs)
	}
	return w
}

func (w *refWorld) record(t *testing.T, c *client, lib int64, title string) int64 {
	t.Helper()
	return num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/items", lib),
		map[string]any{"csl": map[string]any{"type": "article-journal", "title": title, "event-place": "Kampala"}}), 201).body, "id")
}

// TestReferencesAccessMatrix walks every References operation in the
// API's own document with real ids in the team's library: carol (no
// standing) is told it does not exist, the guest is refused everything
// but reading, the member everything that deletes; a missing id is not
// found for the owner too.
func TestReferencesAccessMatrix(t *testing.T) {
	w := newRefWorld(t)
	item := w.record(t, w.dan, w.team, "Rheumatic heart disease in Uganda")
	coll := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/collections", w.team), map[string]any{"name": "RHD"}), 201).body, "id")
	note := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/references/items/%d/notes", item), map[string]any{"body": "Read it"}), 201).body, "id")
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/paper.pdf", []byte("%PDF-1.4 not really")), 200)
	file := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/references/items/%d/files", item), map[string]any{"path": "/paper.pdf"}), 201).body, "id")

	spec := must(t, w.carol.do("GET", "/api/v1/openapi.json", nil), 200)
	repl := strings.NewReplacer("{library}", itoa(w.team), "{item}", itoa(item), "{collection}", itoa(coll), "{note}", itoa(note), "{file}", itoa(file))
	rank := map[string]int{"references-read": 1, "references-edit": 2, "references-delete": 3}
	level := map[string]int{"gus": 1, "mel": 2}
	checked := 0
	for path, ops := range spec.body["paths"].(map[string]any) {
		for method, raw := range ops.(map[string]any) {
			access, _ := raw.(map[string]any)["x-access"].(string)
			need, ok := rank[access]
			if !ok {
				continue
			}
			m := strings.ToUpper(method)
			url := "/api/v1" + repl.Replace(path)
			if strings.Contains(url, "/export") {
				url += "?format=ris"
			}
			body := map[string]any{}
			if r := w.carol.do(m, url, body); r.status != 404 {
				t.Errorf("%s %s as carol: %d %s", m, path, r.status, r.raw)
			}
			for who, c := range map[string]*client{"gus": w.gus, "mel": w.mel} {
				if level[who] >= need {
					continue
				}
				if r := c.do(m, url, body); r.status != 403 {
					t.Errorf("%s %s as %s (lacks %s): %d %s", m, path, who, access, r.status, r.raw)
				}
			}
			missing := "/api/v1" + strings.NewReplacer("{library}", "999999", "{item}", "999999", "{collection}", "999999", "{note}", "999999", "{file}", "999999").Replace(path)
			if r := w.dan.do(m, missing, body); r.status != 404 {
				t.Errorf("%s %s with a missing id: %d", m, path, r.status)
			}
			checked++
		}
	}
	if checked < 20 {
		t.Fatalf("only %d References operations checked", checked)
	}
	t.Logf("%d References operations checked", checked)
	// The guest reads; the member edits; the admin deletes.
	must(t, w.gus.do("GET", fmt.Sprintf("/api/v1/references/items/%d", item), nil), 200)
	must(t, w.mel.do("PATCH", fmt.Sprintf("/api/v1/references/items/%d", item), map[string]any{"tags": []string{"Uganda"}, "setTags": true}), 200)
	must(t, w.ann.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/trash", w.team), map[string]any{"ids": []int64{item}}), 204)
	// Nobody else's personal library is reachable.
	if r := w.ann.do("GET", fmt.Sprintf("/api/v1/references/libraries/%d/items", w.mine), nil); r.status != 404 {
		t.Fatalf("ann read dan's library: %d", r.status)
	}
}

// TestReferencesLinkedFilesFollowFilesSharing: a record in the team's
// library links dan's private PDF; mel sees that a file is linked but
// not its name, until dan shares the file with her.
func TestReferencesLinkedFilesFollowFilesSharing(t *testing.T) {
	w := newRefWorld(t)
	item := w.record(t, w.dan, w.team, "Penicillin prophylaxis for latent RHD")
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/private.pdf", []byte("%PDF-1.4 x")), 200)
	must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/references/items/%d/files", item), map[string]any{"path": "/private.pdf"}), 201)
	files := func(c *client) map[string]any {
		return must(t, c.do("GET", fmt.Sprintf("/api/v1/references/items/%d", item), nil), 200).body["files"].([]any)[0].(map[string]any)
	}
	if f := files(w.dan); f["visible"] != true || f["name"] != "private.pdf" {
		t.Fatalf("dan: %v", f)
	}
	if f := files(w.mel); f["visible"] != false || f["name"] != nil || f["path"] != nil {
		t.Fatalf("mel sees the private file: %v", f)
	}
	// Linking a file one cannot see is refused.
	if r := w.mel.do("POST", fmt.Sprintf("/api/v1/references/items/%d/files", item), map[string]any{"path": "/private.pdf"}); r.status != 404 {
		t.Fatalf("mel linked a file she cannot see: %d %s", r.status, r.raw)
	}
	shareTo(t, w.dan, map[string]any{"path": "/private.pdf", "type": "user", "withId": w.ids["mel"], "permissions": 1})
	if f := files(w.mel); f["visible"] != true {
		t.Fatalf("mel after the share: %v", f)
	}
}

const sampleRIS = `TY  - JOUR
AU  - Okello, Emmy
AU  - Beaton, Andrea
TI  - Rheumatic heart disease in Uganda: predictors of mortality
JO  - Journal of the American Heart Association
PY  - 2017///
VL  - 6
IS  - 2
SP  - e004666
DO  - 10.1161/JAHA.116.004666
KW  - rheumatic heart disease
N1  - A cohort of 309 patients.
ER  -

TY  - BOOK
AU  - World Health Organization
TI  - Rheumatic fever and rheumatic heart disease
PB  - World Health Organization
CY  - Geneva
PY  - 2004
ER  -
`

func TestReferencesImportExportAndSearch(t *testing.T) {
	w := newRefWorld(t)
	imp := must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/import?name=sample.ris", w.mine), []byte(sampleRIS)), 200).body
	if imp["added"] != 2.0 || imp["duplicates"] != 0.0 || imp["format"] != "ris" {
		t.Fatalf("import %v", imp)
	}
	if _, ok := imp["retry"]; ok {
		t.Fatalf("file import returned pasted identifiers %v", imp)
	}
	recent, _ := imp["recent"].([]any)
	ids, _ := imp["ids"].([]any)
	if len(recent) != 2 || len(ids) != 2 {
		t.Fatalf("added records %v", imp)
	}
	for i, title := range []string{"Rheumatic heart disease in Uganda: predictors of mortality", "Rheumatic fever and rheumatic heart disease"} {
		r, _ := recent[i].(map[string]any)
		if len(r) != 2 || r["id"] != ids[i] || r["title"] != title {
			t.Errorf("added record %d: %v", i, r)
		}
	}
	again := must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/import?name=sample.ris", w.mine), []byte(sampleRIS)), 200).body
	if again["added"] != 0.0 || again["duplicates"] != 2.0 {
		t.Fatalf("second import %v", again)
	}
	if _, ok := again["recent"]; ok {
		t.Fatalf("second import listed new records: %v", again)
	}
	if r := w.dan.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/import?name=x.bin", w.mine), []byte{0, 1, 2, 3, 0xff}); r.status != 422 {
		t.Fatalf("garbage: %d %s", r.status, r.raw)
	}
	rows := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/references/libraries/%d/items?q=mortality", w.mine), nil), 200).body["items"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["doi"] != "10.1161/jaha.116.004666" || rows[0].(map[string]any)["hasNote"] != true {
		t.Fatalf("search %v", rows)
	}
	found := must(t, w.dan.do("GET", "/api/v1/references/search?q=Geneva%20rheumatic", nil), 200).body["items"].([]any)
	if len(found) == 0 {
		t.Fatal("header search found nothing")
	}
	for _, f := range []string{"ris", "bibtex", "biblatex", "csljson", "endnotexml", "zoterordf"} {
		r := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/references/libraries/%d/export?format=%s", w.mine, f), nil), 200)
		if !strings.Contains(string(r.raw), "Uganda") || !strings.Contains(r.header.Get("Content-Disposition"), "references.") {
			t.Fatalf("%s export: %s", f, r.raw)
		}
		// What is exported imports again into another library as the same records.
		if f == "csljson" || f == "bibtex" || f == "ris" {
			name := map[string]string{"csljson": "x.json", "bibtex": "x.bib", "ris": "x.ris"}[f]
			back := must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/import?name=%s", w.team, name), r.raw), 200).body
			if back["added"].(float64)+back["duplicates"].(float64) != 2 {
				t.Fatalf("%s round trip: %v", f, back)
			}
		}
	}
	// Without literature lookups set up, PubMed says so plainly.
	if r := w.dan.do("GET", "/api/v1/references/pubmed?q=asthma", nil); r.status != 503 || r.code() != "references_no_literature" {
		t.Fatalf("pubmed without lookups: %d %s", r.status, r.raw)
	}
}
