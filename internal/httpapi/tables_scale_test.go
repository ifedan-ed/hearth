package httpapi_test

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"hearth/scripts/tables-gen/gen"
)

// TestTablesScale is step T0 of phase 8a (docs/plans/phase-8a.md): the
// rows engine measured at 50,000 and 200,000 generated rows of twenty
// columns (scripts/tables-gen), through the API as a member and a reader,
// and the engine's SQL with EXPLAIN (ANALYZE, BUFFERS), beside the
// candidate fixes the plan names, so the choice rests on figures. It runs
// only with TABLES_SCALE=1 (loading 200,000 rows takes a while) and
// prints rather than checks; docs/performance.md, "Tables at scale",
// keeps the results. TABLES_EXPLAIN=1 also prints the plans.
func TestTablesScale(t *testing.T) {
	if os.Getenv("TABLES_SCALE") != "1" {
		t.Skip("TABLES_SCALE=1 runs the measurement")
	}
	w := newSpaceWorld(t)
	b := w.base
	ctx := context.Background()
	pool := w.e.app.Pool
	l := num(t, must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Scale"}), 201).body, "id")
	for _, c := range gen.Columns()[1:] {
		body := map[string]any{"listId": l, "title": c.Title, "kind": c.Kind}
		if c.Settings != nil {
			body["settings"] = c.Settings
		}
		if got := str(must(t, w.owner.do("POST", b+"/columns", body), 201).body["key"]); got != c.Key {
			t.Fatalf("column %s got key %s", c.Title, got)
		}
	}
	people := []int64{w.memberID, w.ownerID, w.visitorID}
	view := num(t, must(t, w.owner.do("POST", b+"/views", map[string]any{"listId": l, "title": "Open in the north",
		"filters": []any{map[string]any{"column": "status", "op": "eq", "value": "In progress"},
			map[string]any{"column": "region", "op": "eq", "value": "North"}},
		"sort": []any{map[string]any{"column": "due"}}}), 201).body, "id")
	wide := num(t, must(t, w.owner.do("POST", b+"/views", map[string]any{"listId": l, "title": "Not done by amount",
		"filters": []any{map[string]any{"column": "done", "op": "eq", "value": "false"},
			map[string]any{"column": "priority", "op": "ne", "value": "Low"}},
		"sort": []any{map[string]any{"column": "amount", "desc": true}}}), 201).body, "id")

	loaded := 0
	for _, n := range []int{50_000, 200_000} {
		start := time.Now()
		// The second size adds rows after the first's: the same first
		// 50,000, then 150,000 of another seed.
		if err := gen.Load(ctx, pool, l, uint64(n), n-loaded, people); err != nil {
			t.Fatal(err)
		}
		loaded = n
		t.Logf("== %d rows (loaded in %s; gen v%d)", n, time.Since(start).Round(time.Millisecond), gen.Version)

		api := func(name string, c *client, path string) {
			ds, size := timeIt(25, func() int { return len(must(t, c.do("GET", path, nil), 200).raw) })
			t.Logf("api  %-46s p50 %6.1f  p95 %6.1f ms  %5.1f KB", name, ms(ds[len(ds)/2]), ms(ds[len(ds)*95/100]), float64(size)/1024)
		}
		api("default view, 200 rows", w.member, fmt.Sprintf("%s/lists/%d", b, l))
		api("two filters, sorted on a third", w.member, fmt.Sprintf("%s/lists/%d?view=%d", b, l, view))
		api("wide filters (40%), sorted on amount", w.member, fmt.Sprintf("%s/lists/%d?view=%d", b, l, wide))
		api("default view, window at row 40,000", w.member, fmt.Sprintf("%s/lists/%d?offset=40000", b, l))
		api("search every value (rare)", w.member, fmt.Sprintf("%s/lists/%d?q=row%%20049", b, l))
		api("search every value (common)", w.member, fmt.Sprintf("%s/lists/%d?q=harbor", b, l))
		api("as a reader", w.visitor, fmt.Sprintf("%s/lists/%d", b, l))

		// The engine's SQL as queryItems builds it, then the candidates.
		cols := "id, table_id, data, scope_id, version, approval, approved_values, created_by, created_at, modified_by, modified_at"
		filt := "table_id = $1 AND scope_id IS NULL AND (data->>'status') = 'In progress' AND (data->>'region') = 'North'"
		sqls := []struct{ name, sql string }{
			{"today: default window + count(*) OVER ()", "SELECT " + cols + ", count(*) OVER () FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL ORDER BY id LIMIT 200 OFFSET 0"},
			{"default window, no count", "SELECT " + cols + " FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL ORDER BY id LIMIT 200"},
			{"default window by key (after id)", "SELECT " + cols + " FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL AND id > (SELECT min(id) + 40000 FROM tbl_rows WHERE table_id = $1) ORDER BY id LIMIT 200"},
			{"default window at OFFSET 40000", "SELECT " + cols + " FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL ORDER BY id LIMIT 200 OFFSET 40000"},
			{"count alone", "SELECT count(*) FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL"},
			{"today: two filters, sort, count OVER", "SELECT " + cols + ", count(*) OVER () FROM tbl_rows WHERE " + filt + " ORDER BY (data->>'due') ASC NULLS LAST, id LIMIT 200"},
			{"two filters, sort, no count", "SELECT " + cols + " FROM tbl_rows WHERE " + filt + " ORDER BY (data->>'due') ASC NULLS LAST, id LIMIT 200"},
			{"two filters as @> (GIN), sort", "SELECT " + cols + " FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL AND data @> '{\"status\":\"In progress\",\"region\":\"North\"}' ORDER BY (data->>'due') ASC NULLS LAST, id LIMIT 200"},
			{"wide filters, sort amount desc, no count", "SELECT " + cols + " FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL AND COALESCE((data->>'done')::boolean, false) = false AND lower(data->>'priority') <> 'low' ORDER BY (data->>'amount')::numeric DESC NULLS LAST, id LIMIT 200"},
			{"wide filters, sort, count OVER", "SELECT " + cols + ", count(*) OVER () FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL AND COALESCE((data->>'done')::boolean, false) = false AND lower(data->>'priority') <> 'low' ORDER BY (data->>'amount')::numeric DESC NULLS LAST, id LIMIT 200"},
			{"today: search lower(data::text) LIKE", "SELECT " + cols + ", count(*) OVER () FROM tbl_rows WHERE table_id = $1 AND scope_id IS NULL AND lower(data::text) LIKE '%harbor%' ORDER BY id LIMIT 200"},
		}
		for _, q := range sqls {
			ds, _ := timeIt(25, func() int {
				rows, err := pool.Query(ctx, q.sql, l)
				if err != nil {
					t.Fatal(q.name, err)
				}
				n := 0
				for rows.Next() {
					n++
				}
				rows.Close()
				return n
			})
			t.Logf("sql  %-46s p50 %6.1f  p95 %6.1f ms", q.name, ms(ds[len(ds)/2]), ms(ds[len(ds)*95/100]))
			if os.Getenv("TABLES_EXPLAIN") == "1" {
				t.Log(explain(t, ctx, w, q.sql, l))
			}
		}
	}
}

// timeIt runs f n times and answers the sorted durations and f's last
// answer (a size).
func timeIt(n int, f func() int) ([]time.Duration, int) {
	ds := make([]time.Duration, 0, n)
	last := 0
	for i := 0; i < n; i++ {
		start := time.Now()
		last = f()
		ds = append(ds, time.Since(start))
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds, last
}

func explain(t *testing.T, ctx context.Context, w *spaceWorld, sql string, args ...any) string {
	rows, err := w.e.app.Pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) "+sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var line string
		_ = rows.Scan(&line)
		b.WriteString("\n    " + line)
	}
	return b.String()
}

func str(v any) string { s, _ := v.(string); return s }
