package db_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/testenv"
)

// TestSpacesFromTeamFolders: sharing step S5 turns each team folder into
// a space with the folder as its library. Before the migration there is a
// space "Docs" (address docs) with a library, and two team folders: "Docs"
// (a team may change and share, a group may only read, a quota) and
// "Équipe" (a group may change, not share). After it: two spaces named
// as the folders, the first at docs-2 (the address taken), the second at
// quipe (letters outside a to z dropped, as the app's addresses are made
// from ASCII); the team at Can edit and the group at Can view; members
// may share in the first only; each library on its folder's storage key
// with the quota; the old library's key "lib:<id>"; a new library given
// "lib:<id>" by itself. Going down gives the folders back with their ids,
// names, quotas and rights, and removes their spaces, not the other.
func TestSpacesFromTeamFolders(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_spaces_team_folders.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	one := func(sql string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	scope := one(`INSERT INTO acl_scopes (site_id) VALUES (NULL) RETURNING id`)
	site := one(`INSERT INTO sites (kind, template, slug, title, scope_id) VALUES ('communication', 'blank', 'docs', 'Docs', $1) RETURNING id`, scope)
	oldLib := one(`INSERT INTO site_libraries (site_id, title) VALUES ($1, 'Documents') RETURNING id`, site)
	ada := one(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('ada', 'x', sha256('ada')) RETURNING id`)
	team := one(`INSERT INTO teams (name, created_by) VALUES ('Ward', $1) RETURNING id`, ada)
	group := one(`INSERT INTO groups (name) VALUES ('Family') RETURNING id`)
	docs := one(`INSERT INTO team_folders (name, quota_bytes) VALUES ('Docs', 5000) RETURNING id`)
	equipe := one(`INSERT INTO team_folders (name) VALUES ('Équipe') RETURNING id`)
	for _, a := range []struct {
		folder, team, group int64
		perm                int
	}{{docs, team, 0, 31}, {docs, 0, group, 1}, {equipe, 0, group, 15}} {
		var tm, gr *int64
		if a.team != 0 {
			tm = &a.team
		}
		if a.group != 0 {
			gr = &a.group
		}
		if _, err := pool.Exec(ctx, `INSERT INTO team_folder_access (folder_id, team_id, group_id, permissions) VALUES ($1, $2, $3, $4)`,
			a.folder, tm, gr, a.perm); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	type space struct {
		slug, key string
		share     bool
		quota     *int64
		grants    map[string]int
	}
	read := func(title string) space {
		t.Helper()
		var s space
		var id, sc int64
		if err := pool.QueryRow(ctx, `SELECT s.id, s.slug, s.members_share, s.scope_id, l.storage_key, l.quota_bytes
			FROM sites s JOIN site_libraries l ON l.site_id = s.id WHERE s.title = $1 AND s.id <> $2`, title, site).
			Scan(&id, &s.slug, &s.share, &sc, &s.key, &s.quota); err != nil {
			t.Fatalf("space %s: %v", title, err)
		}
		if got := one(`SELECT site_id FROM acl_scopes WHERE id = $1`, sc); got != id {
			t.Fatalf("space %s: its scope is %d's", title, got)
		}
		if one(`SELECT count(*) FROM site_views v JOIN site_libraries l ON l.id = v.library_id WHERE l.site_id = $1 AND v.is_default`, id) != 1 {
			t.Fatalf("space %s: no default view", title)
		}
		rows, err := pool.Query(ctx, `SELECT kind, principal_id, level FROM acl_grants WHERE scope_id = $1`, sc)
		if err != nil {
			t.Fatal(err)
		}
		s.grants = map[string]int{}
		for rows.Next() {
			var kind string
			var who int64
			var level int
			if err := rows.Scan(&kind, &who, &level); err != nil {
				t.Fatal(err)
			}
			s.grants[kind+":"+itoa(who)] = level
		}
		return s
	}
	d, e := read("Docs"), read("Équipe")
	if d.slug != "docs-2" || d.key != "tf:"+itoa(docs) || !d.share || d.quota == nil || *d.quota != 5000 ||
		len(d.grants) != 2 || d.grants["team:"+itoa(team)] != 2 || d.grants["group:"+itoa(group)] != 1 {
		t.Fatalf("Docs: %+v", d)
	}
	if e.slug != "quipe" || e.key != "tf:"+itoa(equipe) || e.share || e.quota != nil || len(e.grants) != 1 || e.grants["group:"+itoa(group)] != 2 {
		t.Fatalf("Équipe: %+v", e)
	}
	var key string
	if err := pool.QueryRow(ctx, `SELECT storage_key FROM site_libraries WHERE id = $1`, oldLib).Scan(&key); err != nil || key != "lib:"+itoa(oldLib) {
		t.Fatalf("the old library's key: %q %v", key, err)
	}
	newLib := one(`INSERT INTO site_libraries (site_id, title) VALUES ($1, 'More') RETURNING id`, site)
	if err := pool.QueryRow(ctx, `SELECT storage_key FROM site_libraries WHERE id = $1`, newLib).Scan(&key); err != nil || key != "lib:"+itoa(newLib) {
		t.Fatalf("a new library's key: %q %v", key, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM site_libraries WHERE id = $1`, newLib); err != nil {
		t.Fatal(err)
	}

	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if n := one(`SELECT count(*) FROM sites`); n != 1 {
		t.Fatalf("%d spaces after going down, want the one made as a space", n)
	}
	var name string
	var quota *int64
	if err := pool.QueryRow(ctx, `SELECT name, quota_bytes FROM team_folders WHERE id = $1`, docs).Scan(&name, &quota); err != nil ||
		name != "Docs" || quota == nil || *quota != 5000 {
		t.Fatalf("Docs back: %q %v %v", name, quota, err)
	}
	perm := func(folder int64, col string, who int64) int64 {
		return one(`SELECT permissions FROM team_folder_access WHERE folder_id = $1 AND `+col+` = $2`, folder, who)
	}
	if perm(docs, "team_id", team) != 31 || perm(docs, "group_id", group) != 1 || perm(equipe, "group_id", group) != 15 {
		t.Fatal("team folder rights not given back")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// TestSpacesNames: the last part of step S5 renames every table, column,
// constraint, index and sequence named for sites, and the strings rows
// kept: a job's kind, a notification's kind and link, the app order and
// hidden apps (the instance's default too), a page's addresses and news
// scope and a space's links. Up leaves no name with "site" in it; down
// gives every name and string back.
func TestSpacesNames(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_spaces_names.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	one := func(sql string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	text := func(sql string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return s
	}
	named := func(word string) int64 {
		re := `(^|_)` + word + `s?(_|$)`
		return one(`SELECT (SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p', 'i', 'S') AND c.relname ~ $1)
			+ (SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND column_name ~ $1)
			+ (SELECT count(*) FROM pg_constraint k JOIN pg_class t ON t.oid = k.conrelid JOIN pg_namespace n ON n.oid = t.relnamespace
				WHERE n.nspname = current_schema() AND k.conname ~ $1)`, re)
	}
	// index_settings.space is older and no site's.
	sites, spaces := named("site"), named("space")
	if sites == 0 {
		t.Fatal("no names with site before")
	}
	ada := one(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('ada', 'x', sha256('ada')) RETURNING id`)
	scope := one(`INSERT INTO acl_scopes (site_id) VALUES (NULL) RETURNING id`)
	site := one(`INSERT INTO sites (kind, template, slug, title, scope_id, nav) VALUES ('communication', 'blank', 'news', 'News', $1,
		'[{"title": "Docs", "url": "/sites/news/libraries/1"}]') RETURNING id`, scope)
	page := one(`INSERT INTO site_pages (site_id, kind, slug, title, content, pub_content) VALUES ($1, 'page', 'home', 'Home',
		'{"blocks": [{"id": "n", "kind": "news", "scope": "site", "text": "See [it](/sites/news/pages/2)"}]}',
		'{"blocks": [{"id": "n", "kind": "news", "scope": "site", "text": "See [it](/sites/news/pages/2)"}]}') RETURNING id`, site)
	if _, err := pool.Exec(ctx, `INSERT INTO jobs (kind, key, run_at) VALUES ('sites.sweep', 'sweep', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO notifications (user_id, kind, subject, link) VALUES ($1, 'sites', 'Approve', '/sites/approvals')`, ada); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_theming (user_id, app_order, app_hidden) VALUES ($1, '{files,sites}', '{sites}')`, ada); err != nil {
		t.Fatal(err)
	}

	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	if n := named("site"); n != 0 {
		t.Fatalf("%d names with site left", n)
	}
	if n := named("space"); n != spaces+sites {
		t.Fatalf("%d names with space, %d had site and %d space", n, sites, spaces)
	}
	if got := text(`SELECT nav::text FROM spaces WHERE id = $1`, site); got != `[{"url": "/spaces/news/libraries/1", "title": "Docs"}]` {
		t.Fatalf("links %s", got)
	}
	for _, col := range []string{"content", "pub_content"} {
		if got := text(`SELECT `+col+`::text FROM space_pages WHERE id = $1 AND space_id = $2`, page, site); got !=
			`{"blocks": [{"id": "n", "kind": "news", "text": "See [it](/spaces/news/pages/2)", "scope": "space"}]}` {
			t.Fatalf("page's %s %s", col, got)
		}
	}
	if text(`SELECT kind FROM jobs WHERE key = 'sweep'`) != "spaces.sweep" ||
		text(`SELECT kind || ' ' || link FROM notifications WHERE user_id = $1`, ada) != "spaces /spaces/approvals" ||
		text(`SELECT array_to_string(app_order || app_hidden, ',') FROM user_theming WHERE user_id = $1`, ada) != "files,spaces,spaces" ||
		!strings.Contains(text(`SELECT column_default FROM information_schema.columns WHERE table_name = 'theming' AND column_name = 'app_order'`), "'spaces'") {
		t.Fatal("a kept string not renamed")
	}
	// A new library still gets its storage key from the renamed trigger.
	lib := one(`INSERT INTO space_libraries (space_id, title) VALUES ($1, 'More') RETURNING id`, site)
	if got := text(`SELECT storage_key FROM space_libraries WHERE id = $1`, lib); got != "lib:"+itoa(lib) {
		t.Fatalf("storage key %q", got)
	}

	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if named("space") != spaces || named("site") != sites {
		t.Fatalf("after down: %d names with site (had %d), %d with space", named("site"), sites, named("space"))
	}
	if text(`SELECT kind || ' ' || link FROM notifications WHERE user_id = $1`, ada) != "sites /sites/approvals" ||
		text(`SELECT kind FROM jobs WHERE key = 'sweep'`) != "sites.sweep" ||
		!strings.Contains(text(`SELECT content::text FROM site_pages WHERE id = $1`, page), `"scope": "site"`) {
		t.Fatal("a kept string not given back")
	}
}
