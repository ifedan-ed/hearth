package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestFormQuestionChangesKind: a question added with Forms' default kind,
// named, then changed to Short answer (as an editor does, one save each)
// keeps its one column, changed in place while it is empty, under the
// question's own title. Before, each change of kind made a new column:
// the answers' table had an empty "First Name" and the answers under
// "First Name (2)" (Maintainer's "Handheld ECHO submission", 2026-12-08). A
// column that already holds answers still stays as it is, a new one
// taking the new kind.
func TestFormQuestionChangesKind(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	// The form as made: one question, Forms' default, with its column.
	made := must(t, oc.do("POST", "/api/v1/forms", map[string]any{"title": "Submission"}), 201).body
	id := int64(made["id"].(float64))
	base := fmt.Sprintf("/api/v1/forms/%d", id)
	addr := made["address"].(string)
	token := addr[strings.LastIndex(addr, "/")+1:]
	table := int64(made["tableId"].(float64))
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone"}), 200)
	// save changes the first question's kind and title, as the editor does.
	save := func(kind, title string) {
		t.Helper()
		f := must(t, oc.do("GET", base, nil), 200).body
		body := obj(f["body"])
		qs := obj(obj(list(resp{body: body}, "sections")[0])["questions"].([]any)[0])
		qs["kind"], qs["title"] = kind, title
		if kind == "single" {
			qs["choices"] = []string{"Yes", "No"}
		} else {
			delete(qs, "choices")
		}
		must(t, oc.do("PUT", base, map[string]any{"version": f["version"], "title": "Submission", "body": body}), 200)
	}
	columns := func() string {
		t.Helper()
		var out []string
		for _, c := range list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "columns") {
			out = append(out, obj(c)["title"].(string)+":"+obj(c)["kind"].(string))
		}
		return strings.Join(out, "|")
	}
	qid := func() string {
		f := must(t, oc.do("GET", base, nil), 200).body
		return obj(obj(list(resp{body: obj(f["body"])}, "sections")[0])["questions"].([]any)[0])["id"].(string)
	}
	before := columns()
	save("single", "First Name")
	save("short", "First Name")
	if got := columns(); got != "Respondent:text|First Name:text" {
		t.Fatalf("after the change of kind: %s (before: %s)", got, before)
	}
	// An answer, then another change of kind: the answers stay in their column.
	if st, _, page := anon.formPost(t, token, map[string][]string{"q." + qid(): {"Ada"}}, nil); st != 303 {
		t.Fatalf("an answer: %d %.300s", st, page)
	}
	save("number", "First Name")
	if got := columns(); got != "Respondent:text|First Name (2):number|First Name:text" {
		t.Fatalf("after a change of kind with answers: %s", got)
	}
}

// TestFormQuestionsTakenOutAndBack: a question taken out of a form, or a
// choice question's "Other" turned off, while nobody has answered, takes
// its empty column with it, so putting it back (one save each, as the
// editor does) leaves no empty column and no "(2)". Before, "Other" off
// and on again left "Colour (Other)" empty beside "Colour (Other) (2)".
// A question that has answers keeps its column when taken out.
func TestFormQuestionsTakenOutAndBack(t *testing.T) {
	e := newEnv(t)
	e.user("ngozi", false, "")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("ngozi", pw), 200)
	made := must(t, oc.do("POST", "/api/v1/forms", map[string]any{"title": "Survey"}), 201).body
	base := fmt.Sprintf("/api/v1/forms/%d", int64(made["id"].(float64)))
	addr := made["address"].(string)
	token := addr[strings.LastIndex(addr, "/")+1:]
	table := int64(made["tableId"].(float64))
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone"}), 200)
	// save sets the questions (each a map as the editor sends it, the
	// columns it read kept on the questions still there).
	save := func(edit func(qs []any) []any) {
		t.Helper()
		f := must(t, oc.do("GET", base, nil), 200).body
		sec := obj(list(resp{body: obj(f["body"])}, "sections")[0])
		sec["questions"] = edit(sec["questions"].([]any))
		must(t, oc.do("PUT", base, map[string]any{"version": f["version"], "title": "Survey", "body": f["body"]}), 200)
	}
	columns := func() string {
		t.Helper()
		var out []string
		for _, c := range list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "columns") {
			out = append(out, obj(c)["title"].(string))
		}
		return strings.Join(out, "|")
	}
	colour := map[string]any{"id": "c", "kind": "single", "title": "Colour", "choices": []string{"Red", "Blue"}, "other": true}
	name := map[string]any{"id": "n", "kind": "short", "title": "Name"}
	save(func([]any) []any { return []any{colour, name} })
	setOther := func(on bool) {
		save(func(qs []any) []any { obj(qs[0])["other"] = on; return qs })
	}
	setOther(false)
	setOther(true)
	// Taken out and added again, as new.
	save(func(qs []any) []any { return qs[:1] })
	save(func(qs []any) []any { return append(qs, map[string]any{"id": "n2", "kind": "short", "title": "Name"}) })
	if got := columns(); got != "Respondent|Colour|Colour (Other)|Name" {
		t.Fatalf("after Other off and on, and Name out and back: %s", got)
	}
	// Answered, then taken out: the answers' column stays.
	f := must(t, oc.do("GET", base, nil), 200).body
	qs := obj(list(resp{body: obj(f["body"])}, "sections")[0])["questions"].([]any)
	if st, _, page := anon.formPost(t, token, map[string][]string{"q." + obj(qs[1])["id"].(string): {"Ada"}}, nil); st != 303 {
		t.Fatalf("an answer: %d %.300s", st, page)
	}
	save(func(qs []any) []any { return qs[:1] })
	if got := columns(); got != "Respondent|Colour|Colour (Other)|Name" {
		t.Fatalf("after an answered question was taken out: %s", got)
	}
}
