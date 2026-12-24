package httpapi_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"hearth/internal/interviews"
)

// An interview day's scores (internal/interviews/scores.go): who reads and
// writes which sheet, what a table without names holds, and who gets an
// application.

const applicationPDF = "%PDF-1.4 the application of "

// sheetOf is the API's address of an interviewer's sheet on an applicant.
func sheetOf(interviewer, applicant map[string]any) string {
	return fmt.Sprintf("%s/applicants/%.0f/sheet", ownPage(interviewer), applicant["id"])
}

func applicationOf(interviewer, applicant map[string]any) string {
	return strings.TrimSuffix(sheetOf(interviewer, applicant), "sheet") + "application"
}

func score(marks map[string]any, notes string, done bool) map[string]any {
	return map[string]any{"marks": marks, "notes": notes, "done": done}
}

// meets says whether the timetable has the applicant in the room.
func (i *interviewDay) meets(room, applicant int) bool {
	return slices.ContainsFunc(i.d["places"].([]any), func(p any) bool {
		return p.(map[string]any)["room"] == i.room(room)["id"] && p.(map[string]any)["applicant"] == i.applicant(applicant)["id"]
	})
}

// scoreAll gives every applicant an application and has every interviewer
// send a sheet on each applicant they meet.
func (i *interviewDay) scoreAll(e *env) {
	i.t.Helper()
	for a := range i.d["applicants"].([]any) {
		i.do("PUT", fmt.Sprintf("/applicants/%.0f/application", i.applicant(a)["id"]), []byte(applicationPDF+i.applicant(a)["name"].(string)))
		for r := range i.d["rooms"].([]any) {
			if i.meets(r, a) {
				must(i.t, e.client().do("PUT", sheetOf(i.interviewer(r), i.applicant(a)), score(map[string]any{"1": 1 + (a+r)%5}, "Private note on "+i.applicant(a)["name"].(string), true)), 200)
			}
		}
	}
}

func (i *interviewDay) scores() resp {
	i.t.Helper()
	return must(i.t, i.c.do("GET", i.base+"/scores", nil), 200)
}

func (i *interviewDay) scoring(change map[string]any) resp {
	i.t.Helper()
	return must(i.t, i.c.do("PATCH", i.base+"/scores", change), 200)
}

func newScoredDay(t *testing.T) (*env, *interviewDay) {
	t.Helper()
	e := newEnv(t)
	e.user("alex", false, "user")
	e.user("ben", false, "user")
	c := e.client()
	must(t, c.signin("alex", pw), 200)
	i := newInterviewDay(t, e, c)
	i.do("POST", "/timetable", nil)
	return e, i
}

// TestInterviewSheets: an interviewer marks only whom they meet, reads the
// others' sheets only after sending their own, and changes nothing once
// scoring is closed.
func TestInterviewSheets(t *testing.T) {
	e, i := newScoredDay(t)
	anon := e.client()
	nair, okafor, amara := i.interviewer(0), i.interviewer(1), i.applicant(0)

	mine := must(t, anon.do("GET", sheetOf(nair, amara), nil), 200)
	if n := len(mine.body["criteria"].([]any)); n != 4 || mine.body["applicant"] != "Amara Osei" || mine.body["file"] != false {
		t.Fatalf("a new sheet: %s", mine.raw)
	}
	// Their page says whom each interview is about.
	if p := must(t, anon.do("GET", ownPage(nair), nil), 200); !strings.Contains(string(p.raw), fmt.Sprintf(`"applicant":%.0f`, amara["id"])) {
		t.Fatalf("no applicant on the interviewer's page: %s", p.raw)
	}

	// Saved while typing: nobody else reads it, nor counts it.
	must(t, anon.do("PUT", sheetOf(okafor, amara), score(map[string]any{"1": 5, "2": 4}, "Okafor's words", false)), 200)
	must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 2}, "Nair's words", false)), 200)
	if r := must(t, anon.do("GET", sheetOf(nair, amara), nil), 200); r.body["notes"] != "Nair's words" || len(r.body["others"].([]any)) != 0 {
		t.Fatalf("saved: %s", r.raw)
	}
	table := i.scores()
	row := table.body["rows"].([]any)[0].(map[string]any)
	if row["wanted"] != 2.0 || len(row["missing"].([]any)) != 2 || row["average"] != nil || strings.Contains(string(table.raw), "words") {
		t.Fatalf("nothing is sent yet: %s", table.raw)
	}

	// Okafor sends; Nair, who has not, reads nothing of it.
	if r := must(t, anon.do("PUT", sheetOf(okafor, amara), score(map[string]any{"1": 5, "2": 4}, "Okafor's words", true)), 200); len(r.body["others"].([]any)) != 0 || r.body["done"] != true {
		t.Fatalf("sent first: %s", r.raw)
	}
	for _, r := range []resp{anon.do("GET", sheetOf(nair, amara), nil), anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 2}, "Nair's words", false))} {
		if text := string(must(t, r, 200).raw); strings.Contains(text, "Okafor") || len(r.body["others"].([]any)) != 0 {
			t.Fatalf("another's sheet before sending one's own: %s", text)
		}
	}
	// An empty one is not sent, and marks are 1 to 5.
	must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{}, "", true)), 409)
	must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 6}, "", false)), 422)
	must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 0}, "", false)), 422)
	r := must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 2, "99": 5}, "Nair's words", true)), 200)
	if o := r.body["others"].([]any); len(o) != 1 || o[0].(map[string]any)["name"] != "Dr. Sam Okafor" || o[0].(map[string]any)["notes"] != "Okafor's words" {
		t.Fatalf("after sending: %s", r.raw)
	}
	// Changed after it was sent, it stays sent.
	if r = must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 3}, "Nair's words", false)), 200); r.body["done"] != true {
		t.Fatalf("changed after sending: %s", r.raw)
	}
	row = i.scores().body["rows"].([]any)[0].(map[string]any)
	// Nair's 3 and Okafor's 4.5; Communication 3 and 5.
	if row["average"] != 3.75 || row["each"].(map[string]any)["1"] != 4.0 || row["each"].(map[string]any)["2"] != 4.0 || len(row["missing"].([]any)) != 0 {
		t.Fatalf("the averages: %v", row)
	}

	// Somebody they never meet, a link that is not one, somebody else's day.
	i.do("PUT", fmt.Sprintf("/applicants/%.0f", i.applicant(2)["id"]), map[string]any{"name": "Hana Sato", "email": "hana@example.org", "out": false, "apart": []any{nair["id"]}})
	i.do("POST", "/timetable", nil)
	must(t, anon.do("GET", sheetOf(nair, i.applicant(2)), nil), 404)
	must(t, anon.do("PUT", sheetOf(nair, i.applicant(2)), score(map[string]any{"1": 5}, "", true)), 404)
	must(t, anon.do("GET", fmt.Sprintf("/api/v1/interview/%s/applicants/%.0f/sheet", strings.Repeat("a", 32), amara["id"]), nil), 404)
	ben := e.client()
	must(t, ben.signin("ben", pw), 200)
	must(t, ben.do("GET", i.base+"/scores", nil), 404)
	must(t, ben.do("PATCH", i.base+"/scores", map[string]any{"closed": true}), 404)
	must(t, ben.do("GET", i.base+"/scores.xlsx", nil), 404)
	must(t, e.client().do("GET", i.base+"/scores", nil), 401)

	// Criteria: renamed they keep their marks, taken away they lose them.
	i.scoring(map[string]any{"criteria": []any{map[string]any{"id": 1, "name": "Listening"}, map[string]any{"id": 0, "name": "Curiosity"}}})
	row = i.scores().body["rows"].([]any)[0].(map[string]any)
	if each := row["each"].(map[string]any); each["1"] != 4.0 || len(each) != 1 {
		t.Fatalf("after changing the criteria: %v", row)
	}
	must(t, i.c.do("PATCH", i.base+"/scores", map[string]any{"criteria": []any{map[string]any{"id": 0, "name": "A"}, map[string]any{"id": 0, "name": "a"}}}), 422)

	// Closed: read, not changed, until it is opened again.
	i.scoring(map[string]any{"closed": true})
	if r := must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 5}, "", true)), 409); r.code() != "interview_scores_closed" {
		t.Fatalf("closed: %s", r.raw)
	}
	if r := must(t, anon.do("GET", sheetOf(nair, amara), nil), 200); r.body["closed"] != true || r.body["marks"].(map[string]any)["1"] != 3.0 {
		t.Fatalf("read when closed: %s", r.raw)
	}
	i.scoring(map[string]any{"closed": false})
	must(t, anon.do("PUT", sheetOf(nair, amara), score(map[string]any{"1": 5}, "", true)), 200)
}

// workbookParts is every part of an .xlsx, by name.
func workbookParts(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		r.Close()
		out[f.Name] = string(b)
	}
	return out
}

// TestInterviewScoresBlind: with the names hidden, neither the table nor its
// file has a name, a note, an address or a number that leads to one; the
// order is another than the applicants' and stays; showing them is audited.
func TestInterviewScoresBlind(t *testing.T) {
	e, i := newScoredDay(t)
	more := []any{}
	for n := range 9 {
		more = append(more, map[string]any{"name": fmt.Sprintf("Person%d Tester%d", n, n)})
	}
	i.do("POST", "/applicants", map[string]any{"people": more})
	i.do("POST", "/timetable", nil)
	i.scoreAll(e)
	if s := i.scores().body["scoring"].(map[string]any); s["blind"] != false || s["filesHidden"] != false || s["closed"] != false {
		t.Fatalf("the switches of a new day: %v", s)
	}
	hidden := i.scoring(map[string]any{"blind": true})
	file := must(t, i.c.do("GET", i.base+"/scores.xlsx", nil), 200)
	texts := map[string]string{"the change": string(hidden.raw), "the table": string(i.scores().raw), "the file's headers": fmt.Sprint(file.header)}
	for name, part := range workbookParts(t, file.raw) {
		texts["the file's "+name] = part
	}
	secret := []string{"Private note", "Residency", "example.org"}
	for _, p := range append(slices.Clone(i.d["applicants"].([]any)), i.interviewer(0), i.interviewer(1)) {
		p := p.(map[string]any)
		secret = append(secret, strings.Fields(strings.TrimPrefix(p["name"].(string), "Dr. "))...)
	}
	for what, text := range texts {
		for _, word := range secret {
			if strings.Contains(text, word) {
				t.Errorf("%s says %q: %s", what, word, text)
			}
		}
	}
	rows := hidden.body["rows"].([]any)
	for n, r := range rows {
		r := r.(map[string]any)
		if r["name"] != fmt.Sprintf("Applicant %d", n+1) || len(r["missing"].([]any)) != 0 || r["wanted"] != 2.0 {
			t.Fatalf("row %d: %v", n, r)
		}
		// Only these fields: anything new here is thought about first.
		for k := range r {
			if !slices.Contains([]string{"name", "average", "each", "sheets", "wanted", "missing"}, k) {
				t.Errorf("a row without names has %q", k)
			}
		}
	}
	if len(rows) != 12 {
		t.Fatalf("%d rows", len(rows))
	}
	// Twelve applicants in the order they were typed: one chance in 479
	// million. Read again, and with one more, everybody keeps their number.
	order := func() []int64 {
		t.Helper()
		got, err := e.app.Pool.Query(t.Context(), `SELECT id FROM interview_people WHERE blind_no IS NOT NULL ORDER BY blind_no`)
		if err != nil {
			t.Fatal(err)
		}
		defer got.Close()
		var ids []int64
		for got.Next() {
			var id int64
			if err := got.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	first := order()
	if slices.IsSorted(first) {
		t.Fatalf("the numbers follow the order the applicants were typed in: %v", first)
	}
	if again := i.scores(); fmt.Sprint(again.body["rows"]) != fmt.Sprint(rows) {
		t.Fatalf("another order the second time: %s", again.raw)
	}
	i.do("POST", "/applicants", map[string]any{"people": []any{map[string]any{"name": "Zoe Late"}}})
	if next := order(); len(next) != 13 || !slices.Equal(next[:12], first) {
		t.Fatalf("the numbers were %v, are %v", first, next)
	}
	// An interviewer who has sent theirs reads marks, not whose they are.
	if r := must(t, e.client().do("GET", sheetOf(i.interviewer(0), i.applicant(0)), nil), 200); len(r.body["others"].([]any)) != 1 || strings.Contains(string(r.raw), "Okafor") || strings.Contains(fmt.Sprint(r.body["others"]), "Private note") {
		t.Fatalf("another's sheet with the names hidden: %s", r.raw)
	}

	// Shown: the names and notes are back, in the audit log and the file.
	audited := func() (n int) {
		t.Helper()
		if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = $1 AND actor_name = 'alex'`, interviews.AuditNamesShown).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := audited(); n != 0 {
		t.Fatalf("%d entries before they were shown", n)
	}
	shown := i.scoring(map[string]any{"blind": false})
	if !strings.Contains(string(shown.raw), "Amara Osei") || !strings.Contains(string(shown.raw), "Private note") || audited() != 1 {
		t.Fatalf("shown: %d entries, %s", audited(), shown.raw)
	}
}

// TestInterviewScoresFile: with names, the file has them and the notes, and
// what somebody typed is text there, never a formula.
func TestInterviewScoresFile(t *testing.T) {
	e, i := newScoredDay(t)
	const formula = `=HYPERLINK("https://example.org","x")`
	must(t, e.client().do("PUT", sheetOf(i.interviewer(0), i.applicant(0)), score(map[string]any{"1": 4}, formula, true)), 200)
	i.do("PUT", fmt.Sprintf("/applicants/%.0f", i.applicant(0)["id"]), map[string]any{"name": "=1+1", "email": "", "out": false, "apart": []any{}})
	file := must(t, i.c.do("GET", i.base+"/scores.xlsx", nil), 200)
	if !strings.Contains(file.header.Get("Content-Disposition"), `"Scores.xlsx"`) {
		t.Fatalf("the file's name: %s", file.header.Get("Content-Disposition"))
	}
	sheet := workbookParts(t, file.raw)["xl/worksheets/sheet1.xml"]
	for _, text := range []string{"=1+1", "=HYPERLINK(&quot;https://example.org&quot;,&quot;x&quot;)"} {
		if !strings.Contains(sheet, `t="inlineStr"><is><t xml:space="preserve">`+text+`<`) {
			t.Errorf("%s is not a text in %s", text, sheet)
		}
	}
	if strings.Contains(sheet, "<f>") || !strings.Contains(sheet, "Dr. Priya Nair") || !strings.Contains(sheet, "<v>4</v>") {
		t.Fatalf("the sheet: %s", sheet)
	}
}

// TestInterviewApplications: an application is read by those who meet the
// applicant, not by others, nor once it is hidden, except by those chosen.
func TestInterviewApplications(t *testing.T) {
	e, i := newScoredDay(t)
	anon := e.client()
	nair, okafor, amara := i.interviewer(0), i.interviewer(1), i.applicant(0)
	at := fmt.Sprintf("/applicants/%.0f/application", amara["id"])
	must(t, anon.do("GET", applicationOf(nair, amara), nil), 404)
	must(t, i.c.do("PUT", i.base+at, []byte("PK not a PDF")), 422)
	i.do("PUT", at, []byte(applicationPDF+"Amara, first"))
	i.do("PUT", at, []byte(applicationPDF+"Amara"))
	list := must(t, i.c.do("GET", "/api/v1/files/list?path=/Interviews/Residency%20interviews", nil), 200)
	if c := list.body["children"].([]any); len(c) != 1 {
		t.Fatalf("the application before was left in Files: %s", list.raw)
	}
	read := func(who map[string]any, status int, offered bool) {
		t.Helper()
		if s := must(t, anon.do("GET", sheetOf(who, amara), nil), 200); s.body["file"] != offered {
			t.Fatalf("offered: %s", s.raw)
		}
		r := must(t, anon.do("GET", applicationOf(who, amara), nil), status)
		if status == 200 && (string(r.raw) != applicationPDF+"Amara" || strings.Contains(r.header.Get("Content-Disposition"), "Amara")) {
			t.Fatalf("the application: %v %s", r.header, r.raw)
		}
		if status != 200 && strings.Contains(string(r.raw), "%PDF") {
			t.Fatalf("refused, and sent: %s", r.raw)
		}
	}
	read(nair, 200, true)
	i.scoring(map[string]any{"filesHidden": true})
	read(nair, 404, false)
	i.scoring(map[string]any{"filesFor": []any{okafor["id"]}})
	read(nair, 404, false)
	read(okafor, 200, true)
	i.scoring(map[string]any{"filesHidden": false})
	read(nair, 200, true)
	must(t, anon.do("GET", applicationOf(amara, amara), nil), 404)

	// Gone with the applicant.
	i.do("DELETE", fmt.Sprintf("/applicants/%.0f", amara["id"]), nil)
	if c := must(t, i.c.do("GET", "/api/v1/files/list?path=/Interviews/Residency%20interviews", nil), 200).body["children"].([]any); len(c) != 0 {
		t.Fatalf("the application of somebody deleted: %v", c)
	}
}
