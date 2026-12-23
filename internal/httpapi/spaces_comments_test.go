package httpapi_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/llm/llmtest"
)

// Comments under Spaces' pages end to end (docs/spaces.md, "Comments"):
// who may read and write at each level and setting, mentions told only
// to people who can see the page, editing and deleting, reactions, news
// counts, public links and version history untouched, and moderation
// through a stand-in LiteLLM: allow, hold for review, refuse, the model
// down, the review queue and its audit.

func textPage(kind, title, text string) map[string]any {
	return map[string]any{"kind": kind, "title": title,
		"content": map[string]any{"blocks": []any{map[string]any{"id": "t", "kind": "text", "span": 3, "text": text}}}}
}

// commentWorld is a space world with a published news post and a wiki
// page, and the stand-in model as the instance's chat model.
type commentWorld struct {
	*spaceWorld
	llm          *llmtest.Server
	news, wiki   int64
	newsC, wikiC string
}

func newCommentWorld(t *testing.T) *commentWorld {
	stand := llmtest.New()
	srv := httptest.NewServer(stand)
	t.Cleanup(srv.Close)
	w := &commentWorld{spaceWorld: newSpaceWorld(t, func(c *config.Config) { c.LiteLLM = config.LiteLLM{URL: srv.URL, Key: llmtest.Key} }), llm: stand}
	if _, err := w.e.app.Copilot.SetAdmin(context.Background(), copilot.CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	w.news = num(t, must(t, w.owner.do("POST", w.base+"/pages", textPage("news", "Picnic", "Saturday at noon")), 201).body, "id")
	must(t, w.owner.do("POST", fmt.Sprintf("%s/pages/%d/publish", w.base, w.news), map[string]any{}), 200)
	w.wiki = num(t, must(t, w.owner.do("POST", w.base+"/pages", textPage("wiki", "Rota", "Who cooks")), 201).body, "id")
	w.newsC = fmt.Sprintf("%s/pages/%d/comments", w.base, w.news)
	w.wikiC = fmt.Sprintf("%s/pages/%d/comments", w.base, w.wiki)
	return w
}

func (w *commentWorld) settings(t *testing.T, comments, moderation string) {
	t.Helper()
	must(t, w.owner.do("PUT", w.base, map[string]any{"title": "Crew", "comments": comments, "moderation": moderation}), 200)
}

func commentList(t *testing.T, r resp) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, c := range r.body["comments"].([]any) {
		out = append(out, c.(map[string]any))
	}
	return out
}

func TestSpaceCommentsPermissions(t *testing.T) {
	w := newCommentWorld(t)
	t.Run("readers comment by default; strangers see nothing", func(t *testing.T) {
		v := must(t, w.visitor.do("GET", w.newsC, nil), 200)
		if v.body["on"] != true || v.body["canComment"] != true || v.body["canManage"] != false {
			t.Fatalf("visitor: %s", v.raw)
		}
		if v := must(t, w.owner.do("GET", w.newsC, nil), 200); v.body["canManage"] != true {
			t.Fatalf("owner: %s", v.raw)
		}
		must(t, w.stranger.do("GET", w.newsC, nil), 404)
		must(t, w.stranger.do("POST", w.newsC, map[string]any{"body": "hi"}), 404)
		must(t, w.visitor.do("POST", w.newsC, map[string]any{"body": "Count me in"}), 201)
	})
	t.Run("a draft page's comments are its editors'", func(t *testing.T) {
		// The wiki page publishes on save; a news draft is not shown to
		// readers, nor are its comments.
		draft := num(t, must(t, w.owner.do("POST", w.base+"/pages", textPage("news", "Draft", "not yet")), 201).body, "id")
		dc := fmt.Sprintf("%s/pages/%d/comments", w.base, draft)
		must(t, w.visitor.do("GET", dc, nil), 404)
		must(t, w.member.do("POST", dc, map[string]any{"body": "Typo in line 2"}), 201)
	})
	t.Run("members only", func(t *testing.T) {
		w.settings(t, "members", "default")
		if v := must(t, w.visitor.do("GET", w.newsC, nil), 200); v.body["canComment"] != false || len(commentList(t, v)) != 1 {
			t.Fatalf("visitor under members-only: %s", v.raw)
		}
		must(t, w.visitor.do("POST", w.newsC, map[string]any{"body": "me too"}), 403)
		must(t, w.member.do("POST", w.newsC, map[string]any{"body": "Bringing chairs"}), 201)
	})
	t.Run("off", func(t *testing.T) {
		w.settings(t, "off", "default")
		if v := must(t, w.member.do("GET", w.newsC, nil), 200); v.body["on"] != false || len(commentList(t, v)) != 0 {
			t.Fatalf("off: %s", v.raw)
		}
		must(t, w.owner.do("POST", w.newsC, map[string]any{"body": "x"}), 409)
		news := must(t, w.member.do("GET", "/api/v1/spaces/news?scope=space&space="+itoa(w.space), nil), 200).body["news"].([]any)
		if news[0].(map[string]any)["comments"] != float64(0) {
			t.Fatalf("a news card counts comments while they are off: %v", news[0])
		}
		w.settings(t, "readers", "default")
		news = must(t, w.member.do("GET", "/api/v1/spaces/news?scope=space&space="+itoa(w.space), nil), 200).body["news"].([]any)
		if news[0].(map[string]any)["comments"] != float64(2) {
			t.Fatalf("news card count: %v", news[0])
		}
	})
	t.Run("the home page takes none", func(t *testing.T) {
		home := must(t, w.owner.do("GET", "/api/v1/space-at/"+w.slug, nil), 200)
		hid := num(t, home.body, "space.homePageId")
		hc := fmt.Sprintf("%s/pages/%d/comments", w.base, hid)
		if v := must(t, w.owner.do("GET", hc, nil), 200); v.body["on"] != false {
			t.Fatalf("home: %s", v.raw)
		}
		must(t, w.owner.do("POST", hc, map[string]any{"body": "x"}), 409)
	})
	t.Run("own edits and deletes; managers delete any", func(t *testing.T) {
		mine := num(t, must(t, w.member.do("POST", w.wikiC, map[string]any{"body": "Monday is mine"}), 201).body, "id")
		reply := num(t, must(t, w.visitor.do("POST", w.wikiC, map[string]any{"body": "Tuesday then", "parentId": mine}), 201).body, "id")
		must(t, w.visitor.do("PUT", w.wikiC+"/"+itoa(mine), map[string]any{"body": "hijack"}), 403)
		must(t, w.member.do("PUT", w.wikiC+"/"+itoa(mine), map[string]any{"body": "Monday and Friday are mine"}), 204)
		must(t, w.member.do("DELETE", w.wikiC+"/"+itoa(reply), nil), 403)
		must(t, w.visitor.do("POST", w.wikiC+"/"+itoa(reply)+"/react", map[string]any{"reaction": "like", "on": true}), 204)
		must(t, w.member.do("POST", w.wikiC+"/"+itoa(reply)+"/react", map[string]any{"reaction": "like", "on": true}), 204)
		l := commentList(t, must(t, w.member.do("GET", w.wikiC, nil), 200))
		if len(l) != 2 || l[0]["body"] != "Monday and Friday are mine" || l[0]["editedAt"] == nil || l[1]["parentId"] != float64(mine) {
			t.Fatalf("thread: %v", l)
		}
		if r := l[1]["reactions"].([]any); len(r) != 1 || r[0].(map[string]any)["count"] != float64(2) || r[0].(map[string]any)["mine"] != true {
			t.Fatalf("reactions: %v", r)
		}
		must(t, w.owner.do("DELETE", w.wikiC+"/"+itoa(mine), nil), 204)
		if l := commentList(t, must(t, w.member.do("GET", w.wikiC, nil), 200)); len(l) != 0 {
			t.Fatalf("the thread's reply outlived it: %v", l)
		}
	})
	t.Run("mentions only of people who see the page, each told once", func(t *testing.T) {
		stranger := w.e.user("sid", false, "user").ID
		must(t, w.member.do("POST", w.newsC, map[string]any{"body": "@sid look", "mentions": []int64{stranger}}), 422)
		people := must(t, w.member.do("GET", w.newsC+"/people?q=v", nil), 200).body["people"].([]any)
		if len(people) != 1 || people[0].(map[string]any)["username"] != "vera" {
			t.Fatalf("mentionable: %v", people)
		}
		if p := must(t, w.member.do("GET", w.newsC+"/people?q=si", nil), 200).body["people"].([]any); len(p) != 0 {
			t.Fatalf("someone who cannot see the page offered: %v", p)
		}
		before := w.unread(t, w.visitor)
		must(t, w.member.do("POST", w.newsC, map[string]any{"body": "@vera you bring cake", "mentions": []int64{w.visitorID, w.visitorID}}), 201)
		if got := w.unread(t, w.visitor); got != before+1 {
			t.Fatalf("vera told %d times", got-before)
		}
	})
	t.Run("published pages and version history are untouched", func(t *testing.T) {
		link := must(t, w.owner.do("POST", w.base+"/public-links", map[string]any{"kind": "page", "pageId": w.news}), 201)
		_, page, _ := newVisitor(t, w.e).get(link.body["path"].(string))
		if !strings.Contains(page, "Saturday at noon") || strings.Contains(page, "cake") || strings.Contains(page, "Count me in") {
			t.Fatalf("public page: %s", page)
		}
		vs := must(t, w.owner.do("GET", fmt.Sprintf("%s/pages/%d/versions", w.base, w.news), nil), 200).body["versions"].([]any)
		if len(vs) != 2 {
			t.Fatalf("comments made versions: %v", vs)
		}
		must(t, w.owner.do("POST", fmt.Sprintf("%s/pages/%d/versions/0.1/restore", w.base, w.news), nil), 200)
		if l := commentList(t, must(t, w.owner.do("GET", w.newsC, nil), 200)); len(l) == 0 {
			t.Fatal("restoring a version took the comments")
		}
	})
	t.Run("a page deleted for good takes its comments", func(t *testing.T) {
		must(t, w.owner.do("DELETE", fmt.Sprintf("%s/pages/%d", w.base, w.wiki), nil), 204)
		must(t, w.owner.do("POST", w.wikiC, map[string]any{"body": "x"}), 404)
		must(t, w.owner.do("DELETE", fmt.Sprintf("%s/trash/%d", w.base, w.wiki), nil), 204)
		var n int
		if err := w.e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM comments WHERE kind = 'page' AND target_id = $1", w.wiki).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%d comments left (%v)", n, err)
		}
	})
}

// unread is how many unread notifications one has.
func (w *commentWorld) unread(t *testing.T, c *client) int {
	t.Helper()
	r := must(t, c.do("GET", "/api/v1/notifications", nil), 200)
	return int(r.body["unread"].(float64))
}

func TestSpaceCommentsModeration(t *testing.T) {
	w := newCommentWorld(t)
	w.e.user("root", true, "user")
	ad := w.e.client()
	must(t, ad.signin("root", pw), 200)
	post := func(c *client, body string, mentions ...int64) resp {
		return c.do("POST", w.newsC, map[string]any{"body": body, "mentions": mentions})
	}
	t.Run("off by default: nothing is asked", func(t *testing.T) {
		n := len(w.llm.Requests())
		must(t, post(w.visitor, "hello "+llmtest.BlockWord), 201)
		if len(w.llm.Requests()) != n {
			t.Fatal("the model was asked while moderation is off")
		}
	})
	t.Run("admins' settings", func(t *testing.T) {
		must(t, w.owner.do("GET", "/api/v1/admin/moderation", nil), 403)
		v := must(t, ad.do("GET", "/api/v1/admin/moderation", nil), 200)
		if v.body["enabled"] != false || v.body["ifDown"] != "hold" || len(v.body["thresholds"].([]any)) != 5 || v.body["possible"] != true {
			t.Fatalf("defaults: %s", v.raw)
		}
		bad := map[string]any{"enabled": true, "model": "", "ifDown": "hold",
			"thresholds": []any{map[string]any{"category": "spam", "allow": 0.9, "block": 0.5}}}
		must(t, ad.do("PUT", "/api/v1/admin/moderation", bad), 422)
		bad["thresholds"] = []any{}
		bad["model"] = "no-such-model"
		must(t, ad.do("PUT", "/api/v1/admin/moderation", bad), 422)
		bad["model"] = ""
		must(t, ad.do("PUT", "/api/v1/admin/moderation", bad), 200)
	})
	t.Run("allow, hold, refuse", func(t *testing.T) {
		// Milo already has notices (the news post was published); count from here.
		before := w.unread(t, w.member)
		must(t, post(w.visitor, "Lovely idea"), 201)
		held := must(t, post(w.visitor, "@milo cheap "+llmtest.HoldWord, w.memberID), 201)
		if held.body["held"] != true {
			t.Fatalf("not held: %s", held.raw)
		}
		r := post(w.visitor, "you "+llmtest.BlockWord)
		if r.status != 422 || !strings.Contains(string(r.raw), "This comment looks abusive") {
			t.Fatalf("refused: %d %s", r.status, r.raw)
		}
		var stored int
		_ = w.e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM comments WHERE position($1 in body) > 0", llmtest.BlockWord).Scan(&stored)
		// Only the comment posted while moderation was off holds the word.
		if stored != 1 {
			t.Fatalf("a refused comment was kept: %d", stored)
		}
		// Held: its author and the managers see it; others do not, and
		// its mention waits.
		for c, want := range map[*client]bool{w.visitor: true, w.owner: true, w.member: false} {
			found := false
			for _, x := range commentList(t, must(t, c.do("GET", w.newsC, nil), 200)) {
				found = found || x["held"] == true
			}
			if found != want {
				t.Errorf("held comment shown: %v, want %v", found, want)
			}
		}
		if w.unread(t, w.member) != before {
			t.Fatal("a held comment's mention was told")
		}
		// The queue: the space's managers and the admins.
		if q := must(t, w.member.do("GET", "/api/v1/space-comments/held", nil), 200).body["comments"].([]any); len(q) != 0 {
			t.Fatalf("a member's queue: %v", q)
		}
		q := must(t, w.owner.do("GET", "/api/v1/space-comments/held", nil), 200).body["comments"].([]any)
		if len(q) != 1 || q[0].(map[string]any)["scores"].(map[string]any)["spam"] != 0.7 {
			t.Fatalf("owner's queue: %v", q)
		}
		if s := must(t, w.owner.do("GET", "/api/v1/spaces", nil), 200); s.body["approvals"] != float64(1) {
			t.Fatalf("approvals count: %s", s.raw)
		}
		id := itoa(num(t, q[0].(map[string]any), "id"))
		must(t, w.member.do("POST", "/api/v1/space-comments/"+id+"/review", map[string]any{"approve": true}), 404)
		must(t, w.owner.do("POST", "/api/v1/space-comments/"+id+"/review", map[string]any{"approve": true}), 204)
		must(t, w.owner.do("POST", "/api/v1/space-comments/"+id+"/review", map[string]any{"approve": true}), 409)
		if w.unread(t, w.member) != before+1 {
			t.Fatal("the approved comment's mention was not told")
		}
		// An admin rejects one from Administration.
		must(t, post(w.member, "more "+llmtest.HoldWord), 201)
		aq := must(t, ad.do("GET", "/api/v1/admin/comments/held", nil), 200).body["comments"].([]any)
		if len(aq) != 1 {
			t.Fatalf("admins' queue: %v", aq)
		}
		must(t, ad.do("POST", "/api/v1/admin/comments/"+itoa(num(t, aq[0].(map[string]any), "id"))+"/review", map[string]any{"approve": false}), 204)
		if l := commentList(t, must(t, w.member.do("GET", w.newsC, nil), 200)); strings.Contains(fmt.Sprint(l), "more "+llmtest.HoldWord) {
			t.Fatal("a rejected comment stayed")
		}
		var audits int
		_ = w.e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action IN ('content.comment_approved', 'content.comment_rejected')
			AND details::text NOT LIKE '%'||$1||'%'`, llmtest.HoldWord).Scan(&audits)
		if audits != 2 {
			t.Fatalf("%d reviews in the audit log", audits)
		}
	})
	t.Run("the model and the reviewer read the text as written", func(t *testing.T) {
		const marks = "**cheap** [tickets](https://example.org/a_b) "
		must(t, post(w.visitor, marks+llmtest.HoldWord), 201)
		reqs := w.llm.Requests()
		var asked string
		for _, m := range reqs[len(reqs)-1].Messages {
			asked += string(m.Content)
		}
		if !strings.Contains(asked, marks) {
			t.Fatalf("the model was asked about %s", asked)
		}
		q := must(t, w.owner.do("GET", "/api/v1/space-comments/held", nil), 200).body["comments"].([]any)
		if len(q) != 1 || q[0].(map[string]any)["body"] != marks+llmtest.HoldWord {
			t.Fatalf("the reviewer reads %v", q)
		}
		must(t, w.owner.do("POST", "/api/v1/space-comments/"+itoa(num(t, q[0].(map[string]any), "id"))+"/review", map[string]any{"approve": false}), 204)
	})
	t.Run("the model down: hold, or post", func(t *testing.T) {
		r := must(t, post(w.visitor, "odd "+llmtest.DownWord), 201)
		if r.body["held"] != true {
			t.Fatalf("down, hold: %s", r.raw)
		}
		must(t, ad.do("PUT", "/api/v1/admin/moderation", map[string]any{"enabled": true, "model": "", "ifDown": "post", "thresholds": []any{}}), 200)
		if r := must(t, post(w.visitor, "odd again "+llmtest.DownWord), 201); r.body["held"] == true {
			t.Fatalf("down, post: %s", r.raw)
		}
	})
	t.Run("a space's override", func(t *testing.T) {
		w.settings(t, "readers", "off")
		if r := must(t, post(w.visitor, "now "+llmtest.HoldWord), 201); r.body["held"] == true {
			t.Fatal("held in a space with moderation off")
		}
		must(t, ad.do("PUT", "/api/v1/admin/moderation", map[string]any{"enabled": false, "model": "", "ifDown": "hold", "thresholds": []any{}}), 200)
		w.settings(t, "readers", "on")
		if r := must(t, post(w.visitor, "again "+llmtest.HoldWord), 201); r.body["held"] != true {
			t.Fatal("not held in a space with moderation on")
		}
		// An edit is checked as a new comment is.
		ok := num(t, must(t, post(w.visitor, "fine words"), 201).body, "id")
		r := w.visitor.do("PUT", w.newsC+"/"+itoa(ok), map[string]any{"body": "now " + llmtest.BlockWord})
		if r.status != 422 {
			t.Fatalf("an edit past block: %d", r.status)
		}
	})
}
