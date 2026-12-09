package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"hearth/internal/audit"
)

// TestFormsKeepDeletedRespondentsName (Maintainer, 2026-12-09): when someone
// who answered a form is deleted, their answers stay, and the answers'
// table and its CSV and Excel exports still give their name as it was
// when they answered: the Respondent column and "Created by" both, never
// blank. A form for anyone with the link records no name, not even a
// signed-in person's, and nobody's email is kept.
func TestFormsKeepDeletedRespondentsName(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	e.user("ada", false, "")
	e.setProfile("ada", "Ada Lovelace", "ada@example.com")
	oc, ac := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ac.signin("ada", pw), 200)
	body := oneQuestion(map[string]any{"id": "c", "kind": "short", "title": "Colour"})

	// A members' form, answered by Ada; a form for anyone, answered by
	// Ada signed in.
	id, token, table := makeForm(t, oc, "Colours", body, map[string]any{"state": "open", "audience": "signed_in"})
	if st, _, page := ac.formPage(t, "/p/f/"+token); st != 200 || !strings.Contains(page, "Answering as Ada Lovelace") {
		t.Fatalf("a member's page: %d", st)
	}
	if st, _, _ := ac.formPost(t, token, map[string][]string{"q.c": {"Blue"}}, nil); st != 303 {
		t.Fatalf("a member's answer: %d", st)
	}
	openID, openToken, openTable := makeForm(t, oc, "Open colours", body, map[string]any{"state": "open", "audience": "anyone"})
	if st, _, _ := ac.formPost(t, openToken, map[string][]string{"q.c": {"Green"}}, nil); st != 303 {
		t.Fatalf("an answer to a form for anyone: %d", st)
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers WHERE form_id = $1 AND respondent_name = 'Ada Lovelace' AND respondent_id IS NOT NULL`, id); n != 1 {
		t.Fatalf("the name kept with the answer: %d", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers WHERE form_id = $1 AND respondent_id IS NULL AND respondent_name IS NULL`, openID); n != 1 {
		t.Fatalf("a form for anyone recorded who answered: %d", n)
	}

	// Ada's account is deleted for good.
	ada := e.dbCount(`SELECT id FROM users WHERE username = 'ada'`)
	if err := e.app.Users.DeleteNow(context.Background(), audit.Actor{Name: "test"}, ada); err != nil {
		t.Fatal(err)
	}
	if n := e.dbCount(`SELECT count(*) FROM users WHERE id = $1`, ada); n != 0 {
		t.Fatal("the account is still there")
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers a JOIN tbl_rows r ON r.id = a.row_id
		WHERE a.form_id = $1 AND a.respondent_id IS NULL AND a.respondent_name = 'Ada Lovelace' AND r.created_by IS NULL`, id); n != 1 {
		t.Fatalf("the answer after the account went: %d", n)
	}

	// The answers' table: the Respondent column and Created by.
	rows := list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "rows")
	if len(rows) != 1 {
		t.Fatalf("answers: %v", rows)
	}
	r := obj(rows[0])
	if obj(r["data"])["title"] != "Ada Lovelace" || obj(r["data"])["colour"] != "Blue" || r["createdBy"] != nil || r["createdByName"] != "Ada Lovelace" {
		t.Fatalf("the answer's row: %v", r)
	}
	// The form for anyone still names nobody.
	open := list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", openTable), nil), 200), "rows")
	if len(open) != 1 || obj(obj(open[0])["data"])["title"] != nil || obj(open[0])["createdByName"] != nil {
		t.Fatalf("an answer to a form for anyone: %v", open)
	}

	// The exports: the Answers tab's (every column) and with Created by.
	export := func(query string) []byte {
		t.Helper()
		res, err := oc.hc.Get(e.base + fmt.Sprintf("/api/v1/tables/%d/export?%s", table, query))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("export %s: %d %s", query, res.StatusCode, b)
		}
		return b
	}
	// The view's columns: Respondent, the question, then Modified.
	if got := strings.TrimPrefix(string(export("format=csv")), "\ufeff"); !strings.HasPrefix(got, "Respondent,Colour,Modified\nAda Lovelace,Blue,") {
		t.Fatalf("the CSV: %q", got)
	}
	if got := strings.TrimPrefix(string(export("format=csv&columns=title,created_by,colour")), "\ufeff"); got != "Respondent,Created by,Colour\nAda Lovelace,Ada Lovelace,Blue\n" {
		t.Fatalf("the CSV with Created by: %q", got)
	}
	for _, q := range []string{"format=xlsx", "format=xlsx&columns=created_by,colour"} {
		text := workbookText(t, export(q))
		if !strings.Contains(text, "Ada Lovelace") || strings.Contains(text, "ada@example.com") {
			t.Fatalf("the workbook (%s): %s", q, text)
		}
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers a JOIN tbl_rows r ON r.id = a.row_id WHERE r.data::text LIKE '%ada@example.com%' OR a.respondent_name LIKE '%@%'`); n != 0 {
		t.Fatalf("an email kept with an answer: %d", n)
	}
}

// workbookText is every XML part of an .xlsx, joined: enough to find a
// cell's text, shared or inline.
func workbookText(t *testing.T, b []byte) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, f := range z.File {
		if !strings.HasSuffix(f.Name, ".xml") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		x, _ := io.ReadAll(rc)
		rc.Close()
		out.Write(x)
	}
	return out.String()
}
