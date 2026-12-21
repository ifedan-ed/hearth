package httpapi_test

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
)

// Every search provider's paging through the API (docs/decisions.md,
// 2026-12-02, "Search: one group, page by page"): a group paged through
// small pages lists exactly what one large page lists, in the same order,
// with nothing twice and nothing skipped, the last page saying so; only
// what the person may read (their own, and what is shared with them,
// never another's); and a cursor this server did not make is refused.

// pageAll walks a search's pages of limit each from the first and answers
// the keys of every result in order, failing on a key seen twice.
func pageAll(t *testing.T, c *client, path string, limit int, key func(resp) []string) []string {
	t.Helper()
	var all []string
	seen := map[string]bool{}
	cursor := ""
	for range 200 {
		r := must(t, c.do("GET", fmt.Sprintf("%s&limit=%d&cursor=%s", path, limit, url.QueryEscape(cursor)), nil), 200)
		got := key(r)
		if len(got) > limit {
			t.Fatalf("%s: %d results for a page of %d", path, len(got), limit)
		}
		for _, k := range got {
			if seen[k] {
				t.Fatalf("%s: %s on two pages", path, k)
			}
			seen[k] = true
		}
		all = append(all, got...)
		next, _ := r.body["next"].(string)
		if next == "" {
			return all
		}
		cursor = next
	}
	t.Fatalf("%s: no last page", path)
	return nil
}

// keysOf reads one field of each object in a list of the answer.
func keysOf(list, field string) func(resp) []string {
	return func(r resp) []string {
		var out []string
		items, _ := r.body[list].([]any)
		for _, it := range items {
			out = append(out, fmt.Sprint(it.(map[string]any)[field]))
		}
		return out
	}
}

// onePage is the whole search in one page (the reference order).
func onePage(t *testing.T, c *client, path string, limit int, key func(resp) []string) []string {
	t.Helper()
	r := must(t, c.do("GET", fmt.Sprintf("%s&limit=%d", path, limit), nil), 200)
	if next, _ := r.body["next"].(string); next != "" {
		t.Fatalf("%s: a next page past %d", path, limit)
	}
	return key(r)
}

func TestSearchGroupsPage(t *testing.T) {
	e, _, _ := indexEnv(t)
	adaU := e.user("ada", false, "user")
	e.user("ben", false, "user")
	for i := range 23 {
		e.user(fmt.Sprintf("zinnia%02d", i), false, "user")
	}
	ada, ben := e.client(), e.client()
	must(t, ada.signin("ada", pw), 200)
	must(t, ben.signin("ben", pw), 200)

	// Ada's own matches, and Ben's: a shared folder of his (three
	// matches she sees) and the rest, which she never may. Notes' pages
	// are files too, so Files and the contents find them as well.
	const own, shared, pages = 25, 3, 10
	must(t, ada.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Work"}), 201)
	for _, f := range []string{"/Garden", "/Private"} {
		must(t, ben.do("POST", "/api/v1/files/folder", map[string]string{"path": f}), 201)
	}
	for i := range own {
		must(t, ada.put(fmt.Sprintf("/Work/zinnia-%02d.txt", i), fmt.Sprintf("The zinnia beds, row %d.", i)), 200)
	}
	for i := range shared {
		must(t, ben.put(fmt.Sprintf("/Garden/zinnia-ben-%d.txt", i), "Ben's zinnia notes."), 200)
	}
	for i := range 5 {
		must(t, ben.put(fmt.Sprintf("/Private/zinnia-secret-%d.txt", i), "Ben's private zinnia plans."), 200)
	}
	must(t, ben.do("POST", "/api/v1/shares", map[string]any{"path": "/Garden", "type": "user", "withId": adaU.ID, "permissions": 1}), 201)

	nb := must(t, ada.do("POST", "/api/v1/notes/notebooks", map[string]string{"name": "Plans"}), 201)
	sec := num(t, nb.body["sections"].([]any)[0].(map[string]any), "id")
	for i := range pages {
		must(t, ada.do("POST", fmt.Sprintf("/api/v1/notes/sections/%d/pages", sec), map[string]any{"title": fmt.Sprintf("Zinnia plan %d", i)}), 201)
	}
	bnb := must(t, ben.do("POST", "/api/v1/notes/notebooks", map[string]string{"name": "Mine"}), 201)
	bsec := num(t, bnb.body["sections"].([]any)[0].(map[string]any), "id")
	must(t, ben.do("POST", fmt.Sprintf("/api/v1/notes/sections/%d/pages", bsec), map[string]any{"title": "Zinnia secret"}), 201)

	board := num(t, must(t, ada.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Beds", "color": "#31CC7C"}), 201).body, "id")
	stack := num(t, must(t, ada.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "To do"}), 200).body, "id")
	for i := range 19 {
		must(t, ada.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", stack), map[string]any{"title": fmt.Sprintf("Zinnia task %d", i)}), 201)
	}
	bboard := num(t, must(t, ben.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Ben", "color": "#31CC7C"}), 201).body, "id")
	bstack := num(t, must(t, ben.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", bboard), map[string]any{"title": "To do"}), 200).body, "id")
	must(t, ben.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", bstack), map[string]any{"title": "Zinnia secret task"}), 201)

	for c, n := range map[*client]int{ada: 13, ben: 2} {
		lib := ownLibrary(t, c)
		for i := range n {
			must(t, c.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/items", lib),
				map[string]any{"csl": map[string]any{"type": "article-journal", "title": fmt.Sprintf("Zinnia study %d", i)}}), 201)
		}
	}
	settle(t, e)

	type group struct {
		name, path string
		key        func(resp) []string
		want       int
		// not: a key that must never be found (another's).
		not string
	}
	groups := []group{
		{"files", "/api/v1/files/search?q=zinnia", keysOf("items", "path"), own + shared + pages, "secret"},
		{"files typo", "/api/v1/files/search?q=zinnai", keysOf("items", "path"), own + shared + pages, "secret"},
		{"notes", "/api/v1/notes/search?q=zinnia", keysOf("pages", "title"), pages, "secret"},
		{"deck", "/api/v1/deck/search?q=zinnia", keysOf("cards", "title"), 19, "secret"},
		{"references", "/api/v1/references/search?q=zinnia", keysOf("items", "id"), 13, ""},
		{"people", "/api/v1/search?q=zinnia", keysOf("people", "username"), 23, ""},
		{"contents", "/api/v1/index/search?q=zinnia&match=words&paged=true", keysOf("hits", "path"), own + shared + pages, "secret"},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			whole := onePage(t, ada, g.path, 50, g.key)
			if len(whole) != g.want {
				t.Fatalf("%d found, want %d: %v", len(whole), g.want, whole)
			}
			for _, size := range []int{1, 4, 7} {
				if got := pageAll(t, ada, g.path, size, g.key); !slices.Equal(got, whole) {
					t.Fatalf("pages of %d:\n%v\nwant\n%v", size, got, whole)
				}
			}
			if g.not != "" && slices.ContainsFunc(whole, func(k string) bool { return strings.Contains(k, g.not) }) {
				t.Fatalf("another's found: %v", whole)
			}
			// A token this server did not make.
			if r := ada.do("GET", g.path+"&cursor=not-a-cursor", nil); r.status != 422 {
				t.Fatalf("bad cursor: %d %s", r.status, r.raw)
			}
		})
	}

	// The references of Ben's library are never Ada's: her 13 are hers.
	if got := onePage(t, ben, "/api/v1/references/search?q=zinnia", 50, keysOf("items", "id")); len(got) != 2 {
		t.Fatalf("ben's records: %v", got)
	}
	// The header's few (unpaged contents) say whether more follow.
	r := must(t, ada.do("GET", "/api/v1/index/search?q=zinnia&match=words&without=mail&limit=6", nil), 200)
	if hits := r.body["hits"].([]any); len(hits) != 6 || r.body["next"] == nil {
		t.Fatalf("header's contents: %d hits, next %v", len(hits), r.body["next"])
	}
	// Teams come with the first page only.
	must(t, ada.do("POST", "/api/v1/teams", map[string]any{"name": "Zinnia growers"}), 201)
	first := must(t, ada.do("GET", "/api/v1/search?q=zinnia&limit=5", nil), 200)
	if len(first.body["teams"].([]any)) != 1 {
		t.Fatalf("first page's teams: %s", first.raw)
	}
	second := must(t, ada.do("GET", "/api/v1/search?q=zinnia&limit=5&cursor="+url.QueryEscape(first.body["next"].(string)), nil), 200)
	if len(second.body["teams"].([]any)) != 0 {
		t.Fatalf("second page's teams: %s", second.raw)
	}
}

// ownLibrary is the person's own References library.
func ownLibrary(t *testing.T, c *client) int64 {
	t.Helper()
	for _, l := range must(t, c.do("GET", "/api/v1/references/libraries", nil), 200).body["libraries"].([]any) {
		if m := l.(map[string]any); m["team"] == nil {
			return int64(m["id"].(float64))
		}
	}
	t.Fatal("no own library")
	return 0
}

// Mail's group pages through the fused order of every mailbox, one row
// per conversation: small pages list what one large page lists, in the
// same order; another person's search finds none of it.
func TestSearchMailPages(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	// The test server lives across runs: this run's mark finds its own.
	run := fmt.Sprintf("pg%d", time.Now().UnixNano()%1e9)
	e.user("ada", false, "user")
	e.user("bea", false, "user")
	c, other := e.client(), e.client()
	must(t, c.signin("ada", pw), 200)
	must(t, other.signin("bea", pw), 200)
	acct := func(u mailUser) int {
		return int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	}
	a1 := acct(users[0])
	acct(users[1])
	j1 := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", a1), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	const sent = 9
	for i := range sent {
		c.send(a1, j1, users[0].login, users[1].login, fmt.Sprintf("Seed order %s %d", run, i), "Marigold seeds for the beds, "+run)
	}
	// Each message is twice: in one's Sent and the other's inbox.
	path := "/api/v1/mail/search?q=" + run + "&paged=true"
	eventually(t, "the messages found", 90*time.Second, func() bool {
		r := must(t, c.do("GET", path+"&limit=50", nil), 200)
		return len(r.body["results"].([]any)) == 2*sent
	})
	key := func(r resp) []string {
		var out []string
		for _, it := range r.body["results"].([]any) {
			m := it.(map[string]any)
			out = append(out, fmt.Sprint(m["account"], ":", m["threadId"]))
		}
		return out
	}
	whole := onePage(t, c, path, 50, key)
	for _, size := range []int{1, 4, 7} {
		if got := pageAll(t, c, path, size, key); !slices.Equal(got, whole) {
			t.Fatalf("pages of %d:\n%v\nwant\n%v", size, got, whole)
		}
	}
	// The header's few say there is more.
	if r := must(t, c.do("GET", "/api/v1/mail/search?q="+run+"&limit=6", nil), 200); len(r.body["results"].([]any)) != 6 || r.body["next"] == nil {
		t.Fatalf("header's mail: %s", r.raw)
	}
	if got := must(t, other.do("GET", path+"&limit=50", nil), 200).body["results"].([]any); len(got) != 0 {
		t.Fatalf("bea found ada's mail: %v", got)
	}
	if r := c.do("GET", path+"&cursor=nope", nil); r.status != 422 {
		t.Fatalf("bad cursor: %d", r.status)
	}
}
