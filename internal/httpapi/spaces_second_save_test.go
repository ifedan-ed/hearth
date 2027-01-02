package httpapi_test

import (
	"fmt"
	"testing"
)

// The second of two people saving one page is told; what the first saved
// stays. A wiki page saved without a place stays where it was moved.
func TestSpaceSecondSaveOfAPageIsTold(t *testing.T) {
	w := newSpaceWorld(t)
	for _, kind := range []string{"page", "wiki"} {
		made := must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": kind, "title": "Plans " + kind, "content": wikiText("first")}), 201).body
		page := fmt.Sprintf("%s/pages/%d", w.base, num(t, made, "id"))
		opened := made["version"].(string)
		save := func(c *client, text, version string) resp {
			b := map[string]any{"title": "Plans " + kind, "content": wikiText(text)}
			if version != "" {
				b["version"] = version
			}
			return c.do("PUT", page, b)
		}
		must(t, save(w.owner, "the owner's", opened), 200)
		if r := save(w.member, "the member's", opened); r.status != 409 || r.body["code"] != "page_changed" {
			t.Fatalf("%s: a save over another's: %d %s", kind, r.status, r.raw)
		}
		if got := must(t, w.owner.do("GET", page, nil), 200); textOfPage(got.body) != "the owner's" {
			t.Errorf("%s: the page reads %q", kind, textOfPage(got.body))
		}
		must(t, save(w.member, "the member's", ""), 200)
		if got := must(t, w.owner.do("GET", page, nil), 200); textOfPage(got.body) != "the member's" {
			t.Errorf("%s: replaced, the page reads %q", kind, textOfPage(got.body))
		}
	}

	mk := func(title string) int64 {
		return num(t, must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": title, "content": wikiText("x")}), 201).body, "id")
	}
	above, below := mk("Above"), mk("Below")
	page := fmt.Sprintf("%s/pages/%d", w.base, below)
	must(t, w.owner.do("POST", page+"/move", map[string]any{"parentId": above, "index": 0}), 200)
	got := must(t, w.member.do("PUT", page, map[string]any{"title": "Below", "content": wikiText("y")}), 200).body
	if num(t, got, "parentId") != above {
		t.Errorf("saved, the page left its place: %v", got)
	}
}

func textOfPage(page map[string]any) string {
	blocks := page["content"].(map[string]any)["blocks"].([]any)
	return blocks[0].(map[string]any)["text"].(string)
}
