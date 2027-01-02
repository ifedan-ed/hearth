package httpapi_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// formMade is a form made and saved with body, open with settings: its
// id, API base, token and table.
func formMade(t *testing.T, c *client, title string, body, settings map[string]any) (int64, string, string, int64) {
	t.Helper()
	made := must(t, c.do("POST", "/api/v1/forms", map[string]any{"title": title}), 201).body
	id := int64(made["id"].(float64))
	base := fmt.Sprintf("/api/v1/forms/%d", id)
	addr := made["address"].(string)
	must(t, c.do("PUT", base, map[string]any{"version": made["version"], "title": title, "body": body}), 200)
	if settings != nil {
		must(t, c.do("PUT", base+"/settings", settings), 200)
	}
	return id, base, addr[strings.LastIndex(addr, "/")+1:], int64(made["tableId"].(float64))
}

// TestFormsOtherAndRanking: Other's words go into their own column and
// the summary; a ranking's places become its order in the row, a place
// given twice is refused, and the summary gives each item's average
// place.
func TestFormsOtherAndRanking(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	_, base, token, table := formMade(t, oc, "Club", map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": []any{
		map[string]any{"id": "where", "kind": "single", "title": "Where", "choices": []string{"Home", "Office"}, "other": true, "required": true},
		map[string]any{"id": "order", "kind": "ranking", "title": "Order", "choices": []string{"Price", "Place", "Food"}},
	}}}}, map[string]any{"state": "open", "audience": "anyone"})
	cols := list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "columns")
	var titles []string
	for _, c := range cols {
		titles = append(titles, obj(c)["title"].(string))
	}
	if strings.Join(titles, "|") != "Respondent|Where|Where (Other)|Order" {
		t.Fatalf("columns %v", titles)
	}
	// The page offers Other with its line, and the ranking's places.
	if _, _, page := anon.formPage(t, "/p/f/"+token); !strings.Contains(page, `name="q.where.other"`) || !strings.Contains(page, `name="q.order.2"`) {
		t.Fatalf("the page: %s", page)
	}
	// Other with no words, a place twice: both refused, the page says why.
	st, _, page := anon.formPost(t, token, map[string][]string{"q.where": {"Other"}, "q.order.0": {"1"}, "q.order.1": {"1"}, "q.order.2": {"3"}}, nil)
	if st != 422 || !strings.Contains(page, "Say what your other answer is.") || !strings.Contains(page, "Put every item in order.") {
		t.Fatalf("refused: %d %s", st, page)
	}
	for i, places := range [][3]string{{"2", "3", "1"}, {"1", "2", "3"}} {
		where := []string{"Other"}
		if i == 1 {
			where = []string{"Home"}
		}
		st, _, page = anon.formPost(t, token, map[string][]string{"q.where": where, "q.where.other": {" Garden "},
			"q.order.0": {places[0]}, "q.order.1": {places[1]}, "q.order.2": {places[2]}}, nil)
		if st != 303 {
			t.Fatalf("answer %d: %d %s", i, st, page)
		}
	}
	rows := list(must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "rows")
	first := obj(obj(rows[0])["data"])
	if first["where"] != "Other" || first["where_other"] != "Garden" || fmt.Sprint(first["order"]) != "[Food Price Place]" {
		t.Fatalf("first row: %v", first)
	}
	if second := obj(obj(rows[1])["data"]); second["where_other"] != nil || second["where"] != "Home" {
		t.Fatalf("Other's words without Other are not kept: %v", second)
	}
	sum := must(t, oc.do("GET", base+"/summary", nil), 200).body
	qs := sum["questions"].([]any)
	where, order := obj(qs[0]), obj(qs[1])
	if fmt.Sprint(where["counts"]) != "[map[n:1 value:Home] map[n:0 value:Office] map[n:1 value:Other]]" || fmt.Sprint(where["other"]) != "[Garden]" {
		t.Fatalf("Other in the summary: %v", where)
	}
	if fmt.Sprint(order["ranks"]) != "[map[mean:1.5 n:2 value:Price] map[mean:2 n:2 value:Food] map[mean:2.5 n:2 value:Place]]" {
		t.Fatalf("ranks: %v", order["ranks"])
	}
}

// TestFormsQuiz: a quiz's answers are scored by the key; the person sees
// their score through the receipt in their thank-you page's address
// (right away, after review once released, or never); a receipt of no
// answer shows nothing; the owner's summary has the scores and each
// question's right answers.
func TestFormsQuiz(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	e.user("ada", false, "")
	oc, ac, anon := e.client(), e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ac.signin("ada", pw), 200)
	id, base, token, _ := formMade(t, oc, "Geography", map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": []any{
		map[string]any{"id": "cap", "kind": "single", "title": "Capital of Ghana", "choices": []string{"Accra", "Kumasi"}, "correct": []string{"Accra"}, "points": 3},
		map[string]any{"id": "river", "kind": "short", "title": "Longest river", "correct": []string{"Nile"}},
		map[string]any{"id": "name", "kind": "short", "title": "Your name"},
	}}}}, map[string]any{"state": "open", "audience": "anyone", "quiz": true, "showScore": "now"})
	// The key is the owner's: the page never carries it.
	if _, _, page := anon.formPage(t, "/p/f/"+token); strings.Contains(page, "Nile") {
		t.Fatal("the answer key is on the page")
	}
	st, loc, _ := anon.formPost(t, token, map[string][]string{"q.cap": {"Accra"}, "q.river": {"amazon"}, "q.name": {"Bo"}}, nil)
	if st != 303 || !strings.Contains(loc, "done=1&r=") {
		t.Fatalf("sent: %d %s", st, loc)
	}
	_, _, page := anon.formPage(t, loc)
	if !strings.Contains(page, "3 of 4 points") || !strings.Contains(page, "Longest river<span class=\"offstage\">: wrong") {
		t.Fatalf("the score: %s", page)
	}
	// A receipt of no answer of this form: the thank-you only.
	if _, _, page := anon.formPage(t, "/p/f/"+token+"?done=1&r=AAAAAAAAAAAAAAAAAAAAAA"); strings.Contains(page, "Your score") {
		t.Fatal("a made-up receipt showed a score")
	}
	_, loc2, _ := anon.formPost(t, token, map[string][]string{"q.cap": {"Kumasi"}, "q.river": {" nile "}}, nil)
	// After review: nothing until the scores are released, then the score.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone", "quiz": true, "showScore": "review"}), 200)
	if _, _, page := anon.formPage(t, loc2); strings.Contains(page, "points") || !strings.Contains(page, "once the answers are reviewed") {
		t.Fatalf("before review: %s", page)
	}
	must(t, ac.do("PUT", base+"/scores", map[string]any{"released": true}), 404)
	if f := must(t, oc.do("PUT", base+"/scores", map[string]any{"released": true}), 200).body; f["scoresReleased"] != true {
		t.Fatalf("released: %v", f)
	}
	if _, _, page := anon.formPage(t, loc2); !strings.Contains(page, "1 of 4 points") {
		t.Fatalf("after review: %s", page)
	}
	// Never: no score, not even released.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone", "quiz": true, "showScore": "never"}), 200)
	if _, _, page := anon.formPage(t, loc2); strings.Contains(page, "points") {
		t.Fatalf("never: %s", page)
	}
	sum := must(t, oc.do("GET", base+"/summary", nil), 200).body
	quiz := obj(sum["quiz"])
	if quiz["points"].(float64) != 4 || quiz["mean"].(float64) != 2 || quiz["least"].(float64) != 1 || quiz["most"].(float64) != 3 ||
		fmt.Sprint(quiz["counts"]) != "[map[n:1 value:1] map[n:1 value:3]]" {
		t.Fatalf("the scores: %v", quiz)
	}
	qs := sum["questions"].([]any)
	if obj(qs[0])["right"].(float64) != 1 || obj(qs[1])["right"].(float64) != 1 || obj(qs[2])["right"] != nil {
		t.Fatalf("right answers: %v", qs)
	}
	// Not a quiz any more: no scores in the summary, and no receipt.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone"}), 200)
	if sum := must(t, oc.do("GET", base+"/summary", nil), 200).body; sum["quiz"] != nil {
		t.Fatalf("a form no longer a quiz: %v", sum["quiz"])
	}
	if _, loc, _ := anon.formPost(t, token, map[string][]string{"q.cap": {"Accra"}}, nil); strings.Contains(loc, "&r=") {
		t.Fatalf("a receipt off a quiz: %s", loc)
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers WHERE form_id = $1 AND receipt IS NOT NULL`, id); n != 2 {
		t.Fatalf("receipts: %d", n)
	}
}

// headerPNG is a small picture, as a PNG.
func headerPNG(t *testing.T) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 64, 20))
	for x := range 64 {
		for y := range 20 {
			img.Set(x, y, color.RGBA{uint8(x * 4), 80, 120, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestFormsHeaderAndQR: a header picture uploaded or chosen from one's
// Files is kept in the form's folder of the owner's Files and shown on
// the form's page to whoever may open the form; something not a picture
// is refused; removing it deletes its file. The QR code is the form's
// address in SVG or PNG, for those who manage the form. A form framed by
// a space's page may be framed by Hearth's own pages only.
func TestFormsHeaderAndQR(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	e.user("ada", false, "")
	oc, ac, anon := e.client(), e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ac.signin("ada", pw), 200)
	_, base, token, _ := formMade(t, oc, "Picnic", map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": []any{
		map[string]any{"id": "name", "kind": "short", "title": "Name"},
	}}}}, map[string]any{"state": "open", "audience": "anyone"})
	pic := headerPNG(t)
	res, raw := oc.raw("PUT", base+"/header", strings.NewReader("not a picture at all"), nil)
	if res.StatusCode != 422 {
		t.Fatalf("not a picture: %d %s", res.StatusCode, raw)
	}
	res, raw = oc.raw("PUT", base+"/header", bytes.NewReader(pic), nil)
	if res.StatusCode != 200 || !strings.Contains(string(raw), `"header":"/p/f/`+token+`/header?v=`) {
		t.Fatalf("upload: %d %s", res.StatusCode, raw)
	}
	folder := list(must(t, oc.do("GET", "/api/v1/files/list?path=/Forms/Picnic", nil), 200), "children")
	if len(folder) != 1 || obj(folder[0])["name"] != "Header picture.png" {
		t.Fatalf("the form's folder: %v", folder)
	}
	_, _, page := anon.formPage(t, "/p/f/"+token)
	if !strings.Contains(page, `class="header-pic" src="/p/f/`+token+`/header?v=`) {
		t.Fatalf("the page has no picture: %s", page)
	}
	res, raw = anon.raw("GET", "/p/f/"+token+"/header", nil, nil)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "image/") || len(raw) == 0 {
		t.Fatalf("the picture to a stranger: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	// From one's Files: a copy in the form's folder, the old one gone.
	if r := oc.putBytes("/Pictures/beach.png", pic); r.status != 200 && r.status != 201 {
		t.Fatalf("put: %d", r.status)
	}
	must(t, ac.do("PUT", base+"/header/file", map[string]any{"path": "/Pictures/beach.png"}), 404)
	must(t, oc.do("PUT", base+"/header/file", map[string]any{"path": "/Pictures/beach.png"}), 200)
	folder = list(must(t, oc.do("GET", "/api/v1/files/list?path=/Forms/Picnic", nil), 200), "children")
	if len(folder) != 1 {
		t.Fatalf("one picture at a time: %v", folder)
	}
	must(t, oc.do("GET", "/api/v1/files/stat?path=/Pictures/beach.png", nil), 200)
	// For signed-in people only: a stranger gets no picture.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "signed_in"}), 200)
	if res, _ := anon.raw("GET", "/p/f/"+token+"/header", nil, nil); res.StatusCode != 404 {
		t.Fatalf("a stranger, signed-in form: %d", res.StatusCode)
	}
	if res, _ := ac.raw("GET", "/p/f/"+token+"/header?w=2048", nil, nil); res.StatusCode != 200 {
		t.Fatalf("a member: %d", res.StatusCode)
	}
	if f := must(t, oc.do("DELETE", base+"/header", nil), 200).body; f["header"] != nil {
		t.Fatalf("removed: %v", f["header"])
	}
	if folder := list(must(t, oc.do("GET", "/api/v1/files/list?path=/Forms/Picnic", nil), 200), "children"); len(folder) != 0 {
		t.Fatalf("the removed picture's file: %v", folder)
	}

	// A picture the owner has moved out of the form's folder is theirs.
	res, raw = oc.raw("PUT", base+"/header", bytes.NewReader(pic), nil)
	if res.StatusCode != 200 {
		t.Fatalf("upload again: %d %s", res.StatusCode, raw)
	}
	must(t, oc.do("POST", "/api/v1/files/move", map[string]any{"from": "/Forms/Picnic/Header picture.png", "to": "/Pictures/mine.png"}), 200)
	must(t, oc.do("DELETE", base+"/header", nil), 200)
	must(t, oc.do("GET", "/api/v1/files/stat?path=/Pictures/mine.png", nil), 200)

	// The QR code.
	res, raw = oc.raw("GET", base+"/qr", nil, nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(string(raw), "<svg") {
		t.Fatalf("svg: %d %s", res.StatusCode, raw)
	}
	res, raw = oc.raw("GET", base+"/qr?format=png&download=true", nil, nil)
	if res.StatusCode != 200 || !bytes.HasPrefix(raw, []byte("\x89PNG")) || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("png: %d %v", res.StatusCode, res.Header)
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(raw)); err != nil || cfg.Width < 200 {
		t.Fatalf("the PNG: %v %v", cfg, err)
	}
	if res, _ := ac.raw("GET", base+"/qr", nil, nil); res.StatusCode != 404 {
		t.Fatalf("someone else's form's code: %d", res.StatusCode)
	}

	// Framing: only ?embed=1, and only by Hearth's own pages.
	res, _ = oc.raw("GET", "/p/f/"+token, nil, nil)
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") || res.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("not framed: %v", res.Header)
	}
	res, raw = oc.raw("GET", "/p/f/"+token+"?embed=1", nil, nil)
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'") || res.Header.Get("X-Frame-Options") != "SAMEORIGIN" ||
		!strings.Contains(string(raw), `name="embed" value="1"`) {
		t.Fatalf("framed: %v", res.Header)
	}
}

// TestFormsInSpacePages: a page's form block names a form by its token;
// one that names no form is refused; a published page shows it as a link
// to the form's own page.
func TestFormsInSpacePages(t *testing.T) {
	w := newSpaceWorld(t)
	_, _, token, _ := formMade(t, w.owner, "Sign-up", map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": []any{
		map[string]any{"id": "name", "kind": "short", "title": "Name"},
	}}}}, map[string]any{"state": "open", "audience": "signed_in"})
	block := func(tok string) map[string]any {
		return map[string]any{"kind": "page", "title": "Join us " + tok[:4], "content": map[string]any{"blocks": []any{
			map[string]any{"id": "f1", "kind": "form", "span": 3, "title": "Sign up", "formToken": tok}}}}
	}
	must(t, w.owner.do("POST", w.base+"/pages", block("ZZZZZZZZZZZZZZZZZZZZZZ")), 422)
	page := num(t, must(t, w.owner.do("POST", w.base+"/pages", block(token)), 201).body, "id")
	got := must(t, w.member.do("GET", fmt.Sprintf("%s/pages/%d", w.base, page), nil), 200).body
	if !strings.Contains(fmt.Sprint(got), token) {
		t.Fatalf("the page: %v", got)
	}
	// A member of the space who may answer opens it framed.
	if st, _, body := w.member.formPage(t, "/p/f/"+token+"?embed=1"); st != 200 || !strings.Contains(body, "data-embed") {
		t.Fatalf("framed for a member: %d", st)
	}
}
