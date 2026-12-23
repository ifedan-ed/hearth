package httpapi_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

// Spaces' publishing (docs/plans/spaces-collectives.md):
// publishing a space, its wiki or a page to the web, and the wiki's tree,
// templates, emoji, trash and export.

// visitor is a browser with no account: its own cookies, following
// redirects as a browser does.
type visitor struct {
	t  *testing.T
	e  *env
	hc *http.Client
}

func newVisitor(t *testing.T, e *env) *visitor {
	jar, _ := cookiejar.New(nil)
	return &visitor{t: t, e: e, hc: &http.Client{Jar: jar}}
}

// get answers a page's status, body and headers.
func (v *visitor) get(path string) (int, string, http.Header) {
	v.t.Helper()
	res, err := v.hc.Get(v.e.base + path)
	if err != nil {
		v.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw), res.Header
}

// password posts the password form.
func (v *visitor) password(path, pw string) (int, string) {
	v.t.Helper()
	res, err := v.hc.PostForm(v.e.base+path, url.Values{"password": {pw}})
	if err != nil {
		v.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

// wikiText is a wiki page's content.
func wikiText(s string) map[string]any {
	return map[string]any{"blocks": []any{map[string]any{"id": "wiki", "kind": "text", "span": 3, "text": s}}}
}

func TestSpacePublishToWeb(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	ctx := context.Background()
	mk := func(c *client, title string, parent int64, text string) (int64, string) {
		r := must(t, c.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": title, "parentId": parent, "content": wikiText(text)}), 201)
		return num(t, r.body, "id"), r.body["slug"].(string)
	}
	guide, _ := mk(w.owner, "Guide", 0, "Start with [[Setup]]. Not [[Secret]]. zebraword")
	setup, setupSlug := mk(w.owner, "Setup", guide, "Install it. Back to [[Guide]]. setupword")
	secret, secretSlug := mk(w.owner, "Secret", guide, "classified kumquatword")
	_, underSecretSlug := mk(w.owner, "Under secret", secret, "nested quincewordd")
	tmpl, tmplSlug := mk(w.owner, "Template page", 0, "template mangoword")
	old, oldSlug := mk(w.owner, "Old", 0, "old figword")
	// Secret has permissions of its own: the owner alone.
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "page", "id": secret},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}}), 200)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/pages/%d/look", b, tmpl), map[string]any{"icon": "", "isTemplate": true}), 200)
	must(t, w.owner.do("DELETE", fmt.Sprintf("%s/pages/%d", b, old), nil), 204)
	// A page published once, then changed in a draft.
	pg := must(t, w.owner.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Notice",
		"content": map[string]any{"blocks": []any{map[string]any{"id": "t", "kind": "text", "span": 3, "text": "alphaword"}}}}), 201)
	notice := num(t, pg.body, "id")
	noticeSlug := pg.body["slug"].(string)
	must(t, w.owner.do("POST", fmt.Sprintf("%s/pages/%d/publish", b, notice), map[string]any{}), 200)
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/pages/%d", b, notice), map[string]any{"title": "Notice",
		"content": map[string]any{"blocks": []any{map[string]any{"id": "t", "kind": "text", "span": 3, "text": "betaword draft"}}}}), 200)
	draft := must(t, w.owner.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Never published",
		"content": map[string]any{"blocks": []any{map[string]any{"id": "t", "kind": "text", "span": 3, "text": "draftonlyword"}}}}), 201)
	draftSlug := draft.body["slug"].(string)

	// Who may publish: managers; editors only where members may share.
	must(t, w.member.do("POST", b+"/public-links", map[string]any{"kind": "wiki"}), 403)
	must(t, w.visitor.do("POST", b+"/public-links", map[string]any{"kind": "wiki"}), 403)
	must(t, w.stranger.do("POST", b+"/public-links", map[string]any{"kind": "wiki"}), 404)
	must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "page", "pageId": tmpl}), 422)
	wl := must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "wiki"}), 201)
	wikiPath := wl.body["path"].(string)
	if !strings.HasPrefix(wikiPath, "/p/s/") || wl.body["kind"] != "wiki" {
		t.Fatalf("link: %s", wl.raw)
	}

	anon := newVisitor(t, w.e)
	status, body, h := anon.get(wikiPath)
	if status != 200 {
		t.Fatalf("wiki link: %d %s", status, body)
	}
	for k, want := range map[string]string{"Referrer-Policy": "no-referrer", "X-Robots-Tag": "noindex, nofollow", "Cache-Control": "no-store"} {
		if h.Get(k) != want {
			t.Errorf("%s: %q", k, h.Get(k))
		}
	}
	if csp := h.Get("Content-Security-Policy"); !strings.HasPrefix(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("policy: %s", csp)
	}
	// The wiki's shown pages, and nothing else: no private page or what
	// is under it, no template, nothing in the trash, no page of another
	// kind, no draft.
	for _, want := range []string{"Guide", "Setup"} {
		if !strings.Contains(body, ">"+want+"<") {
			t.Errorf("contents lacks %s", want)
		}
	}
	for _, not := range []string{"Secret<", "Under secret", "Template page", "Old<", "Notice", "Never published"} {
		if strings.Contains(body, not) {
			t.Errorf("contents shows %q", not)
		}
	}
	for _, slug := range []string{secretSlug, underSecretSlug, tmplSlug, oldSlug, noticeSlug, draftSlug, "documents", "x"} {
		if s, _, _ := anon.get(wikiPath + "/" + slug); s != 404 {
			t.Errorf("%s answers %d", slug, s)
		}
	}
	// A page: its text, a [[link]] to a shown page as a link, to a hidden
	// one as plain words; its subpages; the pages that link to it.
	status, body, _ = anon.get(fmt.Sprintf("%s/%s", wikiPath, guideSlug(t, w, guide)))
	if status != 200 || !strings.Contains(body, "zebraword") {
		t.Fatalf("guide: %d %s", status, body)
	}
	if !strings.Contains(body, `href="`+wikiPath+"/"+setupSlug+`"`) {
		t.Errorf("[[Setup]] is not a link: %s", body)
	}
	if strings.Contains(body, secretSlug) || strings.Contains(body, "kumquatword") {
		t.Errorf("guide names the secret page: %s", body)
	}
	if !strings.Contains(body, "Subpages") || !strings.Contains(body, "Linked from") {
		t.Errorf("guide lacks subpages or backlinks: %s", body)
	}
	// Search finds words of shown pages only.
	if _, body, _ = anon.get(wikiPath + "?q=setupword"); !strings.Contains(body, wikiPath+"/"+setupSlug) {
		t.Errorf("search setupword: %s", body)
	}
	for _, word := range []string{"kumquatword", "quincewordd", "mangoword", "figword", "alphaword", "draftonlyword", "%"} {
		if _, body, _ = anon.get(wikiPath + "?q=" + url.QueryEscape(word)); !strings.Contains(body, "Nothing found") {
			t.Errorf("search %s found: %s", word, body)
		}
	}
	// A wiki's link is the wiki alone: its tree beside the page, no
	// space navigation, and none of a space's lists.
	_, body, _ = anon.get(wikiPath)
	if !strings.Contains(body, `class="wiki-tree"`) || strings.Contains(body, `class="app-navigation"`) || strings.Contains(body, "Sign in") || strings.Contains(body, `"/spaces/`) {
		t.Errorf("wiki link's front: %s", body)
	}
	if s, _, _ := anon.get(wikiPath + "/-/wiki"); s != 200 {
		t.Errorf("the wiki's own address answers %d", s)
	}
	for _, p := range []string{"/-/pages", "/-/news", "/-/tables/1"} {
		if s, _, _ := anon.get(wikiPath + p); s != 404 {
			t.Errorf("%s answers %d on a wiki's link", p, s)
		}
	}
	// A picture route names only a shown page's picture blocks.
	if s, _, _ := anon.get(wikiPath + "/" + setupSlug + "/img/wiki"); s != 404 {
		t.Errorf("a text block as a picture: %d", s)
	}

	// A space's link: its published pages (the published version, never
	// the draft), its news and its wiki; still no private page.
	sl := must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "space"}), 201)
	spacePath := sl.body["path"].(string)
	_, body, _ = anon.get(spacePath + "/" + noticeSlug)
	if !strings.Contains(body, "alphaword") || strings.Contains(body, "betaword") {
		t.Errorf("space link's page is not the published one: %s", body)
	}
	// Its lists: the published pages, the wiki's shown pages.
	_, body, _ = anon.get(spacePath + "/-/pages")
	if !strings.Contains(body, "Notice") || strings.Contains(body, "Never published") || strings.Contains(body, ">Setup<") {
		t.Errorf("space link's pages: %s", body)
	}
	_, body, _ = anon.get(spacePath + "/-/wiki")
	if !strings.Contains(body, ">Guide<") || !strings.Contains(body, ">Setup<") || strings.Contains(body, "Secret<") || strings.Contains(body, "Notice") {
		t.Errorf("space link's wiki: %s", body)
	}
	_, body, _ = anon.get(spacePath)
	if strings.Contains(body, `"docs"`) || strings.Contains(body, "Documents</h2>") {
		t.Errorf("a library block shows: %s", body)
	}

	// A page's link with a password: nothing before the password, a
	// wrong one refused, the right one remembered for its pages.
	pl := must(t, w.owner.do("POST", b+"/public-links", map[string]any{"kind": "page", "pageId": guide, "password": "open sesame 1"}), 201)
	pagePath := pl.body["path"].(string)
	if pl.body["hasPassword"] != true {
		t.Fatalf("page link: %s", pl.raw)
	}
	other := newVisitor(t, w.e)
	if s, body, _ := other.get(pagePath); s != 200 || !strings.Contains(body, `name="password"`) || strings.Contains(body, "zebraword") {
		t.Fatalf("password page: %d %s", s, body)
	}
	if s, body, _ := other.get(pagePath + "/" + setupSlug); strings.Contains(body, "setupword") {
		t.Fatalf("a subpage without the password: %d", s)
	}
	if s, body := other.password(pagePath, "wrong"); s != 403 || strings.Contains(body, "zebraword") {
		t.Fatalf("wrong password: %d %s", s, body)
	}
	if s, body := other.password(pagePath, "open sesame 1"); s != 200 || !strings.Contains(body, "zebraword") {
		t.Fatalf("right password: %d %s", s, body)
	}
	if _, body, _ := other.get(pagePath + "/" + setupSlug); !strings.Contains(body, "setupword") {
		t.Errorf("subpage after the password: %s", body)
	}
	// The page link shows the page and the wiki pages under it, no more.
	if s, _, _ := other.get(pagePath + "/" + noticeSlug); s != 404 {
		t.Errorf("another page through a page's link: %d", s)
	}
	// The cookie is the link's alone.
	if _, body, _ := other.get(wikiPath + "/" + setupSlug); !strings.Contains(body, "setupword") {
		t.Errorf("wiki link: %s", body)
	}

	// Ended: gone. Taken down: gone.
	if _, err := w.e.app.Pool.Exec(ctx, `UPDATE public_links SET expires_at = now() - interval '1 minute' WHERE token = $1`,
		strings.TrimPrefix(spacePath, "/p/s/")); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := anon.get(spacePath); s != 404 {
		t.Errorf("ended link: %d", s)
	}
	links := list(must(t, w.owner.do("GET", b+"/public-links", nil), 200), "links")
	if len(links) != 3 {
		t.Fatalf("links: %v", links)
	}
	must(t, w.member.do("GET", b+"/public-links", nil), 403)
	must(t, w.member.do("DELETE", fmt.Sprintf("%s/public-links/%d", b, num(t, wl.body, "id")), nil), 403)
	must(t, w.owner.do("DELETE", fmt.Sprintf("%s/public-links/%d", b, num(t, wl.body, "id")), nil), 204)
	if s, _, _ := anon.get(wikiPath); s != 404 {
		t.Errorf("taken down: %d", s)
	}
	var published, unpublished int
	if err := w.e.app.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action = 'security.web_published'),
		count(*) FILTER (WHERE action = 'security.web_unpublished') FROM audit_log`).Scan(&published, &unpublished); err != nil {
		t.Fatal(err)
	}
	if published != 3 || unpublished != 1 {
		t.Errorf("audit: %d published, %d taken down", published, unpublished)
	}

	// An editor publishes where members may share; their link stops when
	// the space no longer lets them.
	must(t, w.owner.do("PUT", b, map[string]any{"title": "Crew", "membersShare": true}), 200)
	ml := must(t, w.member.do("POST", b+"/public-links", map[string]any{"kind": "page", "pageId": setup}), 201)
	memberPath := ml.body["path"].(string)
	if s, _, _ := anon.get(memberPath); s != 200 {
		t.Fatalf("member's link: %d", s)
	}
	must(t, w.owner.do("PUT", b, map[string]any{"title": "Crew", "membersShare": false}), 200)
	if s, _, _ := anon.get(memberPath); s != 404 {
		t.Errorf("member's link after sharing was turned off: %d", s)
	}

	// The organisation's policy: publishing off stops new links and the
	// ones already made, and they work again when it is on.
	w.e.user("ada", true, "user")
	admin := w.e.client()
	must(t, admin.signin("ada", pw), 200)
	policy := func(off bool) {
		must(t, admin.do("PUT", "/api/v1/admin/security/policies/0", map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noPublish": off}), 204)
	}
	policy(true)
	if r := w.owner.do("POST", b+"/public-links", map[string]any{"kind": "wiki"}); r.status != 403 || r.code() != "publish_off" {
		t.Errorf("publish under the policy: %d %s", r.status, r.raw)
	}
	if s, _, _ := other.get(pagePath); s != 404 {
		t.Errorf("a link under the policy: %d", s)
	}
	policy(false)
	if s, body, _ := other.get(pagePath); s != 200 || !strings.Contains(body, "zebraword") {
		t.Errorf("a link after the policy: %d", s)
	}
}

// guideSlug is a page's address.
func guideSlug(t *testing.T, w *spaceWorld, id int64) string {
	r := must(t, w.owner.do("GET", fmt.Sprintf("%s/pages/%d", w.base, id), nil), 200)
	return r.body["slug"].(string)
}

func TestSpaceWikiTreeTemplatesTrash(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	mk := func(title string, parent int64) int64 {
		r := must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": title, "parentId": parent, "content": wikiText(title + " text")}), 201)
		return num(t, r.body, "id")
	}
	titles := func(parent int64) string {
		var out []string
		ps := list(must(t, w.visitor.do("GET", b+"/pages?kind=wiki", nil), 200), "pages")
		type row struct {
			title string
			order float64
		}
		var rows []row
		for _, p := range ps {
			m := obj(p)
			pid, _ := m["parentId"].(float64)
			if int64(pid) == parent {
				rows = append(rows, row{m["title"].(string), m["order"].(float64)})
			}
		}
		for i := range rows {
			for j := i + 1; j < len(rows); j++ {
				if rows[j].order < rows[i].order {
					rows[i], rows[j] = rows[j], rows[i]
				}
			}
		}
		for _, r := range rows {
			out = append(out, r.title)
		}
		return strings.Join(out, ",")
	}
	a, bb, c := mk("Charlie", 0), mk("Alpha", 0), mk("Bravo", 0)
	if got := titles(0); got != "Charlie,Alpha,Bravo" {
		t.Fatalf("new pages go last: %s", got)
	}
	must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/move", b, c), map[string]any{"parentId": 0, "index": 0}), 200)
	if got := titles(0); got != "Bravo,Charlie,Alpha" {
		t.Fatalf("moved first: %s", got)
	}
	must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/move", b, bb), map[string]any{"parentId": a, "index": -1}), 200)
	if got := titles(a); got != "Alpha" {
		t.Fatalf("moved under: %s", got)
	}
	// Never under itself or a page below it; readers cannot move.
	must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/move", b, a), map[string]any{"parentId": bb, "index": 0}), 422)
	must(t, w.visitor.do("POST", fmt.Sprintf("%s/pages/%d/move", b, a), map[string]any{"parentId": 0, "index": 0}), 403)

	// Emoji: one emoji, never words.
	r := must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d/look", b, a), map[string]any{"icon": "🚀", "isTemplate": false}), 200)
	if r.body["icon"] != "🚀" {
		t.Fatalf("icon: %s", r.raw)
	}
	must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d/look", b, a), map[string]any{"icon": "abc"}), 422)
	must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d/look", b, a), map[string]any{"icon": "<b>"}), 422)

	// Templates: built in, or a template page; templates are the editors'.
	r = must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": "Monday", "template": "meeting"}), 201)
	if !strings.Contains(string(r.raw), "## Agenda") {
		t.Fatalf("meeting template: %s", r.raw)
	}
	tp := mk("Runbook", 0)
	must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d/look", b, tp), map[string]any{"isTemplate": true}), 200)
	r = must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": "Deploy", "fromId": tp}), 201)
	if !strings.Contains(string(r.raw), "Runbook text") {
		t.Fatalf("from a template page: %s", r.raw)
	}
	must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": "X", "fromId": a}), 422)
	if strings.Contains(titles(0), "Runbook") {
		t.Errorf("a reader sees the template")
	}

	// Export: Markdown with the subpages, under their headings.
	exp := w.member.do("GET", fmt.Sprintf("%s/pages/%d/export?format=md&subpages=true", b, a), nil)
	if exp.status != 200 || !strings.Contains(string(exp.raw), "# 🚀 Charlie") || !strings.Contains(string(exp.raw), "## Alpha") {
		t.Fatalf("export: %d %s", exp.status, exp.raw)
	}

	// Trash: a page goes with the pages under it, comes back with them,
	// and only a manager deletes it for good.
	must(t, w.member.do("DELETE", fmt.Sprintf("%s/pages/%d", b, a), nil), 204)
	must(t, w.visitor.do("GET", fmt.Sprintf("%s/pages/%d", b, bb), nil), 404)
	tr := list(must(t, w.member.do("GET", b+"/trash", nil), 200), "pages")
	if len(tr) != 1 || obj(tr[0])["title"] != "Charlie" || obj(tr[0])["pages"] != float64(2) {
		t.Fatalf("trash: %v", tr)
	}
	must(t, w.visitor.do("GET", b+"/trash", nil), 403)
	must(t, w.member.do("POST", fmt.Sprintf("%s/trash/%d/restore", b, a), nil), 204)
	if got := titles(a); got != "Alpha" {
		t.Fatalf("restored with its subpage: %s", got)
	}
	must(t, w.member.do("DELETE", fmt.Sprintf("%s/pages/%d", b, a), nil), 204)
	must(t, w.member.do("DELETE", fmt.Sprintf("%s/trash/%d", b, a), nil), 403)
	must(t, w.owner.do("DELETE", fmt.Sprintf("%s/trash/%d", b, a), nil), 204)
	if tr := list(must(t, w.owner.do("GET", b+"/trash", nil), 200), "pages"); len(tr) != 0 {
		t.Fatalf("trash after deleting for good: %v", tr)
	}
	var left int
	if err := w.e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM space_pages WHERE id = ANY($1)`, []int64{a, bb}).Scan(&left); err != nil || left != 0 {
		t.Fatalf("pages left: %d %v", left, err)
	}
}

// A space made for a use (a club) starts with its lists, wiki pages and a
// home page showing what is new, coming up and to do; a team's space is
// set up for one later.
func TestSpaceUses(t *testing.T) {
	w := newSpaceWorld(t)
	r := must(t, w.owner.do("POST", "/api/v1/spaces", map[string]any{"title": "Chess club", "template": "club"}), 201)
	base := fmt.Sprintf("/api/v1/spaces/%d", num(t, r.body, "id"))
	c := must(t, w.owner.do("GET", base+"/contents", nil), 200)
	got := map[string]bool{}
	for _, l := range list(c, "lists") {
		got[obj(l)["title"].(string)] = true
	}
	for _, want := range []string{"Events", "To do", "Members"} {
		if !got[want] {
			t.Errorf("club lacks list %s: %s", want, c.raw)
		}
	}
	wiki := list(must(t, w.owner.do("GET", base+"/pages?kind=wiki", nil), 200), "pages")
	if len(wiki) != 2 {
		t.Errorf("club wiki: %v", wiki)
	}
	home := must(t, w.owner.do("GET", "/api/v1/space-at/"+r.body["slug"].(string), nil), 200)
	for _, want := range []string{"What's new", "Coming up", "To do", "Latest files"} {
		if !strings.Contains(string(home.raw), want) {
			t.Errorf("club home lacks %s", want)
		}
	}
	// The team's space, set up as a family's: managers only.
	must(t, w.member.do("POST", w.base+"/set-up", map[string]any{"use": "family"}), 403)
	must(t, w.owner.do("POST", w.base+"/set-up", map[string]any{"use": "family", "replaceHome": true}), 200)
	home = must(t, w.owner.do("GET", "/api/v1/space-at/"+w.slug, nil), 200)
	if !strings.Contains(string(home.raw), "Chores") && !strings.Contains(string(home.raw), "Coming up") {
		t.Errorf("family home: %s", home.raw)
	}
}
