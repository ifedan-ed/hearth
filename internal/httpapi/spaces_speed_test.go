package httpapi_test

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"
)

// TestSpacesSpeed measures Spaces' answers on a real Postgres: a space's first
// screen, a list of 5,000 items through a filtered, sorted view (and with
// some items under their own permissions), a library folder of 200 files,
// and the news feed. It runs only with SPACES_SPEED=1 (it takes a while and
// prints numbers rather than checking them); docs/performance.md, "Spaces",
// keeps the results.
func TestSpacesSpeed(t *testing.T) {
	if os.Getenv("SPACES_SPEED") != "1" {
		t.Skip("SPACES_SPEED=1 runs the measurement")
	}
	w := newSpaceWorld(t)
	b := w.base
	ctx := context.Background()
	l := num(t, must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Big", "template": "tasks"}), 201).body, "id")
	// 5,000 items straight into the table (the API's own path is measured
	// below; making them through it would only slow the set-up).
	if _, err := w.e.app.Pool.Exec(ctx, `INSERT INTO tbl_rows (table_id, data, created_by, modified_by)
		SELECT $1, jsonb_build_object('title', 'Task ' || g, 'status', (ARRAY['Not started','In progress','Completed'])[1 + g % 3],
		       'priority', (ARRAY['High','Normal','Low'])[1 + g % 3], 'due_date', to_char(date '2026-01-01' + (g % 365), 'YYYY-MM-DD'),
		       'assigned_to', $2::bigint), $2, $2
		FROM generate_series(1, 5000) g`, l, w.memberID); err != nil {
		t.Fatal(err)
	}
	// 50 of them with permissions of their own.
	if _, err := w.e.app.Pool.Exec(ctx, `WITH s AS (INSERT INTO acl_scopes (space_id) SELECT $1 FROM generate_series(1, 50) RETURNING id),
		n AS (SELECT id, row_number() OVER () AS r FROM s),
		i AS (SELECT id, row_number() OVER () AS r FROM tbl_rows WHERE table_id = $2 ORDER BY id LIMIT 50)
		UPDATE tbl_rows x SET scope_id = n.id FROM n JOIN i ON i.r = n.r WHERE x.id = i.id`, w.space, l); err != nil {
		t.Fatal(err)
	}
	view := num(t, must(t, w.owner.do("POST", b+"/views", map[string]any{"listId": l, "title": "Mine open",
		"filters": []any{map[string]any{"column": "assigned_to", "op": "eq", "value": "[Me]"}, map[string]any{"column": "status", "op": "ne", "value": "Completed"}},
		"sort":    []any{map[string]any{"column": "due_date"}}, "groupBy": "priority"}), 201).body, "id")
	lib := num(t, obj(list(must(t, w.owner.do("GET", b+"/contents", nil), 200), "libraries")[0]), "id")
	for i := 0; i < 200; i++ {
		must(t, w.member.do("PUT", fmt.Sprintf("%s/libraries/%d/content?path=/file-%03d.txt", b, lib, i), []byte("x")), 200)
	}
	for i := 0; i < 20; i++ {
		id := num(t, must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "news", "title": fmt.Sprintf("News %d", i)}), 201).body, "id")
		must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/publish", b, id), map[string]any{}), 200)
	}

	measure := func(name string, c *client, path string) {
		var ds []time.Duration
		var size int
		for i := 0; i < 25; i++ {
			start := time.Now()
			r := must(t, c.do("GET", path, nil), 200)
			ds = append(ds, time.Since(start))
			size = len(r.raw)
		}
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		t.Logf("%-44s median %6.1f ms  p90 %6.1f ms  %6.1f KB", name, ms(ds[len(ds)/2]), ms(ds[len(ds)*9/10]), float64(size)/1024)
	}
	measure("space's first screen (space, hub, home page)", w.member, "/api/v1/space-at/crew")
	measure("space contents", w.member, b+"/contents")
	measure("list, 5000 items, default view, 200 rows", w.member, fmt.Sprintf("%s/lists/%d", b, l))
	measure("list, filtered+sorted+grouped view", w.member, fmt.Sprintf("%s/lists/%d?view=%d", b, l, view))
	measure("list, search over every value", w.member, fmt.Sprintf("%s/lists/%d?q=task%%20499", b, l))
	measure("list as a reader (permission filter)", w.visitor, fmt.Sprintf("%s/lists/%d", b, l))
	measure("library folder, 200 files", w.member, fmt.Sprintf("%s/libraries/%d?path=/", b, lib))
	measure("news feed, every space", w.member, "/api/v1/spaces/news?scope=all&limit=12")
	measure("search within the space", w.member, b+"/search?q=task%201")
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
