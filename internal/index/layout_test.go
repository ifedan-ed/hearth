package index

import (
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/llm/llmtest"
	"hearth/internal/testenv"
	"hearth/internal/vectors"
)

// The meaning collection's layout and the meaning cutoff
// (docs/copilot-v2.md, "Meaning: one collection, a graph per scope" and
// "The meaning cutoff").

func TestMeaningPageLimit(t *testing.T) {
	s := layoutService(t)
	ctx := context.Background()
	set, err := s.Settings(ctx)
	if err != nil || set.EmbedPages != 200 {
		t.Fatalf("default: %+v, %v", set, err)
	}
	set.EmbedModel = "standin-embed"
	hash := sha256.Sum256([]byte("book"))
	if err := s.q.AddIndexText(ctx, addText(hash[:])); err != nil {
		t.Fatal(err)
	}
	var heads, bodies []string
	for page := 1; page <= 1304; page++ {
		heads = append(heads, "Page "+strconv.Itoa(page))
		bodies = append(bodies, "garden committee meeting")
	}
	if err := s.q.AddIndexParts(ctx, store.AddIndexPartsParams{Hash: hash[:], Headings: heads, Bodies: bodies}); err != nil {
		t.Fatal(err)
	}
	row, err := s.q.PutIndexDoc(ctx, putDoc(1, hash[:]))
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{200, 1304, 1} {
		set.EmbedPages = limit
		if _, err := s.SetSettings(ctx, set); err != nil {
			t.Fatal(err)
		}
		if limit == 1304 {
			stale := setVec(row.ID, hash[:])
			stale.Pages = 200
			if err := s.q.SetIndexDocVectors(ctx, stale); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.runEmbed(ctx, nil); err != nil {
			t.Fatal(err)
		}
		_, vec, err := s.meaning(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if limit == 200 {
			t.Cleanup(func() { _ = vec.Drop(context.Background()) })
		}
		hits, err := vec.Scroll(ctx, vectors.Filter{Must: []any{vectors.Match("doc", row.ID)}}, 1400, false)
		if err != nil || len(hits) != limit {
			t.Fatalf("limit %d: %d points, %v", limit, len(hits), err)
		}
	}
	if parts, err := s.q.IndexPartsOf(ctx, hash[:]); err != nil || len(parts) != 1304 {
		t.Fatalf("word index: %d parts, %v", len(parts), err)
	}
}

// TestSearchesPerScope: the filter becomes one search per scope, never
// one naming two scopes, with the narrowing on each.
func TestSearchesPerScope(t *testing.T) {
	f := newFilter([]Area{
		{Scope: "home:1"}, {Scope: "tf:2"},
		{Scope: "home:3", Dir: 30}, {Scope: "home:3", Dir: 31}, // two folders of one home: one search
		{Scope: "home:1", Dir: 10}, // inside a scope read whole: nothing more
		{Kind: "file", Ref: "77"}, {Kind: "note", Ref: "77"},
	}, Query{Kinds: []string{"file"}, After: time.Unix(100, 0)})
	got := f.searches(120, 0.4)
	if len(got) != 4 {
		t.Fatalf("%d searches: %+v", len(got), got)
	}
	scopes := []string{"home:1", "tf:2", "home:3"}
	for i, s := range got {
		if s.Limit != 120 || s.MinScore != 0.4 {
			t.Fatalf("search %d: %+v", i, s)
		}
		// Each search's first condition is its place, then the kind and
		// the date.
		if len(s.Filter.Must) != 3 && !(i == 2 && len(s.Filter.Must) == 4) {
			t.Fatalf("search %d's conditions: %+v", i, s.Filter.Must)
		}
		if i < 3 {
			if m := s.Filter.Must[0].(map[string]any); m["key"] != "scope" || m["match"].(map[string]any)["value"] != scopes[i] {
				t.Fatalf("search %d names %v, want %s", i, m, scopes[i])
			}
		}
	}
	dirs := got[2].Filter.Must[1].(map[string]any)
	if dirs["key"] != "dirs" || len(dirs["match"].(map[string]any)["any"].([]int64)) != 2 {
		t.Fatalf("the shared folders' search: %+v", got[2].Filter.Must)
	}
	refs := got[3].Filter.Must[0].(map[string]any)
	if refs["key"] != "ref" || len(refs["match"].(map[string]any)["any"].([]string)) != 2 {
		t.Fatalf("the shared files' search: %+v", got[3].Filter.Must)
	}
	if len(newFilter(nil, Query{}).searches(10, 0)) != 0 {
		t.Fatal("no areas, no searches")
	}
}

func TestMergeHits(t *testing.T) {
	h := func(id string, s float64) vectors.Hit { return vectors.Hit{ID: []byte(`"` + id + `"`), Score: s} }
	got := mergeHits([][]vectors.Hit{{h("a", 0.9), h("b", 0.5)}, {h("c", 0.7), h("a", 0.9)}, nil}, 2)
	if len(got) != 2 || string(got[0].ID) != `"a"` || string(got[1].ID) != `"c"` {
		t.Fatalf("%+v", got)
	}
}

// layoutService is an index on the test Postgres and Qdrant with the
// stand-in's embedding model chosen.
func layoutService(t *testing.T) *Service {
	t.Helper()
	return layoutServiceOn(t, llmtest.New())
}

// layoutServiceOn is layoutService with its model proxy.
func layoutServiceOn(t *testing.T, proxy http.Handler) *Service {
	t.Helper()
	pool := testenv.Postgres(t)
	qurl, qkey := os.Getenv("TEST_QDRANT_URL"), os.Getenv("TEST_QDRANT_KEY")
	if qurl == "" {
		t.Skip("TEST_QDRANT_URL not set; run scripts/test.sh")
	}
	llm := httptest.NewServer(proxy)
	t.Cleanup(llm.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, LiteLLMURL: llm.URL, LiteLLMKey: llmtest.Key,
		QdrantURL: qurl, QdrantKey: qkey, Collection: "layout" + strconv.FormatInt(time.Now().UnixNano(), 36)})
	s.AddSource(allSource{})
	s.Register()
	return s
}

// TestOldLayoutMadeAgain: a collection S2a made (one graph, no tenant)
// is dropped and made in the tenant layout, and the documents it held
// wait to be embedded again; the new one is left as it is.
func TestOldLayoutMadeAgain(t *testing.T) {
	s := layoutService(t)
	ctx := context.Background()
	set, _ := s.Settings(ctx)
	set.EmbedModel = "standin-embed"
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	emb, vec, err := s.meaning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vec.Drop(context.Background()) })
	// The collection as S2a made it, with a point, and a document marked
	// as embedded in it.
	if err := vec.Ensure(ctx, vectors.Spec{Size: llmtest.EmbedDims, Keyword: []string{"kind", "scope", "ref", "people"},
		Integer: []string{"doc", "dirs", "date"}}); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("old layout"))
	if err := s.storeParts(ctx, addText(hash[:]), "old words"); err != nil {
		t.Fatal(err)
	}
	row, err := s.q.PutIndexDoc(ctx, putDoc(1, hash[:]))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.q.SetIndexDocVectors(ctx, setVec(row.ID, hash[:])); err != nil {
		t.Fatal(err)
	}
	if err := vec.Upsert(ctx, []vectors.Point{{ID: pointID(row.ID, 0), Vector: llmtest.Embedding("old words"),
		Payload: payload(row.ID, 0, Doc{Kind: "file", Ref: "1", Scope: "bench:1"})}}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.q.IndexDocsToEmbedCount(ctx, "standin-embed"); n != 0 {
		t.Fatalf("%d to embed before", n)
	}

	if err := s.ensureCollection(ctx, emb, vec); err != nil {
		t.Fatal(err)
	}
	exists, same, err := vec.Matches(ctx, contentSpec(llmtest.EmbedDims))
	if err != nil || !exists || !same {
		t.Fatalf("after: exists %v, same %v, %v", exists, same, err)
	}
	if n, _ := vec.Count(ctx, vectors.Filter{}); n != 0 {
		t.Fatalf("%d old points kept", n)
	}
	if n, _ := s.q.IndexDocsToEmbedCount(ctx, "standin-embed"); n != 1 {
		t.Fatalf("%d to embed after, want 1", n)
	}
	// Embedded again into the new layout, then left alone by a restart
	// (a new Service's first ensure).
	if err := s.runEmbed(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := vec.Count(ctx, vectors.Filter{}); n != 1 {
		t.Fatalf("%d points after embedding again", n)
	}
	s.vecMu.Lock()
	s.vecDims = 0
	s.vecMu.Unlock()
	if err := s.ensureCollection(ctx, emb, vec); err != nil {
		t.Fatal(err)
	}
	if n, _ := vec.Count(ctx, vectors.Filter{}); n != 1 {
		t.Fatalf("a collection in the new layout was made again: %d points", n)
	}
}

// TestMeaningCutoff: with the model's cutoff, a query near nothing gets
// nothing by meaning while its words still find what they find; with
// none, the nearest parts come back whatever they are.
func TestMeaningCutoff(t *testing.T) {
	s := layoutService(t)
	ctx := context.Background()
	set, _ := s.Settings(ctx)
	set.EmbedModel = "standin-embed"
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	emb, vec, err := s.meaning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vec.Drop(context.Background()) })
	if err := s.ensureCollection(ctx, emb, vec); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"the boiler service invoice for march", "minutes of the garden committee meeting"} {
		hash := sha256.Sum256([]byte(text))
		if err := s.storeParts(ctx, addText(hash[:]), text); err != nil {
			t.Fatal(err)
		}
		row, err := s.q.PutIndexDoc(ctx, putDoc(i, hash[:]))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.q.SetIndexDocVectors(ctx, store.SetIndexDocVectorsParams{ID: row.ID, VecModel: "standin-embed", Hash: hash[:]}); err != nil {
			t.Fatal(err)
		}
		d := Doc{Kind: "file", Ref: strconv.Itoa(i), Scope: "bench:1"}
		if err := vec.Upsert(ctx, []vectors.Point{{ID: pointID(row.ID, 0), Vector: llmtest.Embedding(text), Payload: payload(row.ID, 0, d)}}); err != nil {
			t.Fatal(err)
		}
	}
	search := func(text, match string) int {
		res, err := s.Search(ctx, Viewer{ID: 1}, Query{Text: text, Match: match})
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Hits)
	}
	// No cutoff: nonsense still gets the nearest parts.
	if n := search("zorblat quixotic plumbus", MatchMeaning); n == 0 {
		t.Fatal("without a cutoff the meaning finder returned nothing; the test proves nothing")
	}
	set.MinScore = 0.5
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Settings(ctx); got.MinScore != 0.5 {
		t.Fatalf("cutoff stored as %v", got.MinScore)
	}
	if n := search("zorblat quixotic plumbus", MatchMeaning); n != 0 {
		t.Fatalf("nonsense found %d documents by meaning past the cutoff", n)
	}
	if n := search("boiler service invoice march", MatchMeaning); n != 1 {
		t.Fatalf("a near query found %d by meaning, want 1", n)
	}
	// The words are not cut: "garden" is a word of one document, and its
	// similarity to the query is under the cutoff.
	if n := search("garden zorblat quixotic plumbus", MatchBoth); n != 1 {
		t.Fatalf("both finders found %d, want the word hit", n)
	}
	// Choosing Off clears the cutoff.
	set.EmbedModel = ""
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Settings(ctx); got.MinScore != 0 {
		t.Fatalf("cutoff %v kept with no model", got.MinScore)
	}
}

// TestMovedWhileEmbedded: a document moved to another storage while the
// model works on its words is embedded again for its new place.
func TestMovedWhileEmbedded(t *testing.T) {
	ctx := context.Background()
	stand := llmtest.New()
	var s *Service
	s = layoutServiceOn(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			if _, err := s.Pool.Exec(ctx, `UPDATE index_docs SET scope = 'home:2', dirs = '{7}' WHERE ref = '1'`); err != nil {
				t.Error(err)
			}
		}
		stand.ServeHTTP(w, r)
	}))
	set, _ := s.Settings(ctx)
	set.EmbedModel = "standin-embed"
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	_, vec, err := s.meaning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vec.Drop(context.Background()) })
	hash := sha256.Sum256([]byte("moved"))
	if err := s.storeParts(ctx, addText(hash[:]), "garden committee meeting"); err != nil {
		t.Fatal(err)
	}
	row, err := s.q.PutIndexDoc(ctx, putDoc(1, hash[:]))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runEmbed(ctx, nil); err != nil {
		t.Fatal(err)
	}
	hits, err := vec.Scroll(ctx, vectors.Filter{Must: []any{vectors.Match("doc", row.ID)}}, 10, false)
	if err != nil || len(hits) != 1 || hits[0].Payload["scope"] != "home:2" {
		t.Fatalf("its points: %+v, %v", hits, err)
	}
	var model string
	if err := s.Pool.QueryRow(ctx, `SELECT vec_model FROM index_docs WHERE id = $1`, row.ID).Scan(&model); err != nil || model != "standin-embed" {
		t.Errorf("marked %q, %v", model, err)
	}
}
