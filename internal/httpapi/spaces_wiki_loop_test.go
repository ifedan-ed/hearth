package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Two wiki pages are never above each other: a move, or a save that
// gives a page another parent, waits for one under way in the space. A
// loop stored before that is read once round, not for ever.
func TestSpaceWikiMovesNeverLoop(t *testing.T) {
	w := newSpaceWorld(t)
	b, ctx, pool := w.base, t.Context(), w.e.app.Pool
	mk := func(title string) int64 {
		return num(t, must(t, w.owner.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": title, "content": wikiText(title + " text")}), 201).body, "id")
	}
	one, two := mk("One"), mk("Two")
	page := func(id int64) string { return fmt.Sprintf("%s/pages/%d", b, id) }

	// "One under Two" is not yet committed when "Two under One" arrives.
	for name, second := range map[string]func() resp{
		"move": func() resp { return w.owner.do("POST", page(two)+"/move", map[string]any{"parentId": one, "index": 0}) },
		"save": func() resp {
			return w.owner.do("PUT", page(two), map[string]any{"title": "Two", "parentId": one, "content": wikiText("Two text")})
		},
	} {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "SELECT id FROM spaces WHERE id = $1 FOR NO KEY UPDATE", w.space); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "UPDATE space_pages SET parent_id = $1 WHERE id = $2", two, one); err != nil {
			t.Fatal(err)
		}
		done := make(chan resp, 1)
		go func() { done <- second() }()
		time.Sleep(300 * time.Millisecond)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if r := <-done; r.status != 422 {
			t.Errorf("%s: two pages above each other: %d %s", name, r.status, r.raw)
		}
		if _, err := pool.Exec(ctx, "UPDATE space_pages SET parent_id = NULL WHERE space_id = $1", w.space); err != nil {
			t.Fatal(err)
		}
	}

	// A loop from before.
	if _, err := pool.Exec(ctx, "UPDATE space_pages SET parent_id = CASE id WHEN $1::bigint THEN $2::bigint ELSE $1::bigint END WHERE id IN ($1, $2)", one, two); err != nil {
		t.Fatal(err)
	}
	link := must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "page", "pageId": one}), 201).body["path"].(string)
	if status, body, _ := newVisitor(t, w.e).get(link); status != 200 || !strings.Contains(body, "One text") {
		t.Errorf("the public page: %d %s", status, body)
	}
	md := string(must(t, w.owner.do("GET", page(one)+"/export?format=md&subpages=true", nil), 200).raw)
	if strings.Count(md, "One text") != 1 || strings.Count(md, "Two text") != 1 {
		t.Errorf("exported: %s", md)
	}
	must(t, w.owner.do("DELETE", page(one), nil), 204)
	must(t, w.owner.do("GET", page(two), nil), 404)
}
