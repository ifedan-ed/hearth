package db_test

import (
	"context"
	"encoding/json"
	"testing"

	"hearth/internal/testenv"
)

// TestTablesMigration: Sites' lists become Tables (phase 8a T1) with
// every id kept. Before the migration a site holds a list with columns,
// views, items with versions and their own scope, an alert and a pending
// approval, and a library with its own column and view. After it: the
// same ids in tbl_tables, tbl_columns, tbl_views, tbl_rows and
// tbl_row_versions, the views' filters as a Where of "all", the row count
// kept, the library's column and view left in site_columns and
// site_views, the alert and the approval naming the same table, and the
// column and view ids still never shared between a table and a library.
// Going down gives the lists back.
func TestTablesMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_tables.sql")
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
	ada := one(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('ada', 'x', sha256('ada')) RETURNING id`)
	scope := one(`INSERT INTO acl_scopes (site_id) VALUES (NULL) RETURNING id`)
	site := one(`INSERT INTO sites (kind, template, slug, title, scope_id) VALUES ('communication', 'blank', 'news', 'News', $1) RETURNING id`, scope)
	lib := one(`INSERT INTO site_libraries (site_id, title) VALUES ($1, 'Documents') RETURNING id`, site)
	list := one(`INSERT INTO site_lists (site_id, title, template) VALUES ($1, 'Tasks', 'tasks') RETURNING id`, site)
	libCol := one(`INSERT INTO site_columns (library_id, key, title, kind) VALUES ($1, 'kind', 'Kind', 'text') RETURNING id`, lib)
	col := one(`INSERT INTO site_columns (list_id, key, title, kind, settings) VALUES ($1, 'status', 'Status', 'choice', '{"choices":["Open","Done"]}') RETURNING id`, list)
	libView := one(`INSERT INTO site_views (library_id, title) VALUES ($1, 'All documents') RETURNING id`, lib)
	view := one(`INSERT INTO site_views (list_id, title, columns, filters, sort, is_default) VALUES ($1, 'Open', '{title,status}',
		'[{"column":"status","op":"eq","value":"Open"}]', '[{"column":"title"}]', true) RETURNING id`, list)
	itemScope := one(`INSERT INTO acl_scopes (site_id) VALUES ($1) RETURNING id`, site)
	item := one(`INSERT INTO site_list_items (list_id, data, scope_id, version, created_by, modified_by)
		VALUES ($1, '{"title":"Mow","status":"Open"}', $2, 2, $3, $3) RETURNING id`, list, itemScope, ada)
	other := one(`INSERT INTO site_list_items (list_id, data) VALUES ($1, '{"title":"Rake"}') RETURNING id`, list)
	if _, err := pool.Exec(ctx, `INSERT INTO site_list_item_versions (item_id, version, data, modified_at) VALUES ($1, 1, '{"title":"Mo"}', now())`, item); err != nil {
		t.Fatal(err)
	}
	alert := one(`INSERT INTO site_alerts (user_id, list_id, frequency) VALUES ($1, $2, 'daily') RETURNING id`, ada, list)
	approval := one(`INSERT INTO site_approvals (site_id, target, purpose, target_id, container_id, title, approvers, mode)
		VALUES ($1, 'item', 'content', $2, $3, 'Mow', ARRAY[$4::bigint], 'any') RETURNING id`, site, item, list, ada)

	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	var rows int64
	var siteOf *int64
	if err := pool.QueryRow(ctx, `SELECT row_count, site_id FROM tbl_tables WHERE id = $1`, list).Scan(&rows, &siteOf); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || siteOf == nil || *siteOf != site {
		t.Fatalf("the list as a table: %d rows, site %v", rows, siteOf)
	}
	if got := one(`SELECT table_id FROM tbl_columns WHERE id = $1 AND key = 'status'`, col); got != list {
		t.Fatalf("column %d on table %d", col, got)
	}
	var where []byte
	if err := pool.QueryRow(ctx, `SELECT filters FROM tbl_views WHERE id = $1 AND table_id = $2 AND is_default AND owner_id IS NULL`, view, list).Scan(&where); err != nil {
		t.Fatal(err)
	}
	var w struct {
		Match   string
		Filters []struct{ Column, Op, Value string }
	}
	if err := json.Unmarshal(where, &w); err != nil || w.Match != "all" || len(w.Filters) != 1 || w.Filters[0].Value != "Open" {
		t.Fatalf("the view's filters: %s %v", where, err)
	}
	if got := one(`SELECT scope_id FROM tbl_rows WHERE id = $1 AND table_id = $2 AND version = 2`, item, list); got != itemScope {
		t.Fatalf("the item's scope: %d", got)
	}
	var text string
	if err := pool.QueryRow(ctx, `SELECT search_text FROM tbl_rows WHERE id = $1`, item).Scan(&text); err != nil || text != `["mow", "open"]` {
		t.Fatalf("search text %q %v", text, err)
	}
	if got := one(`SELECT row_id FROM tbl_row_versions WHERE row_id = $1 AND version = 1`, item); got != item {
		t.Fatal("the item's version")
	}
	if got := one(`SELECT list_id FROM site_alerts WHERE id = $1`, alert); got != list {
		t.Fatal("the alert")
	}
	if got := one(`SELECT container_id FROM site_approvals WHERE id = $1`, approval); got != list {
		t.Fatal("the approval")
	}
	if got := one(`SELECT library_id FROM site_columns WHERE id = $1`, libCol); got != lib {
		t.Fatal("the library's column")
	}
	if got := one(`SELECT library_id FROM site_views WHERE id = $1`, libView); got != lib {
		t.Fatal("the library's view")
	}
	if n := one(`SELECT count(*) FROM site_columns WHERE id = $1`, col); n != 0 {
		t.Fatal("the list's column left in site_columns")
	}
	// New columns and views take ids neither kind has used.
	nextLib := one(`INSERT INTO site_columns (library_id, key, title, kind) VALUES ($1, 'size2', 'Size 2', 'number') RETURNING id`, lib)
	nextCol := one(`INSERT INTO tbl_columns (table_id, key, title, kind) VALUES ($1, 'due', 'Due', 'date') RETURNING id`, list)
	if nextLib <= col || nextCol <= nextLib {
		t.Fatalf("column ids: list %d, library %d, then %d and %d", col, libCol, nextLib, nextCol)
	}
	nextLibView := one(`INSERT INTO site_views (library_id, title) VALUES ($1, 'Mine') RETURNING id`, lib)
	nextView := one(`INSERT INTO tbl_views (table_id, title) VALUES ($1, 'Mine') RETURNING id`, list)
	if nextLibView <= view || nextView <= nextLibView {
		t.Fatalf("view ids: %d, %d, then %d and %d", view, libView, nextLibView, nextView)
	}
	// A table has a site or an owner, never both or neither.
	if _, err := pool.Exec(ctx, `INSERT INTO tbl_tables (title) VALUES ('Nowhere')`); err == nil {
		t.Fatal("a table of nobody")
	}

	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if got := one(`SELECT count(*) FROM site_list_items WHERE list_id = $1 AND id IN ($2, $3)`, list, item, other); got != 2 {
		t.Fatalf("down: %d items", got)
	}
	if got := one(`SELECT list_id FROM site_views WHERE id = $1`, view); got != list {
		t.Fatal("down: the list's view")
	}
	if got := one(`SELECT list_id FROM site_columns WHERE id = $1`, col); got != list {
		t.Fatal("down: the list's column")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM sites WHERE id = $1`, site); err != nil {
		t.Fatal(err)
	}
}
