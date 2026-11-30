package httpapi_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/spaces"
	"hearth/internal/tables"
)

// Space pages in the content index (internal/index/spacesrc), through the
// API against real Postgres: a published page is found by its readers
// and opened in its space, a draft never by a reader, and nobody finds a
// page of a space, or a page with permissions of its own, that they may
// not read.

// pageWorld is a team's space with its owner (full control), a member
// (edits), a visitor granted read by name, and a stranger; the index and
// its jobs running.
type pageWorld struct {
	e                                *env
	owner, member, visitor, stranger *client
	visitorID, memberID              int64
	space                            int64
	base                             string
}

func newPageWorld(t *testing.T) *pageWorld {
	t.Helper()
	e, _, _ := indexEnv(t)
	w := &pageWorld{e: e}
	e.user("olive", false, "user")
	w.memberID = e.user("milo", false, "user").ID
	w.visitorID = e.user("vera", false, "user").ID
	e.user("stan", false, "user")
	w.owner, w.member, w.visitor, w.stranger = e.client(), e.client(), e.client(), e.client()
	for c, n := range map[*client]string{w.owner: "olive", w.member: "milo", w.visitor: "vera", w.stranger: "stan"} {
		must(t, c.signin(n, pw), 200)
	}
	tm := must(t, w.owner.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201)
	team := num(t, tm.body, "team.id")
	must(t, w.owner.do("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, w.memberID), map[string]string{"role": "member"}), 200)
	w.space = num(t, must(t, w.owner.do("GET", fmt.Sprintf("/api/v1/space-of-team/%d", team), nil), 200).body, "id")
	w.base = fmt.Sprintf("/api/v1/spaces/%d", w.space)
	w.grantVisitor(t, true)
	return w
}

// grantVisitor gives the visitor read on the space by name, or takes it
// away.
func (w *pageWorld) grantVisitor(t *testing.T, on bool) {
	t.Helper()
	p := must(t, w.owner.do("GET", w.base+"/permissions?kind=space&object="+itoa(w.space), nil), 200)
	var grants []any
	for _, g := range p.body["grants"].([]any) {
		if m := g.(map[string]any); m["kind"] != "user" || int64(m["id"].(float64)) != w.visitorID {
			grants = append(grants, g)
		}
	}
	if on {
		grants = append(grants, map[string]any{"kind": "user", "id": w.visitorID, "level": "read"})
	}
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "space", "id": w.space}, "grants": grants}), 200)
}

// pageText is a page's content with one text block.
func pageText(s string) map[string]any {
	return map[string]any{"blocks": []any{map[string]any{"id": "t1", "kind": "text", "span": 3, "text": s}}}
}

// newPage makes a page as c, published when asked, and returns its id.
func (w *pageWorld) newPage(t *testing.T, c *client, kind, title, text string, publish bool) int64 {
	t.Helper()
	id := num(t, must(t, c.do("POST", w.base+"/pages", map[string]any{"kind": kind, "title": title, "content": pageText(text)}), 201).body, "id")
	if publish {
		must(t, c.do("POST", fmt.Sprintf("%s/pages/%d/publish", w.base, id), map[string]any{}), 200)
	}
	return id
}

// hitsOf are a search's hits.
func hitsOf(r resp) []map[string]any {
	var out []map[string]any
	for _, h := range r.body["hits"].([]any) {
		out = append(out, h.(map[string]any))
	}
	return out
}

// found says whether c finds exactly one document for the words, and
// gives it.
func found(t *testing.T, c *client, q string) (map[string]any, bool) {
	t.Helper()
	h := hitsOf(search(t, c, q))
	if len(h) > 1 {
		t.Fatalf("%q: %d hits", q, len(h))
	}
	if len(h) == 0 {
		return nil, false
	}
	return h[0], true
}

func TestIndexSpacePages(t *testing.T) {
	w := newPageWorld(t)
	e := w.e
	slug := must(t, w.owner.do("GET", w.base, nil), 200).body["slug"].(string)

	// A draft is found by nobody, not even its writer: the index holds
	// what readers see.
	id := w.newPage(t, w.member, "page", "Harbour plan", "The quaysidecode berths are dredged in May.", false)
	settle(t, e)
	for _, c := range []*client{w.member, w.owner, w.visitor} {
		if _, ok := found(t, c, "quaysidecode"); ok {
			t.Fatal("a draft was found")
		}
	}
	var n int
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM index_docs WHERE kind = 'page' AND ref = $1`, itoa(id)).Scan(&n)
	if n != 0 {
		t.Fatal("a draft has a document")
	}

	// Published: its readers find it, as a page, in its space, with the
	// link that opens it; a stranger does not.
	must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/publish", w.base, id), map[string]any{}), 200)
	settle(t, e)
	for _, c := range []*client{w.owner, w.member, w.visitor} {
		h, ok := found(t, c, "quaysidecode")
		if !ok {
			t.Fatal("a published page was not found by a reader")
		}
		if h["kind"] != "page" || h["title"] != "Harbour plan" || h["path"] != "/Crew/Harbour plan" ||
			h["link"] != fmt.Sprintf("/spaces/%s/pages/%d", slug, id) {
			t.Fatalf("hit: %v", h)
		}
		if p := h["passages"].([]any); len(p) == 0 || !strings.Contains(p[0].(map[string]any)["text"].(string), "quaysidecode") {
			t.Fatalf("passage: %v", h["passages"])
		}
	}
	if _, ok := found(t, w.stranger, "quaysidecode"); ok {
		t.Fatal("a stranger found a page of a space they cannot read")
	}
	// By its title too, and narrowed by kind.
	if h := hitsOf(search(t, w.visitor, "harbour", "kind=page")); len(h) != 1 {
		t.Fatalf("by title: %v", h)
	}
	if h := hitsOf(search(t, w.visitor, "quaysidecode", "kind=file")); len(h) != 0 {
		t.Fatalf("a page among files: %v", h)
	}

	// A new draft over it: readers still find the published words, never
	// the draft's.
	must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d", w.base, id), map[string]any{"title": "Harbour plan", "content": pageText("The driftwoodcode berths move to June.")}), 200)
	settle(t, e)
	if _, ok := found(t, w.visitor, "driftwoodcode"); ok {
		t.Fatal("a reader found a draft's words")
	}
	if _, ok := found(t, w.member, "driftwoodcode"); ok {
		t.Fatal("the draft's words are in the index")
	}
	if _, ok := found(t, w.visitor, "quaysidecode"); !ok {
		t.Fatal("the published words went with a draft saved over them")
	}
	// Published again: the new words, not the old.
	must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/publish", w.base, id), map[string]any{}), 200)
	settle(t, e)
	if _, ok := found(t, w.visitor, "driftwoodcode"); !ok {
		t.Fatal("the republished words were not found")
	}
	if _, ok := found(t, w.visitor, "quaysidecode"); ok {
		t.Fatal("the replaced words are still found")
	}

	// A wiki page is published by every save.
	wiki := w.newPage(t, w.member, "wiki", "Knots", "A bowlinecode holds under load.", false)
	settle(t, e)
	h, ok := found(t, w.visitor, "bowlinecode")
	if !ok || h["link"] != fmt.Sprintf("/spaces/%s/wiki/%d", slug, wiki) {
		t.Fatalf("wiki page: %v", h)
	}
	must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d", w.base, wiki), map[string]any{"title": "Knots", "content": pageText("A cleathitchcode ties off a line.")}), 200)
	settle(t, e)
	if _, ok := found(t, w.visitor, "cleathitchcode"); !ok {
		t.Fatal("a saved wiki page was not found")
	}
	if _, ok := found(t, w.visitor, "bowlinecode"); ok {
		t.Fatal("a wiki page's old words are still found")
	}

	// Deleted: gone.
	must(t, w.member.do("DELETE", fmt.Sprintf("%s/pages/%d", w.base, wiki), nil), 204)
	settle(t, e)
	if _, ok := found(t, w.owner, "cleathitchcode"); ok {
		t.Fatal("a deleted page was found")
	}
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM index_docs WHERE kind = 'page' AND ref = $1`, itoa(wiki)).Scan(&n)
	if n != 0 {
		t.Fatal("a deleted page kept its document")
	}
}

// A page that waits for approval is found only once approved.
func TestIndexSpacePageApproval(t *testing.T) {
	w := newPageWorld(t)
	must(t, w.owner.do("PUT", w.base, map[string]any{"title": "Crew", "pageApproval": true}), 200)
	id := w.newPage(t, w.member, "page", "Rota", "The tidetablecode watch starts at six.", false)
	r := must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/publish", w.base, id), map[string]any{}), 200)
	settle(t, w.e)
	if _, ok := found(t, w.visitor, "tidetablecode"); ok {
		t.Fatal("a page waiting for approval was found")
	}
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+itoa(num(t, r.body, "approvalId"))+"/decide", map[string]any{"approve": true}), 204)
	settle(t, w.e)
	if _, ok := found(t, w.visitor, "tidetablecode"); !ok {
		t.Fatal("an approved page was not found")
	}
}

// Who may read is asked at every search: a grant withdrawn, or a page
// given permissions of its own, changes what is found at once, with
// nothing indexed again.
func TestIndexSpacePagesPermissions(t *testing.T) {
	w := newPageWorld(t)
	e := w.e
	open := w.newPage(t, w.owner, "page", "Open day", "Visitors see the lanterncode room.", true)
	closed := w.newPage(t, w.owner, "page", "Payroll", "The ledgercode figures are private.", true)
	settle(t, e)
	indexed := func() string {
		var at string
		_ = e.app.Pool.QueryRow(context.Background(), `SELECT string_agg(ref || '@' || indexed_at::text, ',' ORDER BY ref) FROM index_docs WHERE kind = 'page'`).Scan(&at)
		return at
	}
	before := indexed()
	for _, q := range []string{"lanterncode", "ledgercode"} {
		if _, ok := found(t, w.visitor, q); !ok {
			t.Fatalf("%s not found by a reader of the space", q)
		}
	}
	// The payroll page gets permissions of its own: the owner alone.
	p := must(t, w.owner.do("GET", fmt.Sprintf("%s/permissions?kind=page&object=%d", w.base, closed), nil), 200)
	var own []any
	for _, g := range p.body["grants"].([]any) {
		if m := g.(map[string]any); m["kind"] == "team_admins" {
			own = append(own, g)
		}
	}
	if len(own) == 0 {
		t.Fatalf("no owners' grant to keep: %s", p.raw)
	}
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "page", "id": closed}, "grants": own}), 200)
	for _, c := range []*client{w.visitor, w.member} {
		if _, ok := found(t, c, "ledgercode"); ok {
			t.Fatal("a page with permissions of its own was found by someone outside them")
		}
		// Neither by its title, nor counted.
		if h := hitsOf(search(t, c, "payroll")); len(h) != 0 {
			t.Fatalf("found by title: %v", h)
		}
	}
	if _, ok := found(t, w.owner, "ledgercode"); !ok {
		t.Fatal("its owner no longer finds it")
	}
	if _, ok := found(t, w.visitor, "lanterncode"); !ok {
		t.Fatal("the open page went too")
	}
	// The visitor's grant on the space withdrawn: nothing of the space.
	w.grantVisitor(t, false)
	if _, ok := found(t, w.visitor, "lanterncode"); ok {
		t.Fatal("found after the grant was withdrawn")
	}
	// A page's own grant reaches someone the space does not: the stranger
	// is given the open page alone, and finds it and nothing else.
	var stan int64
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = 'stan'`).Scan(&stan)
	p = must(t, w.owner.do("GET", fmt.Sprintf("%s/permissions?kind=page&object=%d", w.base, open), nil), 200)
	grants := append(p.body["grants"].([]any), map[string]any{"kind": "user", "id": stan, "level": "read"})
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "page", "id": open}, "grants": grants}), 200)
	if _, ok := found(t, w.stranger, "lanterncode"); !ok {
		t.Fatal("a page shared by its own permissions was not found")
	}
	if _, ok := found(t, w.stranger, "ledgercode"); ok {
		t.Fatal("the rest of the space came with one page")
	}
	if after := indexed(); after != before {
		t.Fatalf("permissions indexed something again:\n%s\n%s", before, after)
	}
}

// What the hook cannot say is found by comparing: a team's space is made
// in the team's transaction (its home page), a space deleted takes its
// documents with it, and a backfill finds pages published while the
// index was off.
func TestIndexSpacePagesCatchUp(t *testing.T) {
	w := newPageWorld(t)
	e := w.e
	ctx := context.Background()
	count := func(where string) int {
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE kind = 'page' AND `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sweeps := 0
	sweep := func() {
		t.Helper()
		sweeps++
		if _, err := e.app.Jobs.Enqueue(ctx, "index.spaces-sweep", fmt.Sprintf("test-%d", sweeps), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
		settle(t, e)
	}
	// The team space's home page was published in the team's transaction.
	sweep()
	team := count(fmt.Sprintf("scope = 'site:%d'", w.space))
	if team != 1 {
		t.Fatalf("the team space's home page: %d documents", team)
	}
	// A communication space, made and deleted through the hook.
	cs := num(t, must(t, w.owner.do("POST", "/api/v1/spaces", map[string]any{"title": "Intranet", "template": "blank", "everyone": true}), 201).body, "id")
	base := fmt.Sprintf("/api/v1/spaces/%d", cs)
	id := num(t, must(t, w.owner.do("POST", base+"/pages", map[string]any{"kind": "news", "title": "Regatta", "content": pageText("The spinnakercode race is on Saturday.")}), 201).body, "id")
	must(t, w.owner.do("POST", fmt.Sprintf("%s/pages/%d/publish", base, id), map[string]any{}), 200)
	settle(t, e)
	if n := count(fmt.Sprintf("scope = 'site:%d'", cs)); n != 2 {
		t.Fatalf("the new space's home and news: %d documents", n)
	}
	// Everyone reads the intranet, guests apart.
	if _, ok := found(t, w.stranger, "spinnakercode"); !ok {
		t.Fatal("everyone's space was not found by a stranger")
	}
	// Lost documents (as after a restore of an older index) come back.
	if _, err := e.app.Pool.Exec(ctx, `DELETE FROM index_docs WHERE kind = 'page'`); err != nil {
		t.Fatal(err)
	}
	sweep()
	if _, ok := found(t, w.stranger, "spinnakercode"); !ok {
		t.Fatal("the sweep did not bring a lost page back")
	}
	must(t, w.owner.do("DELETE", base, nil), 204)
	settle(t, e)
	if n := count(fmt.Sprintf("scope = 'site:%d'", cs)); n != 0 {
		t.Fatalf("a deleted space kept %d documents", n)
	}
	if _, ok := found(t, w.stranger, "spinnakercode"); ok {
		t.Fatal("a deleted space's page was found")
	}
	// A page deleted behind the hook's back is forgotten by the sweep.
	gone := w.newPage(t, w.owner, "page", "Old", "The capstancode winch is retired.", true)
	settle(t, e)
	if _, err := e.app.Pool.Exec(ctx, `DELETE FROM space_pages WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	sweep()
	if n := count("ref = '" + itoa(gone) + "'"); n != 0 {
		t.Fatal("the sweep kept a document whose page is gone")
	}
}

// The two statements a search adds for Spaces (the person's spaces, and
// the check of its hits) on 2 000 spaces with 20 000 published pages and a
// grant each to one of 200 people: both must go through indexes, and
// their times are printed (docs/performance.md, "One index: space pages").
func TestIndexSpacePagesCost(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var uid int64
	for i := range 200 {
		id := e.user(fmt.Sprintf("bulk%d", i), false, "user").ID
		if i == 0 {
			uid = id
		}
	}
	if _, err := e.app.Pool.Exec(ctx, `DO $$
		DECLARE i int; sc bigint; st bigint; first bigint;
		BEGIN
		SELECT min(id) INTO first FROM users WHERE username LIKE 'bulk%';
		FOR i IN 1..2000 LOOP
			INSERT INTO acl_scopes (space_id) VALUES (NULL) RETURNING id INTO sc;
			INSERT INTO spaces (kind, template, slug, title, scope_id) VALUES ('communication', 'blank', 'bulk-' || i, 'Bulk ' || i, sc) RETURNING id INTO st;
			UPDATE acl_scopes SET space_id = st WHERE id = sc;
			INSERT INTO acl_grants (scope_id, kind, principal_id, level) VALUES (sc, 'user', first + (i % 200), 1);
			INSERT INTO space_pages (space_id, kind, slug, title, state, major, pub_title, pub_content, pub_text, published_at)
			SELECT st, 'page', 'p-' || n, 'Page ' || n, 'published', 1, 'Page ' || n, '{"blocks":[]}', 'words of page ' || n, now() FROM generate_series(1, 10) n;
		END LOOP;
		END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `ANALYZE acl_grants; ANALYZE acl_scopes; ANALYZE spaces; ANALYZE space_pages`); err != nil {
		t.Fatal(err)
	}
	plan := func(sql string, args ...any) string {
		rows, err := e.app.Pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			b.WriteString(line + "\n")
		}
		return b.String()
	}
	// The statements as the queries write them (internal/db/queries/spaces.sql).
	reach := plan(`SELECT DISTINCT sc.space_id::bigint AS space_id
		FROM acl_grants g JOIN acl_scopes sc ON sc.id = g.scope_id
		WHERE sc.space_id IS NOT NULL AND (
		       (g.kind = 'user' AND g.principal_id = $1::bigint)
		    OR (g.kind = 'everyone' AND NOT $2::boolean)
		    OR (g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = $1::bigint))
		    OR (g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = $1::bigint))
		    OR (g.kind = 'team_admins' AND g.principal_id IN (
		            SELECT team_id FROM team_members WHERE user_id = $1::bigint AND role IN ('owner', 'admin'))))`, uid, false)
	t.Log("the person's spaces:\n" + reach)
	if strings.Contains(reach, "Seq Scan on acl_grants") {
		t.Error("the person's spaces read every grant")
	}
	var ids []int64
	rows, err := e.app.Pool.Query(ctx, `SELECT id FROM space_pages ORDER BY id DESC LIMIT 30`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	pages := plan(`SELECT p.id, p.space_id, p.kind, p.pub_title, p.pub_text, p.published_at, p.modified_at, p.major, p.scope_id,
		       s.slug AS space_slug, s.title AS space_title, s.scope_id AS space_scope
		FROM space_pages p JOIN spaces s ON s.id = p.space_id
		WHERE p.id = ANY($1::bigint[]) AND p.pub_content IS NOT NULL`, ids)
	t.Log("thirty hits' pages:\n" + pages)
	if strings.Contains(pages, "Seq Scan on space_pages") {
		t.Error("the check of the hits read every page")
	}
	// And through the service, as a search calls them.
	actor := spaces.Actor{ID: uid}
	start := time.Now()
	reached, err := e.app.Spaces.ReachableSpaces(ctx, actor)
	if err != nil || len(reached) != 10 {
		t.Fatalf("reachable spaces: %d, %v", len(reached), err)
	}
	took := time.Since(start)
	start = time.Now()
	if _, err := e.app.Spaces.PagesShown(ctx, actor, ids); err != nil {
		t.Fatal(err)
	}
	t.Logf("ReachableSpaces %s, PagesShown of 30 %s", took, time.Since(start))
}

// Rows in the content index (internal/index/spacesrc rows.go): a space's
// list items and the rows of a person's own table, found by the people
// who may read them and by nobody else.

// approveMine approves every approval waiting for the space's owner.
func (w *pageWorld) approveMine(t *testing.T) {
	t.Helper()
	for _, ap := range list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals") {
		if obj(ap)["mine"] == true {
			must(t, w.owner.do("POST", "/api/v1/space-approvals/"+itoa(num(t, obj(ap), "id"))+"/decide", map[string]any{"approve": true}), 204)
		}
	}
}

func TestIndexSpaceListRows(t *testing.T) {
	w := newPageWorld(t)
	e := w.e
	slug := must(t, w.owner.do("GET", w.base, nil), 200).body["slug"].(string)
	var olive int64
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = 'olive'`).Scan(&olive)

	// A list with a choice, a person and a note: found by any value, the
	// person by name; opened in its list.
	l := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Moorings", "template": "tasks"}), 201).body, "id")
	lb := fmt.Sprintf("%s/lists/%d", w.base, l)
	must(t, w.owner.do("POST", w.base+"/columns", map[string]any{"listId": l, "title": "Remarks", "kind": "note", "settings": map[string]any{}}), 201)
	it := must(t, w.member.do("POST", lb+"/items", map[string]any{"data": map[string]any{"title": "Berth nine", "status": "In progress",
		"assigned_to": olive, "remarks": "The fendercode buoy needs a new chain."}}), 201)
	id := num(t, it.body, "id")
	settle(t, e)
	for _, c := range []*client{w.owner, w.member, w.visitor} {
		h, ok := found(t, c, "fendercode")
		if !ok {
			t.Fatal("a list item was not found by a reader of its space")
		}
		if h["kind"] != "row" || h["title"] != "Berth nine" || h["path"] != "/Crew/Moorings/Berth nine" ||
			h["link"] != fmt.Sprintf("/spaces/%s/lists/%d?item=%d", slug, l, id) {
			t.Fatalf("hit: %v", h)
		}
	}
	if _, ok := found(t, w.stranger, "fendercode"); ok {
		t.Fatal("a stranger found a list item")
	}
	var text string
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT string_agg(p.body, ' ') FROM index_docs d JOIN index_parts p ON p.hash = d.hash
		WHERE d.kind = 'row' AND d.ref = $1`, itoa(id)).Scan(&text)
	for _, want := range []string{"Title: Berth nine", "Status: In progress", "Assigned to: olive", "Remarks: The fendercode"} {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Fatalf("the row's text lacks %q: %q", want, text)
		}
	}

	// Changed: the new words, not the old. Deleted: gone.
	must(t, w.member.do("PATCH", fmt.Sprintf("%s/items/%d", lb, id), map[string]any{"data": map[string]any{"remarks": "The shacklecode pin was replaced."}}), 200)
	settle(t, e)
	if _, ok := found(t, w.visitor, "shacklecode"); !ok {
		t.Fatal("a changed item's words were not found")
	}
	if _, ok := found(t, w.visitor, "fendercode"); ok {
		t.Fatal("a changed item's old words are still found")
	}
	// A column renamed: every row's text follows.
	cols := list(must(t, w.owner.do("GET", lb, nil), 200), "columns")
	for _, c := range cols {
		if obj(c)["key"] == "remarks" {
			must(t, w.owner.do("PUT", fmt.Sprintf("%s/columns/%d", w.base, num(t, obj(c), "id")),
				map[string]any{"title": "Harbourmaster", "settings": map[string]any{}, "position": obj(c)["position"]}), 200)
		}
	}
	settle(t, e)
	if h := hitsOf(search(t, w.visitor, "harbourmaster")); len(h) != 1 {
		t.Fatalf("a renamed column's name: %v", h)
	}
	must(t, w.member.do("DELETE", fmt.Sprintf("%s/items/%d", lb, id), nil), 204)
	settle(t, e)
	if _, ok := found(t, w.owner, "shacklecode"); ok {
		t.Fatal("a deleted item was found")
	}

	// "Own items only": a member finds their own row, not another's; the
	// owner (full control) finds both.
	sv := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Survey", "itemRead": "own", "allowSubmit": true}), 201).body, "id")
	sb := fmt.Sprintf("%s/lists/%d", w.base, sv)
	must(t, w.visitor.do("POST", sb+"/items", map[string]any{"data": map[string]any{"title": "Vera says anchorcode"}}), 201)
	must(t, w.member.do("POST", sb+"/items", map[string]any{"data": map[string]any{"title": "Milo says anchorcode"}}), 201)
	settle(t, e)
	titles := func(c *client) string {
		var out []string
		for _, h := range hitsOf(search(t, c, "anchorcode")) {
			out = append(out, h["title"].(string))
		}
		slices.Sort(out)
		return strings.Join(out, "|")
	}
	if got := titles(w.visitor); got != "Vera says anchorcode" {
		t.Fatalf("own items only, the visitor: %q", got)
	}
	if got := titles(w.member); got != "Milo says anchorcode" {
		t.Fatalf("own items only, the member: %q", got)
	}
	if got := titles(w.owner); got != "Milo says anchorcode|Vera says anchorcode" {
		t.Fatalf("own items only, the owner: %q", got)
	}

	// Content approval: nothing of a row before its first approval; then
	// the approved values while a change waits, for everyone.
	nl := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Notices", "contentApproval": true}), 201).body, "id")
	nb := fmt.Sprintf("%s/lists/%d", w.base, nl)
	n := num(t, must(t, w.member.do("POST", nb+"/items", map[string]any{"data": map[string]any{"title": "Slipway closed pennantcode"}}), 201).body, "id")
	settle(t, e)
	for _, c := range []*client{w.visitor, w.member, w.owner} {
		if _, ok := found(t, c, "pennantcode"); ok {
			t.Fatal("an item waiting for its first approval was found")
		}
	}
	w.approveMine(t)
	settle(t, e)
	if _, ok := found(t, w.visitor, "pennantcode"); !ok {
		t.Fatal("an approved item was not found")
	}
	must(t, w.member.do("PATCH", fmt.Sprintf("%s/items/%d", nb, n), map[string]any{"data": map[string]any{"title": "Slipway open burgeecode"}}), 200)
	settle(t, e)
	if _, ok := found(t, w.visitor, "burgeecode"); ok {
		t.Fatal("a reader found a change that waits for approval")
	}
	if h, ok := found(t, w.visitor, "pennantcode"); !ok || h["title"] != "Slipway closed pennantcode" {
		t.Fatalf("the approved values while a change waits: %v", h)
	}
	w.approveMine(t)
	settle(t, e)
	if _, ok := found(t, w.visitor, "burgeecode"); !ok {
		t.Fatal("the approved change was not found")
	}

	// The space's grant withdrawn: nothing of its lists; the list deleted:
	// its documents go.
	w.grantVisitor(t, false)
	if got := titles(w.visitor); got != "" {
		t.Fatalf("found after the grant was withdrawn: %q", got)
	}
	must(t, w.owner.do("DELETE", sb, nil), 204)
	settle(t, e)
	var left int
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM index_docs d WHERE d.kind = 'row'
		AND NOT EXISTS (SELECT 1 FROM tbl_rows r WHERE r.id = d.ref::bigint)`).Scan(&left)
	if left != 0 {
		t.Fatalf("a deleted list left %d documents", left)
	}
	if got := titles(w.owner); got != "" {
		t.Fatalf("a deleted list's rows found: %q", got)
	}
}

// A person's own table: its rows are theirs and those of whom they share
// it with, and a backfill finds rows the index never heard of.
func TestIndexOwnTableRows(t *testing.T) {
	w := newPageWorld(t)
	e := w.e
	ctx := context.Background()
	tb := num(t, must(t, w.member.do("POST", "/api/v1/tables", map[string]any{"title": "Spares", "template": "custom"}), 201).body, "id")
	base := fmt.Sprintf("/api/v1/tables/%d", tb)
	must(t, w.member.do("POST", base+"/rows", map[string]any{"rows": []any{
		map[string]any{"title": "Impeller sparecode"}, map[string]any{"title": "Gasket"}}}), 201)
	settle(t, e)
	h, ok := found(t, w.member, "sparecode")
	if !ok || h["kind"] != "row" || h["path"] != "/Spares/Impeller sparecode" || h["link"] != fmt.Sprintf("/tables/%d", tb) {
		t.Fatalf("own table's row: %v", h)
	}
	for _, c := range []*client{w.owner, w.visitor, w.stranger} {
		if _, ok := found(t, c, "sparecode"); ok {
			t.Fatal("someone else found a row of a person's own table")
		}
	}
	// Shared with the visitor to read: found; taken back: gone at once.
	perm := must(t, w.member.do("GET", base+"/permissions", nil), 200)
	own := perm.body["grants"].([]any)
	must(t, w.member.do("PUT", base+"/permissions", map[string]any{"grants": append(slices.Clone(own),
		map[string]any{"kind": "user", "id": w.visitorID, "level": "read"})}), 200)
	if _, ok := found(t, w.visitor, "sparecode"); !ok {
		t.Fatal("a shared table's row was not found")
	}
	must(t, w.member.do("PUT", base+"/permissions", map[string]any{"grants": own}), 200)
	if _, ok := found(t, w.visitor, "sparecode"); ok {
		t.Fatal("found after the table was no longer shared")
	}
	// Lost documents come back with a backfill (the comparison).
	if _, err := e.app.Pool.Exec(ctx, `DELETE FROM index_docs WHERE kind = 'row'`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Content.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	settle(t, e)
	if _, ok := found(t, w.member, "sparecode"); !ok {
		t.Fatal("the backfill did not bring a lost row back")
	}
	// The table deleted: its documents go.
	must(t, w.member.do("DELETE", base, nil), 204)
	settle(t, e)
	var left int
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE kind = 'row'`).Scan(&left)
	if left != 0 {
		t.Fatalf("a deleted table left %d documents", left)
	}
}

// What a search adds for rows (docs/performance.md, "One index: rows"),
// on 2 000 people's own tables of 100 rows each (200 000 rows), ten
// tables to each of 200 people: the tables a person reaches (their
// areas, on every search) and the check of thirty hits from thirty
// tables (one statement for the rows, then one Open a table) must go
// through indexes; the sweep's comparison, off any request's path, is
// timed. The figures are printed.
func TestIndexTableRowsCost(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var uid int64
	for i := range 200 {
		id := e.user(fmt.Sprintf("bulk%d", i), false, "user").ID
		if i == 0 {
			uid = id
		}
	}
	// One table made through the API, the shape every bulk table copies
	// (its columns and its owner's grant).
	c := e.client()
	must(t, c.signin("bulk0", pw), 200)
	tmpl := num(t, must(t, c.do("POST", "/api/v1/tables", map[string]any{"title": "Template", "template": "custom"}), 201).body, "id")
	if _, err := e.app.Pool.Exec(ctx, `DO $$
		DECLARE i int; sc bigint; tb bigint; first bigint; owner bigint; tmpl bigint := `+fmt.Sprint(tmpl)+`; lvl int;
		BEGIN
		SELECT min(id) INTO first FROM users WHERE username LIKE 'bulk%';
		SELECT g.level INTO lvl FROM acl_grants g JOIN tbl_tables t ON t.scope_id = g.scope_id WHERE t.id = tmpl LIMIT 1;
		FOR i IN 0..1999 LOOP
			owner := first + (i % 200);
			INSERT INTO acl_scopes (space_id) VALUES (NULL) RETURNING id INTO sc;
			INSERT INTO tbl_tables (title, owner_id, scope_id, template) VALUES ('Bulk ' || i, owner, sc, 'custom') RETURNING id INTO tb;
			INSERT INTO acl_grants (scope_id, kind, principal_id, level) VALUES (sc, 'user', owner, lvl);
			INSERT INTO tbl_columns (table_id, key, title, kind, required, settings, position)
			SELECT tb, key, title, kind, required, settings, position FROM tbl_columns WHERE table_id = tmpl;
			INSERT INTO tbl_rows (table_id, data, created_by, modified_by)
			SELECT tb, jsonb_build_object('title', 'Row ' || n || ' of ' || i), owner, owner FROM generate_series(1, 100) n;
			UPDATE tbl_tables SET row_count = 100 WHERE id = tb;
		END LOOP;
		END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `ANALYZE acl_grants; ANALYZE acl_scopes; ANALYZE tbl_tables; ANALYZE tbl_rows; ANALYZE tbl_columns`); err != nil {
		t.Fatal(err)
	}
	plan := func(sql string, args ...any) string {
		rows, err := e.app.Pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			b.WriteString(line + "\n")
		}
		return b.String()
	}
	// The statements as the queries write them (internal/db/queries/tables.sql).
	reach := plan(`SELECT t.id FROM tbl_tables t
		WHERE t.space_id IS NULL AND t.scope_id IN (
		    SELECT g.scope_id FROM acl_grants g WHERE g.kind = 'user' AND g.principal_id = $1::bigint
		    UNION ALL
		    SELECT g.scope_id FROM acl_grants g WHERE g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = $1::bigint)
		    UNION ALL
		    SELECT g.scope_id FROM acl_grants g WHERE g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = $1::bigint)
		    UNION ALL
		    SELECT g.scope_id FROM acl_grants g WHERE g.kind = 'team_admins' AND g.principal_id IN (
		        SELECT team_id FROM team_members WHERE user_id = $1::bigint AND role IN ('owner', 'admin'))
		    UNION ALL
		    SELECT g.scope_id FROM acl_grants g WHERE g.kind = 'everyone' AND g.principal_id = 0 AND NOT $2::boolean)`, uid, false)
	t.Log("the person's tables:\n" + reach)
	if strings.Contains(reach, "Seq Scan on acl_grants") || strings.Contains(reach, "Seq Scan on tbl_tables") {
		t.Error("the person's tables read every grant or table")
	}
	// Thirty hits from thirty tables: the person's own ten, and twenty of
	// other people's (dropped by the check).
	var ids []int64
	rows, err := e.app.Pool.Query(ctx, `SELECT max(r.id) FROM tbl_rows r JOIN tbl_tables t ON t.id = r.table_id
		WHERE t.title LIKE 'Bulk %' GROUP BY r.table_id ORDER BY (min(t.owner_id) = $1) DESC, r.table_id LIMIT 30`, uid)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	hits := plan(`SELECT r.id, COALESCE(s.slug, '')::text, COALESCE(s.title, '')::text
		FROM tbl_rows r JOIN tbl_tables t ON t.id = r.table_id LEFT JOIN spaces s ON s.id = t.space_id
		WHERE r.id = ANY($1::bigint[])`, ids)
	t.Log("thirty hits' rows:\n" + hits)
	if strings.Contains(hits, "Seq Scan on tbl_rows") {
		t.Error("the check of the hits read every row")
	}
	// Through the service, as a search calls them.
	actor := tables.Actor{ID: uid}
	start := time.Now()
	reached, err := e.app.Tables.ReadableTables(ctx, actor)
	if err != nil || len(reached) != 11 { // ten bulk tables and the template
		t.Fatalf("readable tables: %d, %v", len(reached), err)
	}
	took := time.Since(start)
	start = time.Now()
	shown, err := e.app.Tables.RowsShown(ctx, actor, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(shown) != 10 {
		t.Fatalf("rows shown: %d of %d, want the person's own 10", len(shown), len(ids))
	}
	checked := time.Since(start)
	// The sweep's comparison: one page of the rows the index lacks, and
	// the documents whose rows are gone.
	start = time.Now()
	stale, err := store.New(e.app.Pool).IndexStaleRows(ctx, store.IndexStaleRowsParams{After: 0, Every: false, Lim: 500})
	if err != nil || len(stale) != 500 {
		t.Fatalf("stale rows: %d, %v", len(stale), err)
	}
	sweep := time.Since(start)
	start = time.Now()
	if _, err := store.New(e.app.Pool).IndexGoneRows(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("ReadableTables %s, RowsShown of 30 from 30 tables %s; the sweep: a page of 500 stale rows %s, gone rows %s",
		took, checked, sweep, time.Since(start))
}
