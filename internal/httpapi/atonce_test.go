package httpapi_test

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"testing"
	"time"
)

// Two people (or two devices) who change different things about one item at
// the same moment both keep their change: a change is worked out on what the
// one before it left, never on what both read beforehand.

// atOnce runs the requests while the test holds the row they change, so
// that each has begun before any can write, then lets them go.
func atOnce(t *testing.T, e *env, hold string, id int64, reqs ...func() resp) {
	t.Helper()
	tx, err := e.app.Pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(context.Background(), hold, id); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, r := range reqs {
		wg.Go(func() {
			if a := r(); a.status != 200 {
				t.Errorf("answered %d %v", a.status, a.body)
			}
		})
	}
	time.Sleep(500 * time.Millisecond)
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func TestDeckCardChangedAtOnce(t *testing.T) {
	w := newDeckWorld(t)
	p := fmt.Sprintf("/api/v1/deck/cards/%d", w.card)
	atOnce(t, w.e, `SELECT id FROM deck_cards WHERE id = $1 FOR UPDATE`, w.card,
		func() resp { return w.dan.do("PATCH", p, map[string]any{"description": "from the catalogue"}) },
		func() resp { return w.ann.do("PATCH", p, map[string]any{"done": true}) })
	c := must(t, w.dan.do("GET", p, nil), 200).body
	if c["description"] != "from the catalogue" || c["doneAt"] == nil {
		t.Fatalf("a change was lost: description %q, done at %v", c["description"], c["doneAt"])
	}
}

func TestDeckBoardChangedAtOnce(t *testing.T) {
	w := newDeckWorld(t)
	p := fmt.Sprintf("/api/v1/deck/boards/%d", w.board)
	atOnce(t, w.e, `SELECT id FROM deck_boards WHERE id = $1 FOR UPDATE`, w.board,
		func() resp { return w.dan.do("PATCH", p, map[string]any{"title": "Orchard"}) },
		func() resp { return w.bob.do("PATCH", p, map[string]any{"color": "#0082C9"}) })
	var name, color string
	if err := w.e.app.Pool.QueryRow(context.Background(), `SELECT title, color FROM deck_boards WHERE id = $1`, w.board).Scan(&name, &color); err != nil {
		t.Fatal(err)
	}
	if name != "Orchard" || color != "0082c9" {
		t.Fatalf("a change was lost: title %q, colour %q", name, color)
	}
}

func TestReferenceChangedAtOnce(t *testing.T) {
	w := newRefWorld(t)
	id := w.record(t, w.dan, w.team, "First")
	p := "/api/v1/references/items/" + itoa(id)
	atOnce(t, w.e, `SELECT id FROM ref_items WHERE id = $1 FOR UPDATE`, id,
		func() resp {
			return w.dan.do("PATCH", p, map[string]any{"csl": map[string]any{"type": "article-journal", "title": "Corrected"}})
		},
		func() resp { return w.mel.do("PATCH", p, map[string]any{"tags": []string{"read"}, "setTags": true}) })
	r := must(t, w.dan.do("GET", p, nil), 200).body
	if r["csl"].(map[string]any)["title"] != "Corrected" || fmt.Sprint(r["tags"]) != "[read]" {
		t.Fatalf("a change was lost: %v, tags %v", r["csl"], r["tags"])
	}
}

func TestLibraryValuesChangedAtOnce(t *testing.T) {
	w := newSpaceWorld(t)
	o, b := w.owner, w.base
	lib := num(t, must(t, o.do("GET", b+"/contents", nil), 200).body["libraries"].([]any)[0].(map[string]any), "id")
	lb := b + "/libraries/" + itoa(lib)
	must(t, o.do("PUT", lb+"/content?path="+url.QueryEscape("/a.txt"), []byte("one")), 200)
	key := func(title string) string {
		return must(t, o.do("POST", b+"/columns", map[string]any{"libraryId": lib, "title": title, "kind": "text", "settings": map[string]any{}}), 201).body["key"].(string)
	}
	one, two := key("One"), key("Two")
	for i := range 30 {
		v := fmt.Sprint("v", i)
		var wg sync.WaitGroup
		for _, k := range []string{one, two} {
			dev := *o // a client is one device: it asks one thing at a time
			wg.Go(func() {
				if a := dev.do("PUT", lb+"/values", map[string]any{"path": "/a.txt", "data": map[string]any{k: v}}); a.status != 200 {
					t.Errorf("answered %d %v", a.status, a.body)
				}
			})
		}
		wg.Wait()
		var data map[string]any
		if err := w.e.app.Pool.QueryRow(context.Background(), `SELECT data FROM space_doc_meta WHERE library_id = $1`, lib).Scan(&data); err != nil {
			t.Fatal(err)
		}
		if data[one] != v || data[two] != v {
			t.Fatalf("round %d: a change was lost: %v", i, data)
		}
	}
}
