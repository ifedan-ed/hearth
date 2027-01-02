package httpapi_test

// Deck's start dates, covers, links between cards, notification
// settings per board, and attachments kept through export, import and
// duplicate (newDeckWorld: dan owns the board, eve reads, ann edits).

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
)

// TestDeckStartDates: a start goes with the due date (never after it),
// shows on the card and in the calendar's range as a span.
func TestDeckStartDates(t *testing.T) {
	w := newDeckWorld(t)
	card := fmt.Sprintf("/api/v1/deck/cards/%d", w.card)
	start := time.Date(2031, 3, 2, 9, 0, 0, 0, time.UTC)
	due := time.Date(2031, 3, 6, 17, 0, 0, 0, time.UTC)
	c := must(t, w.dan.do("PATCH", card, map[string]any{"startAt": start, "dueAt": due}), 200).body
	if c["startAt"] != "2031-03-02T09:00:00Z" || c["dueAt"] != "2031-03-06T17:00:00Z" {
		t.Fatalf("%v", c)
	}
	// A due date before the start is refused, either way round.
	if r := w.dan.do("PATCH", card, map[string]any{"dueAt": start.Add(-time.Hour)}); r.status != 422 || r.code() != "bad_start" {
		t.Fatalf("due before start: %d %s", r.status, r.raw)
	}
	if r := w.dan.do("PATCH", card, map[string]any{"startAt": due.Add(time.Hour)}); r.status != 422 || r.code() != "bad_start" {
		t.Fatalf("start after due: %d %s", r.status, r.raw)
	}
	// The calendar's range finds a card by its span: a week that holds
	// only the start finds it, one before it does not.
	in := func(from, to time.Time) bool {
		r := must(t, w.eve.do("GET", "/api/v1/deck/due?from="+from.Format(time.RFC3339)+"&to="+to.Format(time.RFC3339), nil), 200)
		found := strings.Contains(string(r.raw), "Order seeds")
		if found && !strings.Contains(string(r.raw), `"startAt":"2031-03-02T09:00:00Z"`) {
			t.Fatalf("no start in the calendar's card: %s", r.raw)
		}
		return found
	}
	if !in(start.Add(-time.Hour), start.Add(time.Hour)) {
		t.Fatal("the span's first day did not find the card")
	}
	if in(start.Add(-48*time.Hour), start.Add(-time.Hour)) {
		t.Fatal("a range before the start found the card")
	}
	// Its history says so; clearing takes it away.
	h := must(t, w.dan.do("GET", card+"/activity", nil), 200)
	if !strings.Contains(string(h.raw), "card_start_set") {
		t.Fatalf("%s", h.raw)
	}
	c = must(t, w.dan.do("PATCH", card, map[string]any{"clearStart": true}), 200).body
	if _, ok := c["startAt"]; ok {
		t.Fatalf("%v", c)
	}
	// A new card may start with both.
	nc := must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", w.todo), map[string]any{"title": "Plant", "startAt": start, "dueAt": due}), 201).body
	if nc["startAt"] != "2031-03-02T09:00:00Z" {
		t.Fatalf("%v", nc)
	}
}

// testPNG is a small picture.
func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 40))
	for x := 0; x < 64; x++ {
		for y := 0; y < 40; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 4), G: 120, B: 200, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestDeckCovers: the first picture attached becomes the cover; another
// can be chosen, never a file that is not a picture or not on the card;
// taking the cover's file off the card takes the cover away.
func TestDeckCovers(t *testing.T) {
	w := newDeckWorld(t)
	attach := fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card)
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/notes.txt", []byte("notes")), 200)
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/a.png", testPNG(t)), 200)
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/b.png", testPNG(t)), 200)
	text := num(t, must(t, w.dan.do("POST", attach, map[string]any{"path": "/notes.txt"}), 201).body, "id")
	card := func() map[string]any {
		return must(t, w.eve.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 200).body
	}
	if _, ok := card()["cover"]; ok {
		t.Fatal("a text file became the cover")
	}
	a := num(t, must(t, w.dan.do("POST", attach, map[string]any{"path": "/a.png"}), 201).body, "id")
	b := num(t, must(t, w.ann.do("PUT", fmt.Sprintf("/api/v1/deck/cards/%d/upload?name=b.png", w.card), testPNG(t)), 201).body, "id")
	if c := card(); num(t, c, "cover") != a {
		t.Fatalf("first picture not the cover: %v", c)
	}
	cover := fmt.Sprintf("/api/v1/deck/cards/%d/cover", w.card)
	must(t, w.ann.do("PUT", cover, map[string]any{"attachment": b}), 200)
	if c := card(); num(t, c, "cover") != b {
		t.Fatalf("%v", c)
	}
	// Not a picture; another card's picture; a reader.
	if r := w.dan.do("PUT", cover, map[string]any{"attachment": text}); r.status != 422 || r.code() != "not_picture" {
		t.Fatalf("text cover: %d %s", r.status, r.raw)
	}
	other := w.newCard(t, w.dan, w.todo, "Other")
	if r := w.dan.do("PUT", fmt.Sprintf("/api/v1/deck/cards/%d/cover", other), map[string]any{"attachment": a}); r.status != 422 {
		t.Fatalf("another card's picture: %d %s", r.status, r.raw)
	}
	must(t, w.eve.do("PUT", cover, map[string]any{"attachment": a}), 403)
	// The picture for a reader, as the person who attached it reads it
	// (needs the picture engine; without it there is no thumbnail).
	r := w.eve.do("GET", fmt.Sprintf("/api/v1/deck/attachments/%d/preview?w=320", b), nil)
	switch r.status {
	case 200:
		if _, _, err := image.Decode(bytes.NewReader(r.raw)); err != nil {
			t.Fatalf("not a picture: %v", err)
		}
	case 404:
		if r.code() != "no_preview" {
			t.Fatalf("%s", r.raw)
		}
	default:
		t.Fatalf("preview: %d %s", r.status, r.raw)
	}
	if r := w.eve.do("GET", fmt.Sprintf("/api/v1/deck/attachments/%d/preview", text), nil); r.status != 404 {
		t.Fatalf("text preview: %d", r.status)
	}
	// Off the card, off the cover; none chosen is allowed too.
	must(t, w.ann.do("DELETE", fmt.Sprintf("/api/v1/deck/attachments/%d", b), nil), 204)
	if _, ok := card()["cover"]; ok {
		t.Fatal("cover left after its attachment went")
	}
	must(t, w.dan.do("PUT", cover, map[string]any{"attachment": a}), 200)
	must(t, w.dan.do("PUT", cover, map[string]any{"attachment": 0}), 200)
	if _, ok := card()["cover"]; ok {
		t.Fatal("cover not taken away")
	}
}

// TestDeckCardLinks: a link shows on both cards, across boards, only to
// those who can read the other card; it is made once per pair.
func TestDeckCardLinks(t *testing.T) {
	w := newDeckWorld(t)
	second := w.newCard(t, w.dan, w.doing, "Build the bed")
	// A board of dan's own that ann cannot see.
	private := num(t, must(t, w.dan.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Private", "color": "0082c9"}), 201).body, "id")
	pst := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", private), map[string]any{"title": "Inbox"}), 200).body, "id")
	secret := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", pst), map[string]any{"title": "Secret plan"}), 201).body, "id")
	links := func(c *client, card int64) resp {
		return must(t, c.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/links", card), nil), 200)
	}
	link := func(c *client, card, other int64) resp {
		return c.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/links", card), map[string]any{"card": other})
	}
	must(t, link(w.ann, w.card, second), 204)
	must(t, link(w.ann, second, w.card), 204) // the same pair: nothing new
	if r := links(w.eve, second); len(list(r, "cards")) != 1 || !strings.Contains(string(r.raw), "Order seeds") {
		t.Fatalf("both ways: %s", r.raw)
	}
	if c := must(t, w.eve.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 200).body; num(t, c, "links") != 1 {
		t.Fatalf("count: %v", c)
	}
	// To itself; to a card ann cannot read; as a reader.
	if r := link(w.ann, w.card, w.card); r.status != 422 {
		t.Fatalf("self: %d", r.status)
	}
	must(t, link(w.ann, w.card, secret), 404)
	must(t, link(w.eve, w.card, second), 403)
	// dan links the private card: ann sees one hidden, not its title.
	must(t, link(w.dan, w.card, secret), 204)
	r := links(w.ann, w.card)
	if strings.Contains(string(r.raw), "Secret plan") || num(t, r.body, "hidden") != 1 || len(list(r, "cards")) != 1 {
		t.Fatalf("ann sees: %s", r.raw)
	}
	if r := links(w.dan, secret); !strings.Contains(string(r.raw), "Order seeds") {
		t.Fatalf("other side: %s", r.raw)
	}
	// The garden's history does not name the private card.
	h := must(t, w.ann.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/activity", w.card), nil), 200)
	if strings.Contains(string(h.raw), "Secret plan") || !strings.Contains(string(h.raw), "card_linked") {
		t.Fatalf("%s", h.raw)
	}
	// Unlink from either side; a deleted card's links do not show.
	must(t, w.ann.do("DELETE", fmt.Sprintf("/api/v1/deck/cards/%d/links/%d", second, w.card), nil), 204)
	must(t, w.ann.do("DELETE", fmt.Sprintf("/api/v1/deck/cards/%d/links/%d", second, w.card), nil), 404)
	must(t, link(w.ann, w.card, second), 204)
	must(t, w.ann.do("DELETE", fmt.Sprintf("/api/v1/deck/cards/%d", second), nil), 204)
	if r := links(w.ann, w.card); strings.Contains(string(r.raw), "Build the bed") {
		t.Fatalf("deleted card shown: %s", r.raw)
	}
}

// TestDeckNotifySettings: none silences a board's mentions and
// assignments for that person; all adds comments and new cards.
func TestDeckNotifySettings(t *testing.T) {
	w := newDeckWorld(t)
	notify := fmt.Sprintf("/api/v1/deck/boards/%d/notify", w.board)
	board := fmt.Sprintf("/api/v1/deck/boards/%d", w.board)
	if v := must(t, w.eve.do("GET", board, nil), 200).body["notify"]; v != "mine" {
		t.Fatalf("default: %v", v)
	}
	must(t, w.eve.do("PUT", notify, map[string]any{"notify": "none"}), 204)
	must(t, w.ann.do("PUT", notify, map[string]any{"notify": "all"}), 204)
	if r := w.ann.do("PUT", notify, map[string]any{"notify": "loud"}); r.status != 422 {
		t.Fatalf("%d", r.status)
	}
	if v := must(t, w.eve.do("GET", board, nil), 200).body["notify"]; v != "none" {
		t.Fatalf("eve: %v", v)
	}
	must(t, w.dan.do("PUT", fmt.Sprintf("/api/v1/deck/cards/%d/assignees", w.card), map[string]any{"assignees": []any{map[string]any{"kind": "user", "id": w.ids["eve"]}}}), 200)
	must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/comments", w.card), map[string]any{"body": "@eve have a look"}), 201)
	w.newCard(t, w.dan, w.todo, "Water the beds")
	time.Sleep(200 * time.Millisecond)
	if r := must(t, w.eve.do("GET", "/api/v1/notifications", nil), 200); strings.Contains(string(r.raw), "Order seeds") {
		t.Fatalf("eve turned the board off and was told: %s", r.raw)
	}
	r := must(t, w.ann.do("GET", "/api/v1/notifications", nil), 200)
	if !strings.Contains(string(r.raw), "commented on the card") || !strings.Contains(string(r.raw), "added the card") {
		t.Fatalf("ann follows everything: %s", r.raw)
	}
	// Back to mine: no row, the default.
	must(t, w.eve.do("PUT", notify, map[string]any{"notify": "mine"}), 204)
	if v := must(t, w.eve.do("GET", board, nil), 200).body["notify"]; v != "mine" {
		t.Fatalf("eve: %v", v)
	}
}

// TestDeckImportOthers: a file says what it likes about other people. Only
// the importer's own comments and cards are put in somebody's name, and a
// team they are not in is not shared with.
func TestDeckImportOthers(t *testing.T) {
	w := newDeckWorld(t)
	must(t, w.carol.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201)
	must(t, w.dan.do("POST", "/api/v1/teams", map[string]string{"name": "Diggers"}), 201)
	file := `{"version":"1.19.0","boards":[{"id":1,"title":"Plan","owner":"dan","color":"31CC7C","labels":[],
"acl":[{"participant":{"uid":"Crew","displayname":"Crew","type":7},"type":7,"permissionEdit":true},
{"participant":{"uid":"Diggers","displayname":"Diggers","type":7},"type":7,"permissionEdit":true}],
"stacks":[{"id":1,"title":"To do","cards":[{"id":1,"title":"Dig","owner":{"uid":"ann","displayname":"Ann","type":0},
"comments":[{"message":"I agree","actorId":"ann","actorDisplayName":"Ann","creationDateTime":"2026-12-01T10:00:00+00:00"},
{"message":"Mine","actorId":"dan","actorDisplayName":"Dan","creationDateTime":"2026-12-01T11:00:00+00:00"}]}]}]}]}`
	r := must(t, w.dan.do("POST", "/api/v1/deck/import", []byte(file)), 200).body
	if fmt.Sprint(r["unmatched"]) != "[Crew]" {
		t.Errorf("unmatched: %v", r["unmatched"])
	}
	v := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", num(t, r["boards"].([]any)[0].(map[string]any), "id")), nil), 200)
	if acl := v.body["acl"].([]any); len(acl) != 1 || !strings.Contains(fmt.Sprint(acl), "Diggers") {
		t.Errorf("shared with %v", acl)
	}
	card := v.body["cards"].([]any)[0].(map[string]any)
	if num(t, card, "ownerId") != w.ids["dan"] {
		t.Errorf("the card is in the name of %v", card["ownerId"])
	}
	raw := string(must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/comments", num(t, card, "id")), nil), 200).raw)
	if !strings.Contains(raw, `"Ann: I agree"`) || strings.Contains(raw, `"name":"ann"`) || !strings.Contains(raw, `"Mine"`) || !strings.Contains(raw, `"name":"dan"`) {
		t.Errorf("comments: %s", raw)
	}
}

// TestDeckMoveLeavesFiles: a card moved to another board leaves off the
// files of those who cannot read that board, and says how many.
func TestDeckMoveLeavesFiles(t *testing.T) {
	w := newDeckWorld(t)
	for c, name := range map[*client]string{w.dan: "dans.txt", w.ann: "anns.txt"} {
		must(t, c.do("PUT", "/api/v1/files/content?path=/"+name, []byte(name)), 200)
		must(t, c.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card), map[string]any{"path": "/" + name}), 201)
	}
	move := func(stack int64) map[string]any {
		t.Helper()
		return must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/move", w.card), map[string]any{"stackId": stack, "after": 0}), 200).body
	}
	names := func() string {
		t.Helper()
		return string(must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card), nil), 200).raw)
	}
	if r := move(w.doing); r["leftOff"] != nil || !strings.Contains(names(), "anns.txt") {
		t.Errorf("moved on its own board: %v %s", r["leftOff"], names())
	}
	other := num(t, must(t, w.dan.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Other", "color": "0082c9"}), 201).body, "id")
	stack := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", other), map[string]any{"title": "Inbox"}), 200).body, "id")
	r := move(stack)
	if num(t, r, "leftOff") != 1 || num(t, r["cards"].([]any)[0].(map[string]any), "attachments") != 1 {
		t.Errorf("moved to another board: %v", r)
	}
	if got := names(); strings.Contains(got, "anns.txt") || !strings.Contains(got, "dans.txt") {
		t.Errorf("attached now: %s", got)
	}
	// The file itself stays ann's.
	must(t, w.ann.do("GET", "/api/v1/files/content?path=/anns.txt", nil), 200)
}

// TestDeckDueGone: the maker of a card who may no longer read its board is
// not told that it is due.
func TestDeckDueGone(t *testing.T) {
	w := newDeckWorld(t)
	w.e.runJobs()
	w.share(t, "user", w.ids["eve"], true, false, false)
	due := time.Now().Add(2 * time.Second).UTC()
	for c, name := range map[*client]string{w.ann: "By ann", w.eve: "By eve"} {
		id := w.newCard(t, c, w.todo, name)
		must(t, c.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", id), map[string]any{"dueAt": due}), 200)
	}
	for _, e := range must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 200).body["acl"].([]any) {
		e := e.(map[string]any)
		if s := e["subject"].(map[string]any); s["kind"] == "user" && num(t, s, "id") == w.ids["ann"] {
			must(t, w.dan.do("DELETE", fmt.Sprintf("/api/v1/deck/boards/%d/acl/%d", w.board, num(t, e, "id")), nil), 204)
		}
	}
	told := func(c *client, card string) bool {
		return strings.Contains(string(must(t, c.do("GET", "/api/v1/notifications", nil), 200).raw), card)
	}
	for end := time.Now().Add(10 * time.Second); !told(w.eve, "By eve"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no reminder for a maker who can read the board")
		}
	}
	time.Sleep(500 * time.Millisecond)
	if told(w.ann, "By ann") {
		t.Error("someone who left the board was told of its card")
	}
}

// TestDeckAttachmentsTravel: export, import and duplicate keep the
// attachments whose files the person can open in their own Files, and
// name the ones they cannot; a cover travels with its picture.
func TestDeckAttachmentsTravel(t *testing.T) {
	w := newDeckWorld(t)
	attach := fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card)
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/plan.txt", []byte("the plan")), 200)
	must(t, w.dan.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Pics"}), 201)
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/Pics/bed.png", testPNG(t)), 200)
	must(t, w.dan.do("POST", attach, map[string]any{"path": "/plan.txt"}), 201)
	must(t, w.dan.do("POST", attach, map[string]any{"path": "/Pics/bed.png"}), 201)
	// ann's own upload: dan cannot open it in his Files.
	must(t, w.ann.do("PUT", fmt.Sprintf("/api/v1/deck/cards/%d/upload?name=ann.txt", w.card), []byte("ann's")), 201)

	names := func(c *client, board int64) (string, map[string]any) {
		t.Helper()
		v := must(t, c.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", board), nil), 200).body
		var card map[string]any
		for _, x := range v["cards"].([]any) {
			if x.(map[string]any)["title"] == "Order seeds" {
				card = x.(map[string]any)
			}
		}
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/attachments", num(t, card, "id")), nil), 200)
		var out []string
		for _, a := range list(r, "attachments") {
			out = append(out, obj(a)["name"].(string))
		}
		return strings.Join(out, ","), card
	}
	// Duplicate: dan's two files, as his; not ann's; the cover follows.
	dup := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/duplicate", w.board), nil), 201).body, "id")
	got, card := names(w.dan, dup)
	if got != "plan.txt,bed.png" {
		t.Fatalf("duplicate: %s", got)
	}
	if _, ok := card["cover"]; !ok {
		t.Fatalf("cover not kept: %v", card)
	}
	// Export: the files dan can open, by path and id.
	out := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d/export", w.board), nil), 200)
	if !strings.Contains(string(out.raw), `"path": "/Pics/bed.png"`) || strings.Contains(string(out.raw), "ann.txt") {
		t.Fatalf("export: %s", out.raw)
	}
	// dan imports it: both back. eve (without the files) gets the board
	// and the names of what was not found.
	r := must(t, w.dan.do("POST", "/api/v1/deck/import", out.raw), 200).body
	if got, _ := names(w.dan, num(t, obj(r["boards"].([]any)[0]), "id")); got != "plan.txt,bed.png" {
		t.Fatalf("import: %s (%v)", got, r)
	}
	r = must(t, w.eve.do("POST", "/api/v1/deck/import", out.raw), 200).body
	if fmt.Sprint(r["missingFiles"]) != "[plan.txt bed.png]" {
		t.Fatalf("missing: %v", r["missingFiles"])
	}
	// A file found by its path alone (an export from another server, its
	// files moved over): eve has her own /plan.txt.
	must(t, w.eve.do("PUT", "/api/v1/files/content?path=/plan.txt", []byte("eve's plan")), 200)
	other := strings.Replace(string(out.raw), `"fileid": `, `"fileid": 9`, -1)
	r = must(t, w.eve.do("POST", "/api/v1/deck/import", []byte(other)), 200).body
	if got, _ := names(w.eve, num(t, obj(r["boards"].([]any)[0]), "id")); got != "plan.txt" {
		t.Fatalf("by path: %s", got)
	}
}

// TestDeckDescriptionVersion: a description written from an earlier
// version of the card is refused, so nobody's text is written over unseen;
// the other fields need no version, and a description sent without one
// (the apps that send none) is taken.
func TestDeckDescriptionVersion(t *testing.T) {
	w := newDeckWorld(t)
	card := fmt.Sprintf("/api/v1/deck/cards/%d", w.card)
	v := num(t, must(t, w.dan.do("GET", card, nil), 200).body, "version")
	must(t, w.ann.do("PATCH", card, map[string]any{"description": "Ann's", "version": v}), 200)
	if r := must(t, w.dan.do("PATCH", card, map[string]any{"description": "Dan's", "version": v}), 409); r.body["code"] != "changed" {
		t.Fatalf("refused with %s", r.raw)
	}
	if got := must(t, w.dan.do("PATCH", card, map[string]any{"title": "Order bulbs", "version": v}), 200).body["description"]; got != "Ann's" {
		t.Fatalf("the description is %q", got)
	}
	now := num(t, must(t, w.dan.do("GET", card, nil), 200).body, "version")
	must(t, w.dan.do("PATCH", card, map[string]any{"description": "Dan's", "version": now}), 200)
	if got := must(t, w.ann.do("PATCH", card, map[string]any{"description": "From an old app"}), 200).body["description"]; got != "From an old app" {
		t.Fatalf("the description is %q", got)
	}
}

// TestDeckAssignAfterLeaving: a card keeps being assignable when someone
// on it has lost the board; they are never put back once taken off.
func TestDeckAssignAfterLeaving(t *testing.T) {
	w := newDeckWorld(t)
	url := fmt.Sprintf("/api/v1/deck/cards/%d/assignees", w.card)
	who := func(names ...string) map[string]any {
		out := []map[string]any{}
		for _, n := range names {
			out = append(out, map[string]any{"kind": "user", "id": w.ids[n]})
		}
		return map[string]any{"assignees": out}
	}
	must(t, w.dan.do("PUT", url, who("ann")), 200)
	must(t, w.ann.do("DELETE", fmt.Sprintf("/api/v1/deck/boards/%d/membership", w.board), nil), 204)
	if got := must(t, w.dan.do("PUT", url, who("ann", "dan")), 200).body["assignees"].([]any); len(got) != 2 {
		t.Fatalf("assigned: %v", got)
	}
	must(t, w.dan.do("PUT", url, who("dan")), 200)
	must(t, w.dan.do("PUT", url, who("dan", "ann")), 422)
}
