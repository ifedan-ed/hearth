package index

import (
	"context"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"hearth/internal/llm/llmtest"
	"hearth/internal/vectors"
)

// The meaning leg on the two layouts (docs/performance.md, "Meaning: a
// graph per scope"): the collection as S2a made it (one graph for every
// point, m 16, each payload field linked) searched with one filter naming
// all the person's places, against the tenant layout (a graph per scope,
// m 0) searched with that same one filter and with one search per scope
// (filter.searches, as built). Each is held to an exact search of the
// same filter: what share of the exact first 10 and first 120 parts it
// finds. Same points in both collections, same queries.

// unionFilter is S2a's filter: every place the person reads in one
// Qdrant filter (kept here only for this comparison).
func unionFilter(f filter) vectors.Filter {
	var areas []any
	if len(f.whole) > 0 {
		areas = append(areas, vectors.MatchAny("scope", f.whole))
	}
	if len(f.refs) > 0 {
		areas = append(areas, vectors.MatchAny("ref", f.refs))
	}
	for i := range f.subScopes {
		areas = append(areas, vectors.Filter{Must: []any{vectors.Match("scope", f.subScopes[i]), vectors.Match("dirs", f.subDirs[i])}})
	}
	return vectors.Filter{Must: []any{vectors.Filter{Should: areas}}}
}

func TestTenantLayouts(t *testing.T) {
	homes, parts := 20, 8000
	if os.Getenv("INDEX_BENCH") != "" {
		homes, parts = 200, 100_000
	}
	qurl, qkey := os.Getenv("TEST_QDRANT_URL"), os.Getenv("TEST_QDRANT_KEY")
	if qurl == "" {
		t.Skip("TEST_QDRANT_URL not set; run scripts/test.sh")
	}
	ctx := context.Background()
	old := vectors.New(qurl, qkey, "tenants_old"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := old.Ensure(ctx, vectors.Spec{Size: llmtest.EmbedDims, Keyword: []string{"kind", "scope", "ref", "people"},
		Integer: []string{"doc", "dirs", "date"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Drop(context.Background()) })
	emulateModelSize(t, old)
	b := newTenantBench(t, homes, parts, func(ps []vectors.Point) {
		if err := old.Upsert(ctx, ps); err != nil {
			t.Fatal(err)
		}
	})
	waitIndexed(t, old)
	exists, same, err := b.vec.Matches(ctx, contentSpec(llmtest.EmbedDims))
	if err != nil || !exists || !same {
		t.Fatalf("the index's collection is not in the tenant layout: %v %v %v", exists, same, err)
	}
	if _, same, _ := old.Matches(ctx, contentSpec(llmtest.EmbedDims)); same {
		t.Fatal("S2a's layout passes for the tenant layout: an old collection would never be made again")
	}

	type arm struct {
		name   string
		search func(v []float32, f filter) ([]vectors.Hit, error)
		took   []time.Duration
		r10    float64
		r120   float64
		leaks  int
	}
	fields := []string{"doc", "n"}
	one := func(c *vectors.Client, exact bool) func(v []float32, f filter) ([]vectors.Hit, error) {
		return func(v []float32, f filter) ([]vectors.Hit, error) {
			l, err := c.QueryBatch(ctx, v, []vectors.Search{{Filter: unionFilter(f), Limit: legDepth, Exact: exact}}, fields)
			if err != nil {
				return nil, err
			}
			return l[0], nil
		}
	}
	arms := []*arm{
		{name: "S2a layout, one filter", search: one(old, false)},
		{name: "tenant layout, one filter", search: one(b.vec, false)},
		{name: "tenant layout, a search per scope (as built)", search: func(v []float32, f filter) ([]vectors.Hit, error) {
			l, err := b.vec.QueryBatch(ctx, v, f.searches(legDepth, 0), fields)
			return mergeHits(l, legDepth), err
		}},
	}
	exact := one(old, true)
	ids := func(hs []vectors.Hit, n int) []string {
		out := []string{}
		for _, h := range hs[:min(n, len(hs))] {
			out = append(out, string(h.ID))
		}
		return out
	}
	share := func(got, want []string) float64 {
		if len(want) == 0 {
			return 1
		}
		k := 0
		for _, w := range want {
			if slices.Contains(got, w) {
				k++
			}
		}
		return float64(k) / float64(len(want))
	}
	r := rand.New(rand.NewPCG(17, 19))
	queries := b.tenantQueries(r, benchPeople(homes), 12)
	for i, q := range queries {
		f := newFilter(b.w.areas[q.viewer], Query{})
		v := llmtest.Embedding(q.text)
		truth, err := exact(v, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range arms {
			begin := time.Now()
			got, err := a.search(v, f)
			if err != nil {
				t.Fatal(err)
			}
			if i >= 12 {
				a.took = append(a.took, time.Since(begin))
			}
			a.r10 += share(ids(got, 10), ids(truth, 10))
			a.r120 += share(ids(got, legDepth), ids(truth, legDepth))
			for _, h := range got {
				d, _ := h.Payload["doc"].(float64)
				if !b.w.allowed(q.viewer, b.w.docs[int64(d)]) {
					a.leaks++
				}
			}
		}
	}
	for _, a := range arms {
		slices.Sort(a.took)
		n := float64(len(queries))
		t.Logf("%s: p50 %v, p95 %v; of the exact first 10 %.3f, first %d %.3f; %d leaks", a.name,
			a.took[len(a.took)/2].Round(100*time.Microsecond), a.took[len(a.took)*95/100].Round(100*time.Microsecond),
			a.r10/n, legDepth, a.r120/n, a.leaks)
		if a.leaks > 0 {
			t.Errorf("%s: %d leaks", a.name, a.leaks)
		}
	}
	built := arms[2]
	if got := built.r10 / float64(len(queries)); got < 0.95 {
		t.Fatalf("the search per scope finds %.3f of the exact first 10", got)
	}
}
