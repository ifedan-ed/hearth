package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/files"
)

// formPost sends a form's fill page as a browser would: its fields (a
// list per name), files by field name, and, for a signed-in visitor, the
// CSRF token the page carries. It answers the status, where it went and
// the page.
func (c *client) formPost(t *testing.T, token string, fields map[string][]string, uploads map[string][2]string) (int, string, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if c.csrf != "" {
		_ = w.WriteField("csrf", c.csrf)
	}
	for k, vs := range fields {
		for _, v := range vs {
			_ = w.WriteField(k, v)
		}
	}
	for k, f := range uploads {
		p, _ := w.CreateFormFile(k, f[0])
		_, _ = p.Write([]byte(f[1]))
	}
	_ = w.Close()
	req, _ := http.NewRequest("POST", c.e.base+"/p/f/"+token, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, err := c.noFollow().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("Location"), string(b)
}

// formPage GETs a fill page without following a redirect.
func (c *client) formPage(t *testing.T, path string) (int, string, string) {
	t.Helper()
	res, err := c.noFollow().Get(c.e.base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("Location"), string(b)
}

// TestForms walks a form from making to answers: the app for members
// only; questions saved as the table's columns (a stale version
// refused); a draft only previewed; a public form answered by a stranger
// (answers checked, a skipped question dropped, the row made by nobody,
// the owner told); the limit; a signed-in form (sign in first, one each,
// changing one's answer, the CSRF token); chosen people; uploads into
// the owner's Files; the summary; the audit; deleting the form keeps the
// table, deleting the table takes the form and its link.
func TestForms(t *testing.T) {
	e := newEnv(t)
	owner := e.user("olu", false, "")
	e.user("ada", false, "")
	e.user("bo", false, "")
	e.user("gwen", false, "guest")
	oc, ac, bc, gc, anon := e.client(), e.client(), e.client(), e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ac.signin("ada", pw), 200)
	must(t, bc.signin("bo", pw), 200)
	must(t, gc.signin("gwen", pw), 200)
	if !hasApp(must(t, oc.do("GET", "/api/v1/auth/me", nil), 200), "forms") || hasApp(must(t, gc.do("GET", "/api/v1/auth/me", nil), 200), "forms") {
		t.Fatal("the Forms app: members have it, guests do not")
	}
	must(t, gc.do("POST", "/api/v1/forms", map[string]any{"title": "Mine"}), 403)

	made := must(t, oc.do("POST", "/api/v1/forms", map[string]any{"title": "Retreat"}), 201).body
	id := int64(made["id"].(float64))
	base := fmt.Sprintf("/api/v1/forms/%d", id)
	addr := made["address"].(string)
	token := addr[strings.LastIndex(addr, "/")+1:]
	table := int64(made["tableId"].(float64))
	if made["settings"].(map[string]any)["state"] != "draft" || len(list(must(t, oc.do("GET", "/api/v1/forms", nil), 200), "forms")) != 1 {
		t.Fatalf("a new form: %v", made)
	}
	must(t, ac.do("GET", base, nil), 404)

	// The questions: a rule, every kind of column, a grid of two rows.
	body := map[string]any{"sections": []any{
		map[string]any{"id": "s1", "questions": []any{
			map[string]any{"id": "come", "kind": "single", "title": "Coming?", "required": true, "choices": []string{"Yes", "No"}},
			map[string]any{"id": "why", "kind": "short", "title": "Why not?", "showIf": map[string]any{"match": "all",
				"conditions": []any{map[string]any{"question": "come", "op": "is", "value": "No"}}}},
			map[string]any{"id": "nights", "kind": "number", "title": "Nights", "min": 1, "max": 7},
			map[string]any{"id": "food", "kind": "grid", "title": "Food", "rows": []string{"Lunch", "Dinner"}, "choices": []string{"Meat", "Fish"}},
		}},
		map[string]any{"id": "s2", "title": "Papers", "questions": []any{
			map[string]any{"id": "rate", "kind": "scale", "title": "Last year", "min": 0, "max": 10},
			map[string]any{"id": "cv", "kind": "file", "title": "Your paper", "types": []string{"pdf"}, "maxMb": 1},
		}},
	}}
	version := made["version"].(float64)
	must(t, oc.do("PUT", base, map[string]any{"version": version, "title": "Retreat 2027", "description": "Tell us", "body": body}), 200)
	must(t, oc.do("PUT", base, map[string]any{"version": version, "title": "Stale", "body": body}), 409)
	cols := list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "columns")
	titles := []string{}
	for _, c := range cols {
		titles = append(titles, obj(c)["title"].(string))
	}
	if strings.Join(titles, "|") != "Respondent|Coming?|Why not?|Nights|Food [Lunch]|Food [Dinner]|Last year|Your paper" {
		t.Fatalf("the table's columns: %v", titles)
	}
	// The starter question, replaced before anyone answered, took its
	// empty column with it (a question with answers keeps its column:
	// TestFormQuestionsTakenOutAndBack).

	// A draft: a member reads that it takes no answers, the owner sees a
	// preview without Send.
	if st, _, page := ac.formPage(t, "/p/f/"+token); st != 403 || !strings.Contains(page, "not taking answers") {
		t.Fatalf("a draft to a member: %d", st)
	}
	if st, _, page := oc.formPage(t, "/p/f/"+token); st != 200 || !strings.Contains(page, "Preview") || strings.Contains(page, `class="send`) {
		t.Fatalf("the owner's preview: %d %s", st, page)
	}

	// Open to anyone with the link: the public link is made and audited.
	settings := map[string]any{"state": "open", "audience": "anyone", "maxAnswers": 3, "thanks": "See you there"}
	must(t, oc.do("PUT", base+"/settings", settings), 200)
	if n := e.dbCount(`SELECT count(*) FROM public_links WHERE kind = 'form' AND target_id = $1 AND token = $2`, id, token); n != 1 {
		t.Fatalf("the public link: %d", n)
	}
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone", "oneEach": true}), 422)
	st, _, page := anon.formPage(t, "/p/f/"+token)
	if st != 200 || !strings.Contains(page, "Retreat 2027") || !strings.Contains(page, `id="form-rules"`) {
		t.Fatalf("the fill page: %d", st)
	}

	// Wrong answers: the page again with what is wrong; nothing kept.
	st, _, page = anon.formPost(t, token, map[string][]string{"q.nights": {"9"}}, nil)
	if st != 422 || !strings.Contains(page, "This question needs an answer.") || !strings.Contains(page, "Enter 7 or less.") {
		t.Fatalf("wrong answers: %d %s", st, page)
	}
	// A wrong file type.
	st, _, page = anon.formPost(t, token, map[string][]string{"q.come": {"Yes"}}, map[string][2]string{"q.cv": {"paper.exe", "MZ"}})
	if st != 422 || !strings.Contains(page, "This kind of file is not taken here.") {
		t.Fatalf("a wrong file: %d", st)
	}
	if n := e.dbCount(`SELECT count(*) FROM tbl_rows WHERE table_id = $1`, table); n != 0 {
		t.Fatalf("rows after refusals: %d", n)
	}

	// A right answer, with a file and an answer to a question the rule
	// skips (dropped).
	st, loc, _ := anon.formPost(t, token, map[string][]string{"q.come": {"Yes"}, "q.why": {"busy"}, "q.nights": {"2"},
		"q.food.0": {"Fish"}, "q.rate": {"8"}}, map[string][2]string{"q.cv": {"paper.pdf", "%PDF-1.4 test"}})
	if st != 303 || loc != "/p/f/"+token+"?done=1" {
		t.Fatalf("an answer: %d %s", st, loc)
	}
	if _, _, page := anon.formPage(t, loc); !strings.Contains(page, "See you there") {
		t.Fatal("the thank-you")
	}
	rows := list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "rows")
	data := obj(obj(rows[0])["data"])
	if len(rows) != 1 || data["coming"] != "Yes" || data["why_not"] != nil || data["nights"] != float64(2) || data["food_lunch"] != "Fish" ||
		data["food_dinner"] != nil || data["last_year"] != float64(8) || data["title"] != nil || obj(rows[0])["createdBy"] != nil {
		t.Fatalf("the answer's row: %v", rows[0])
	}
	cv, _ := data["your_paper"].(string)
	fileID := cv[strings.LastIndex(cv, "/")+1:]
	n, err := e.app.Files.Stat(context.Background(), files.User{ID: owner.ID, Username: "olu"}, "/Forms/Retreat 2027/paper.pdf")
	if err != nil || fmt.Sprint(n.ID) != fileID || !strings.HasPrefix(cv, e.base+"/files/id/") {
		t.Fatalf("the upload: %v %v %s", n, err, cv)
	}
	notes := list(must(t, oc.do("GET", "/api/v1/notifications", nil), 200), "items")
	if len(notes) != 1 || obj(notes[0])["kind"] != "forms" || obj(notes[0])["link"] != fmt.Sprintf("/forms/%d/answers", id) {
		t.Fatalf("the owner's notification: %v", notes)
	}

	// The limit: three answers, then the form says it is full.
	for range 2 {
		if st, _, _ := anon.formPost(t, token, map[string][]string{"q.come": {"No"}, "q.why": {"Away"}, "q.rate": {"3"}}, nil); st != 303 {
			t.Fatalf("an answer under the limit: %d", st)
		}
	}
	if st, _, page := anon.formPost(t, token, map[string][]string{"q.come": {"No"}}, nil); st != 403 || !strings.Contains(page, "all the answers it takes") {
		t.Fatalf("over the limit: %d", st)
	}
	if st, _, page := anon.formPage(t, "/p/f/"+token); st != 403 || !strings.Contains(page, "all the answers it takes") {
		t.Fatalf("the page of a full form: %d", st)
	}

	// The summary: choices counted in their order, a scale's spread, the
	// latest texts.
	sum := must(t, oc.do("GET", base+"/summary", nil), 200).body
	qs := list(resp{body: sum}, "questions")
	come, why, rate := obj(qs[0]), obj(qs[1]), obj(qs[4])
	if sum["answers"] != float64(3) || fmt.Sprint(come["counts"]) != "[map[n:1 value:Yes] map[n:2 value:No]]" ||
		fmt.Sprint(why["latest"]) != "[Away Away]" || rate["mean"] != float64(14)/3 || rate["least"] != float64(3) {
		t.Fatalf("the summary: %v", sum)
	}

	// Signed-in members, one answer each, changing allowed: the public
	// link goes; a stranger is sent to sign in; a guest is refused.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "signed_in", "oneEach": true, "allowEdit": true}), 200)
	if n := e.dbCount(`SELECT count(*) FROM public_links WHERE kind = 'form' AND target_id = $1`, id); n != 0 {
		t.Fatalf("the link of a signed-in form: %d", n)
	}
	if st, loc, _ := anon.formPage(t, "/p/f/"+token); st != 303 || loc != "/forms/answer/"+token {
		t.Fatalf("a stranger on a signed-in form: %d %s", st, loc)
	}
	if st, _, _ := gc.formPage(t, "/p/f/"+token); st != 403 {
		t.Fatalf("a guest on a members' form: %d", st)
	}
	if st, _, page := ac.formPage(t, "/p/f/"+token); st != 200 || !strings.Contains(page, "Answering as ada") {
		t.Fatalf("a member's page: %d", st)
	}
	// Without the page's token, nothing is taken.
	csrf := ac.csrf
	ac.csrf = ""
	if st, _, _ := ac.formPost(t, token, map[string][]string{"q.come": {"Yes"}}, nil); st != 403 {
		t.Fatalf("an answer without the CSRF token: %d", st)
	}
	ac.csrf = csrf
	if st, _, _ := ac.formPost(t, token, map[string][]string{"q.come": {"Yes"}, "q.nights": {"3"}}, nil); st != 303 {
		t.Fatalf("a member's answer: %d", st)
	}
	row := e.dbCount(`SELECT row_id FROM form_answers WHERE form_id = $1 AND respondent_id IS NOT NULL`, id)
	// The page now is the answer to change; a second answer is refused.
	if _, _, page := ac.formPage(t, "/p/f/"+token); !strings.Contains(page, "Save changes") || !strings.Contains(page, `value="3"`) {
		t.Fatalf("changing one's answer: %s", page)
	}
	if st, _, page := ac.formPost(t, token, map[string][]string{"q.come": {"No"}}, nil); st != 409 || !strings.Contains(page, "already answered") {
		t.Fatalf("a second answer: %d", st)
	}
	if st, _, _ := ac.formPost(t, token, map[string][]string{"edit": {fmt.Sprint(row)}, "q.come": {"No"}, "q.why": {"Rain"}}, nil); st != 303 {
		t.Fatalf("a change: %d", st)
	}
	got := obj(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows/%d", table, row), nil), 200).body["data"])
	if got["coming"] != "No" || got["why_not"] != "Rain" || got["nights"] != nil || got["title"] != "ada" {
		t.Fatalf("the changed answer: %v", got)
	}
	// Someone else cannot change it.
	if st, _, _ := bc.formPost(t, token, map[string][]string{"edit": {fmt.Sprint(row)}, "q.come": {"Yes"}}, nil); st != 403 {
		t.Fatalf("changing another's answer: %d", st)
	}

	// Chosen people: Bo, not Ada.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "people"}), 200)
	bo := e.dbCount(`SELECT id FROM users WHERE username = 'bo'`)
	must(t, oc.do("PUT", base+"/people", map[string]any{"grants": []any{map[string]any{"kind": "user", "id": bo, "level": "full"}}}), 200)
	if g := list(must(t, oc.do("GET", base+"/people", nil), 200), "grants"); len(g) != 1 || obj(g[0])["level"] != "read" {
		t.Fatalf("who may answer: %v", g)
	}
	if st, _, _ := ac.formPage(t, "/p/f/"+token); st != 403 {
		t.Fatalf("someone not chosen: %d", st)
	}
	if st, _, _ := bc.formPost(t, token, map[string][]string{"q.come": {"Yes"}}, nil); st != 303 {
		t.Fatalf("someone chosen: %d", st)
	}

	// Dates: a form that opens tomorrow says so.
	tomorrow := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "signed_in", "opensAt": tomorrow}), 200)
	if st, _, page := bc.formPage(t, "/p/f/"+token); st != 403 || !strings.Contains(page, "This form opens on") {
		t.Fatalf("before it opens: %d", st)
	}
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "signed_in", "closesAt": tomorrow, "opensAt": tomorrow}), 422)

	// The audit names who changed who may answer.
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action LIKE 'forms.%' AND target_id = $1`, fmt.Sprint(id)); n < 5 {
		t.Fatalf("audit entries: %d", n)
	}

	// Deleting the form keeps its table and answers; deleting a form's
	// table in Tables takes the form and its link with it.
	must(t, ac.do("DELETE", base, nil), 404)
	must(t, oc.do("DELETE", base, nil), 204)
	if n := e.dbCount(`SELECT count(*) FROM tbl_rows WHERE table_id = $1`, table); n != 5 {
		t.Fatalf("answers after the form went: %d", n)
	}
	second := must(t, oc.do("POST", "/api/v1/forms", map[string]any{"title": "Retreat"}), 201).body
	sid, stable := int64(second["id"].(float64)), int64(second["tableId"].(float64))
	if tt := must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d", stable), nil), 200).body; tt["title"] != "Retreat (2)" {
		t.Fatalf("a second table of the same name: %v", tt["title"])
	}
	must(t, oc.do("PUT", fmt.Sprintf("/api/v1/forms/%d/settings", sid), map[string]any{"state": "open", "audience": "anyone"}), 200)
	must(t, oc.do("DELETE", fmt.Sprintf("/api/v1/tables/%d", stable), nil), 204)
	if n := e.dbCount(`SELECT count(*) FROM forms WHERE id = $1`, sid) + e.dbCount(`SELECT count(*) FROM public_links WHERE kind = 'form' AND target_id = $1`, sid); n != 0 {
		t.Fatalf("a form whose table went: %d left", n)
	}
}

// makeForm makes a form as c with these questions and settings, and
// gives back its id, token and table.
func makeForm(t *testing.T, c *client, title string, body, settings map[string]any) (int64, string, int64) {
	t.Helper()
	made := must(t, c.do("POST", "/api/v1/forms", map[string]any{"title": title}), 201).body
	id := int64(made["id"].(float64))
	must(t, c.do("PUT", fmt.Sprintf("/api/v1/forms/%d", id), map[string]any{"version": made["version"], "title": title, "body": body}), 200)
	must(t, c.do("PUT", fmt.Sprintf("/api/v1/forms/%d/settings", id), settings), 200)
	addr := made["address"].(string)
	return id, addr[strings.LastIndex(addr, "/")+1:], int64(made["tableId"].(float64))
}

func oneQuestion(q map[string]any) map[string]any {
	return map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": []any{q}}}}
}

// TestFormsSaveWhileAnswering: questions saved while answers come in
// never fail on the server: a save and an answer take the form's row
// before the table's, in that order both, so neither waits on the other
// in a circle (on the code before, 40 rounds gave 500s from Postgres'
// deadlock detection). An answer may be refused because the form
// changed under it (409); never a 5xx.
func TestFormsSaveWhileAnswering(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	body := oneQuestion(map[string]any{"id": "a", "kind": "short", "title": "Name"})
	id, token, _ := makeForm(t, oc, "Busy", body, map[string]any{"state": "open", "audience": "anyone"})
	var bad []string
	var mu sync.Mutex
	note := func(s string) { mu.Lock(); bad = append(bad, s); mu.Unlock() }
	for round := range 40 {
		var wg sync.WaitGroup
		wg.Add(5)
		go func() {
			defer wg.Done()
			f := must(t, oc.do("GET", fmt.Sprintf("/api/v1/forms/%d", id), nil), 200).body
			r := oc.do("PUT", fmt.Sprintf("/api/v1/forms/%d", id), map[string]any{"version": f["version"], "title": fmt.Sprintf("Busy %d", round), "body": f["body"]})
			if r.status >= 500 {
				note(fmt.Sprintf("save %d: %d %s", round, r.status, r.raw))
			}
		}()
		for range 4 {
			go func() {
				defer wg.Done()
				st, _, page := anon.formPost(t, token, map[string][]string{"q.a": {"Ada"}}, nil)
				if st >= 500 {
					note(fmt.Sprintf("answer %d: %d %.200s", round, st, page))
				}
			}()
		}
		wg.Wait()
	}
	if len(bad) > 0 {
		t.Fatalf("%d failures on the server, first: %s", len(bad), bad[0])
	}
}

// TestFormsSummaryKeepsTablesRules: the summary adds up only what the
// reader may read in Tables: on a table whose rows are read by their
// makers only, someone who may edit but not manage it gets no summary of
// everyone's answers (on the code before: 200 with every row counted).
func TestFormsSummaryKeepsTablesRules(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	ada := e.user("ada", false, "")
	oc, ac, anon := e.client(), e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ac.signin("ada", pw), 200)
	id, token, table := makeForm(t, oc, "Private", oneQuestion(map[string]any{"id": "a", "kind": "short", "title": "Secret"}),
		map[string]any{"state": "open", "audience": "anyone"})
	if st, _, _ := anon.formPost(t, token, map[string][]string{"q.a": {"x"}}, nil); st != 303 {
		t.Fatalf("an answer: %d", st)
	}
	olu := e.dbCount(`SELECT id FROM users WHERE username = 'olu'`)
	must(t, oc.do("PUT", fmt.Sprintf("/api/v1/tables/%d/permissions", table), map[string]any{"grants": []any{
		map[string]any{"kind": "user", "id": olu, "level": "full"}, map[string]any{"kind": "user", "id": ada.ID, "level": "edit"}}}), 200)
	must(t, ac.do("GET", fmt.Sprintf("/api/v1/forms/%d/summary", id), nil), 200)
	must(t, oc.do("PUT", fmt.Sprintf("/api/v1/tables/%d", table), map[string]any{"title": "Private", "itemRead": "own"}), 200)
	must(t, ac.do("GET", fmt.Sprintf("/api/v1/forms/%d/summary", id), nil), 403)
	must(t, oc.do("GET", fmt.Sprintf("/api/v1/forms/%d/summary", id), nil), 200)
}

// TestFormsRefusedBeforeUpload: a form that takes no answers says so
// before anything sent is read (on the code before, a large upload was
// read and spooled first, then refused as too large).
func TestFormsRefusedBeforeUpload(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	_, token, _ := makeForm(t, oc, "Papers", oneQuestion(map[string]any{"id": "f", "kind": "file", "title": "Paper", "maxMb": 1}),
		map[string]any{"state": "closed", "audience": "anyone"})
	big := strings.Repeat("x", 3<<20)
	st, _, page := anon.formPost(t, token, nil, map[string][2]string{"q.f": {"paper.pdf", big}})
	if st != 403 || !strings.Contains(page, "not taking answers") {
		t.Fatalf("a closed form: %d %.200s", st, page)
	}
}

// TestFormsColumnsChangedInTables: what the owner does to the answers'
// table in Tables never leaves people unable to answer (on the code
// before: every answer 409 once a question's column was deleted, 422
// once a column was made required). The answer is kept without what has
// no column, the owner is told on the form, and saving it repairs it.
func TestFormsColumnsChangedInTables(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	body := map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": []any{
		map[string]any{"id": "a", "kind": "short", "title": "Name"},
		map[string]any{"id": "b", "kind": "single", "title": "Colour", "choices": []string{"Red", "Blue"}},
	}}}}
	id, token, table := makeForm(t, oc, "Colours", body, map[string]any{"state": "open", "audience": "anyone"})
	base := fmt.Sprintf("/api/v1/tables/%d", table)
	cols := list(must(t, oc.do("GET", base+"/rows", nil), 200), "columns")
	colOf := map[string]map[string]any{}
	for _, c := range cols {
		colOf[obj(c)["title"].(string)] = obj(c)
	}
	// Name's column deleted, Blue taken out of Colour's choices, the
	// Respondent column and a new column made required.
	must(t, oc.do("DELETE", fmt.Sprintf("%s/columns/%d", base, int64(colOf["Name"]["id"].(float64))), nil), 204)
	must(t, oc.do("PUT", fmt.Sprintf("%s/columns/%d", base, int64(colOf["Colour"]["id"].(float64))), map[string]any{"title": "Colour",
		"settings": map[string]any{"choices": []string{"Red"}}}), 200)
	must(t, oc.do("PUT", fmt.Sprintf("%s/columns/%d", base, int64(colOf["Respondent"]["id"].(float64))), map[string]any{"title": "Respondent", "required": true}), 200)
	must(t, oc.do("POST", base+"/columns", map[string]any{"title": "Checked", "kind": "boolean", "required": true}), 201)
	if st, _, page := anon.formPost(t, token, map[string][]string{"q.a": {"Ada"}, "q.b": {"Blue"}}, nil); st != 303 {
		t.Fatalf("an answer after the table changed: %d %.300s", st, page)
	}
	if n := e.dbCount(`SELECT count(*) FROM tbl_rows WHERE table_id = $1`, table); n != 1 {
		t.Fatalf("rows: %d", n)
	}
	f := must(t, oc.do("GET", fmt.Sprintf("/api/v1/forms/%d", id), nil), 200).body
	if n := len(list(resp{body: f}, "attention")); n < 3 {
		t.Fatalf("the owner is told: %v", f["attention"])
	}
	// Saving repairs the form: Name gets a column again, Colour its choices.
	must(t, oc.do("PUT", fmt.Sprintf("/api/v1/forms/%d", id), map[string]any{"version": f["version"], "title": "Colours", "body": f["body"]}), 200)
	f = must(t, oc.do("GET", fmt.Sprintf("/api/v1/forms/%d", id), nil), 200).body
	for _, a := range list(resp{body: f}, "attention") {
		if s := a.(string); strings.Contains(s, "Name") || strings.Contains(s, "Colour") {
			t.Fatalf("still after saving: %v", f["attention"])
		}
	}
}

// TestFormsEditRefusalShowsNothing: someone who sends a change of another
// person's answer is refused without anything of that answer on the page
// (on the code before, the page said that answer had a file).
func TestFormsEditRefusalShowsNothing(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	e.user("ada", false, "")
	e.user("bo", false, "")
	oc, ac, bc := e.client(), e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ac.signin("ada", pw), 200)
	must(t, bc.signin("bo", pw), 200)
	id, token, _ := makeForm(t, oc, "Papers", oneQuestion(map[string]any{"id": "f", "kind": "file", "title": "Paper"}),
		map[string]any{"state": "open", "audience": "signed_in", "allowEdit": true})
	if st, _, _ := ac.formPost(t, token, nil, map[string][2]string{"q.f": {"ada.pdf", "%PDF ada"}}); st != 303 {
		t.Fatalf("ada's answer: %d", st)
	}
	row := e.dbCount(`SELECT row_id FROM form_answers WHERE form_id = $1`, id)
	st, _, page := bc.formPost(t, token, map[string][]string{"edit": {fmt.Sprint(row)}}, nil)
	if st != 403 || strings.Contains(page, "A file was sent") || strings.Contains(page, `name="edit"`) {
		t.Fatalf("bo changing ada's answer: %d %s", st, page)
	}
}
