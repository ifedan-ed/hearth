package httpapi_test

import (
	"fmt"
	"os"
	"sort"
	"testing"
	"time"
)

// TestSearchAllViewTimes measures the header search's "All" view: each
// request the search box sends for one term, as it sends it, against one
// account with a few hundred matches in every group (files by name,
// contents, notes, cards, records, people). It prints p50 and p95 per
// request and fails nothing: it is the before-and-after figure for a
// change to the search providers (docs/performance.md, "Search: one
// group, page by page"). SEARCH_BENCH=1 runs it; SEARCH_BENCH_N sets the
// matches per group (default 300), SEARCH_BENCH_RUNS the timed requests
// of each (default 40).
func TestSearchAllViewTimes(t *testing.T) {
	if os.Getenv("SEARCH_BENCH") == "" {
		t.Skip("SEARCH_BENCH=1 runs the search timings")
	}
	n := 300
	if v := os.Getenv("SEARCH_BENCH_N"); v != "" {
		fmt.Sscan(v, &n)
	}
	e, _, _ := indexEnv(t)
	e.user("ada", false, "user")
	for i := range 30 {
		e.user(fmt.Sprintf("quarterly%02d", i), false, "user")
	}
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	seedSearch(t, c, n)
	settle(t, e)

	reqs := []string{
		"/api/v1/files/search?q=quarterly&limit=8",
		"/api/v1/index/search?q=quarterly&limit=6&match=words&without=mail",
		"/api/v1/notes/search?q=quarterly",
		"/api/v1/deck/search?q=quarterly",
		"/api/v1/references/search?q=quarterly&limit=8",
		"/api/v1/search?q=quarterly",
		"/api/v1/spaces?q=quarterly",
	}
	runs := 40
	if v := os.Getenv("SEARCH_BENCH_RUNS"); v != "" {
		fmt.Sscan(v, &runs)
	}
	for _, r := range reqs {
		p50, p95 := timeGet(t, c, r, 5, runs)
		t.Logf("%-70s p50 %6.2f ms  p95 %6.2f ms", r, p50, p95)
	}
}

// seedSearch writes n matches of "quarterly" in each group as one person.
func seedSearch(t *testing.T, c *client, n int) {
	t.Helper()
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	for i := range n {
		c.put(fmt.Sprintf("/Docs/quarterly-report-%04d.txt", i), fmt.Sprintf("The quarterly figures, part %d, for the board.", i))
	}
	nb := must(t, c.do("POST", "/api/v1/notes/notebooks", map[string]string{"name": "Plans"}), 201)
	sec := num(t, nb.body["sections"].([]any)[0].(map[string]any), "id")
	for i := range n {
		must(t, c.do("POST", fmt.Sprintf("/api/v1/notes/sections/%d/pages", sec), map[string]any{"title": fmt.Sprintf("Quarterly plan %d", i)}), 201)
	}
	board := num(t, must(t, c.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Quarterly", "color": "#31CC7C"}), 201).body, "id")
	stack := num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "To do"}), 200).body, "id")
	for i := range n {
		must(t, c.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", stack), map[string]any{"title": fmt.Sprintf("Quarterly task %d", i)}), 201)
	}
	var lib int64
	for _, l := range must(t, c.do("GET", "/api/v1/references/libraries", nil), 200).body["libraries"].([]any) {
		if m := l.(map[string]any); m["team"] == nil {
			lib = int64(m["id"].(float64))
		}
	}
	for i := range n {
		must(t, c.do("POST", fmt.Sprintf("/api/v1/references/libraries/%d/items", lib),
			map[string]any{"csl": map[string]any{"type": "article-journal", "title": fmt.Sprintf("Quarterly outcomes study %d", i)}}), 201)
	}
}

// timeGet runs a GET warm times unmeasured, then runs times, and answers
// the median and the 95th percentile in milliseconds.
func timeGet(t *testing.T, c *client, path string, warm, runs int) (p50, p95 float64) {
	t.Helper()
	for range warm {
		must(t, c.do("GET", path, nil), 200)
	}
	ms := make([]float64, runs)
	for i := range ms {
		start := time.Now()
		must(t, c.do("GET", path, nil), 200)
		ms[i] = float64(time.Since(start).Microseconds()) / 1000
	}
	sort.Float64s(ms)
	return ms[runs/2], ms[runs*95/100]
}
