package httpapi_test

import (
	"context"
	"strings"
	"testing"
)

// TestReaderLibraryThings: highlight styles, bookmarks, the highlights
// hub (words, colour, pages, files one can no longer read left out),
// exports, shelves (only one's own), and the Library's authors, counts
// and shelves; none of it reaches anyone else.
func TestReaderLibraryThings(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	book := upload(t, d, "/book.epub", string(readerBook(t)))
	base := "/api/v1/reader/" + itoa(book)
	o := must(t, d.do("POST", base+"/open", nil), 200)
	if len(o.body["bookmarks"].([]any)) != 0 {
		t.Fatalf("open: %s", o.raw)
	}

	// Styles: kept, changed, refused when unknown.
	m := must(t, d.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 0, "start": 0, "end": 4, "label": "One"}, "quote": "It w", "color": "blue", "style": "underline"}), 201)
	if m.body["style"] != "underline" {
		t.Fatalf("style: %s", m.raw)
	}
	id := int64(m.body["id"].(float64))
	ch := must(t, d.do("PUT", base+"/marks/"+itoa(id), map[string]any{"note": "a note", "color": "pink", "style": "strike"}), 200)
	if ch.body["style"] != "strike" || ch.body["color"] != "pink" {
		t.Errorf("change: %s", ch.raw)
	}
	must(t, d.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 1, "start": 0, "end": 3}, "quote": "The", "color": "green", "style": "wavy"}), 422)
	must(t, d.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 1, "start": 0, "end": 3}, "quote": "The end", "color": "green"}), 201)

	// Bookmarks.
	b := must(t, d.do("POST", base+"/bookmarks", map[string]any{"position": map[string]any{"chapter": 1, "at": 0.5, "offset": 3}, "percent": 60, "label": "Two · 60%"}), 201)
	must(t, d.do("POST", base+"/bookmarks", map[string]any{"position": map[string]any{"page": 3, "at": 0.5}, "percent": 60}), 422)
	if o := must(t, d.do("POST", base+"/open", nil), 200); len(o.body["bookmarks"].([]any)) != 1 {
		t.Errorf("bookmarks: %s", o.raw)
	}
	must(t, ev.do("DELETE", base+"/bookmarks/"+itoa(int64(b.body["id"].(float64))), nil), 404)
	must(t, d.do("DELETE", base+"/bookmarks/"+itoa(int64(b.body["id"].(float64))), nil), 204)

	// The hub: newest first, by words and colour, a page at a time.
	hub := must(t, d.do("GET", "/api/v1/reader/library/highlights", nil), 200)
	list := hub.body["marks"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["quote"] != "The end" || list[1].(map[string]any)["where"] != "One" {
		t.Fatalf("hub: %s", hub.raw)
	}
	if h := must(t, d.do("GET", "/api/v1/reader/library/highlights?q=NOTE", nil), 200); len(h.body["marks"].([]any)) != 1 {
		t.Errorf("words: %s", h.raw)
	}
	if h := must(t, d.do("GET", "/api/v1/reader/library/highlights?color=green", nil), 200); len(h.body["marks"].([]any)) != 1 {
		t.Errorf("colour: %s", h.raw)
	}
	if h := must(t, d.do("GET", "/api/v1/reader/library/highlights?limit=1", nil), 200); h.body["more"] != true {
		t.Errorf("page: %s", h.raw)
	}
	if h := must(t, ev.do("GET", "/api/v1/reader/library/highlights", nil), 200); len(h.body["marks"].([]any)) != 0 {
		t.Errorf("eve sees: %s", h.raw)
	}

	// Exports.
	md := d.do("GET", "/api/v1/reader/library/highlights/export?file="+itoa(book)+"&format=md", nil)
	if md.status != 200 || !strings.Contains(string(md.raw), "> It w") || !strings.Contains(string(md.raw), "pink, strike") || !strings.Contains(string(md.raw), "a note") {
		t.Errorf("markdown: %d %s", md.status, md.raw)
	}
	csv := d.do("GET", "/api/v1/reader/library/highlights/export?file=0&format=csv", nil)
	if csv.status != 200 || !strings.HasPrefix(string(csv.raw), "title,where,quote,note,colour,style,created\n") {
		t.Errorf("csv: %d %s", csv.status, csv.raw)
	}
	if ex := ev.do("GET", "/api/v1/reader/library/highlights/export?file="+itoa(book)+"&format=json", nil); ex.status != 404 {
		t.Errorf("eve exports: %d", ex.status)
	}

	// Shelves: one's own only.
	sh := must(t, d.do("POST", "/api/v1/reader/library/shelves", map[string]any{"name": "Stories"}), 201)
	sid := itoa(int64(sh.body["id"].(float64)))
	must(t, d.do("POST", "/api/v1/reader/library/shelves", map[string]any{"name": "Stories"}), 409)
	must(t, d.do("PUT", "/api/v1/reader/library/shelves/"+sid+"/files/"+itoa(book), nil), 204)
	must(t, ev.do("PUT", "/api/v1/reader/library/shelves/"+sid+"/files/"+itoa(book), nil), 404)
	lib := must(t, d.do("GET", "/api/v1/reader/library", nil), 200)
	it := lib.body["items"].([]any)[0].(map[string]any)
	if it["author"] != "A. Writer" || it["marks"].(float64) != 2 || len(it["shelves"].([]any)) != 1 {
		t.Errorf("library: %s", lib.raw)
	}
	must(t, ev.do("DELETE", "/api/v1/reader/library/shelves/"+sid, nil), 404)
	must(t, d.do("DELETE", "/api/v1/reader/library/shelves/"+sid, nil), 204)
}

// TestHighlightsBehindAWithdrawnShare: highlights in a file one can no
// longer read fill no page of the hub or the export: the older ones
// behind them are listed.
func TestHighlightsBehindAWithdrawnShare(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	mine := upload(t, d, "/book.epub", string(readerBook(t)))
	lent := upload(t, ev, "/lent.epub", string(readerBook(t)))
	share := shareTo(t, ev, map[string]any{"path": "/lent.epub", "type": "user", "withId": dan.ID, "permissions": 1})
	mark := func(book int64, words string) {
		t.Helper()
		must(t, d.do("POST", "/api/v1/reader/"+itoa(book)+"/marks", map[string]any{"anchor": map[string]any{"chapter": 0, "start": 0, "end": 4}, "quote": words}), 201)
	}
	mark(mine, "the oldest")
	mark(mine, "the older")
	mark(lent, "the newest")
	// More of the lent book's than any page holds.
	if _, err := e.app.Pool.Exec(context.Background(), `INSERT INTO reader_marks (user_id, file_id, anchor, quote, created_at)
		SELECT user_id, file_id, anchor, quote, created_at FROM reader_marks, generate_series(1, 600) WHERE file_id = $1`, lent); err != nil {
		t.Fatal(err)
	}
	if h := must(t, d.do("GET", "/api/v1/reader/library/highlights?limit=2", nil), 200); h.body["more"] != true || !strings.Contains(string(h.raw), "the newest") {
		t.Fatalf("while it is shared: %s", h.raw)
	}
	must(t, ev.do("DELETE", "/api/v1/shares/"+itoa(pnum(share.body["id"])), nil), 204)

	h := must(t, d.do("GET", "/api/v1/reader/library/highlights?limit=2", nil), 200)
	list := objects(h.body["marks"])
	if len(list) != 2 || list[0]["quote"] != "the older" || list[1]["quote"] != "the oldest" || h.body["more"] != false {
		t.Errorf("after: %s", h.raw)
	}
	// Taken out of the Library, the book still has a name.
	must(t, d.do("DELETE", "/api/v1/reader/"+itoa(mine), nil), 204)
	if l := objects(must(t, d.do("GET", "/api/v1/reader/library/highlights?limit=2", nil), 200).body["marks"]); len(l) != 2 || l[0]["title"] != "book.epub" || l[0]["kind"] != "epub" {
		t.Errorf("out of the Library: %v", l)
	}
	if h := must(t, d.do("GET", "/api/v1/reader/library/highlights?limit=1", nil), 200); len(objects(h.body["marks"])) != 1 || h.body["more"] != true {
		t.Errorf("a page of one: %s", h.raw)
	}
	csv := d.do("GET", "/api/v1/reader/library/highlights/export?file=0&format=csv", nil)
	if s := string(csv.raw); csv.status != 200 || !strings.Contains(s, "the oldest") || !strings.Contains(s, "the older") || strings.Contains(s, "the newest") {
		t.Errorf("export: %d %.300s", csv.status, s)
	}
}
