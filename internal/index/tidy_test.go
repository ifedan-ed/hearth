package index

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"hearth/internal/llm/llmtest"
	"hearth/internal/vectors"
)

// tidyService is layoutService with a model chosen, its collection made
// and docs documents of points points each.
func tidyService(t *testing.T, docs, points int) (*Service, *vectors.Client, []int64) {
	t.Helper()
	s, ctx := layoutService(t), t.Context()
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
	var ids []int64
	for i := range docs {
		hash := sha256.Sum256([]byte("tidy " + strconv.Itoa(i)))
		if err := s.storeParts(ctx, addText(hash[:]), "words"); err != nil {
			t.Fatal(err)
		}
		row, err := s.q.PutIndexDoc(ctx, putDoc(i, hash[:]))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
		addPoints(t, vec, row.ID, points)
	}
	return s, vec, ids
}

func addPoints(t *testing.T, vec *vectors.Client, doc int64, n int) {
	t.Helper()
	var ps []vectors.Point
	for i := range n {
		ps = append(ps, vectors.Point{ID: pointID(doc, i), Vector: llmtest.Embedding("words"),
			Payload: payload(doc, i, Doc{Kind: "file", Ref: strconv.FormatInt(doc, 10), Scope: "bench:1"})})
	}
	if err := vec.Upsert(t.Context(), ps); err != nil {
		t.Fatal(err)
	}
}

func pointsOf(t *testing.T, vec *vectors.Client, doc int64) int {
	t.Helper()
	n, err := vec.Count(t.Context(), vectors.Filter{Must: []any{vectors.Match("doc", doc)}})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTidy: the points of documents that are gone go, a few to a step,
// from where an interrupted walk was; those of documents there are, of
// ids not given out yet and of other databases stay; the collection of a
// model no longer used goes.
func TestTidy(t *testing.T) {
	defer func(n int) { tidyStep = n }(tidyStep)
	tidyStep = 3
	s, vec, ids := tidyService(t, 6, 4)
	ctx := t.Context()
	set, err := s.q.IndexSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	collection := func(name string) *vectors.Client {
		c := vectors.New(s.QdrantURL, s.QdrantKey, name)
		if err := c.Ensure(ctx, contentSpec(llmtest.EmbedDims)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Drop(context.Background()) })
		return c
	}
	old, other := collection(s.collectionFor(set.Space, "old-model")), collection(s.collectionFor("elsewhere", "old-model"))
	const later = 1 << 40 // of a database restored since: not given out
	addPoints(t, vec, later, 2)
	if _, err := s.Pool.Exec(ctx, `DELETE FROM index_docs WHERE id = ANY($1)`, ids[:3]); err != nil {
		t.Fatal(err)
	}

	// Two steps of a walk, then the server stops.
	if _, err := s.q.IndexTidyState(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.q.StartIndexTidy(ctx, vec.Collection()); err != nil {
		t.Fatal(err)
	}
	var from *string
	var before int64
	for range 2 {
		next, n, err := s.tidyOne(ctx, vec, from)
		if err != nil || next == nil {
			t.Fatalf("step: %v, %v", next, err)
		}
		from, before = next, before+n
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE index_tidy SET next_point = $1, removing = $2`, from, before); err != nil {
		t.Fatal(err)
	}
	if err := s.runTidy(ctx, nil); err != nil {
		t.Fatal(err)
	}

	for i, id := range ids {
		if got, want := pointsOf(t, vec, id), map[bool]int{true: 0, false: 4}[i < 3]; got != want {
			t.Errorf("document %d: %d points, want %d", i, got, want)
		}
	}
	if n := pointsOf(t, vec, later); n != 2 {
		t.Errorf("a later id: %d points, want 2", n)
	}
	names, err := vectors.Collections(ctx, s.QdrantURL, s.QdrantKey)
	if err != nil || slices.Contains(names, old.Collection()) || !slices.Contains(names, other.Collection()) || !slices.Contains(names, vec.Collection()) {
		t.Errorf("collections left: %v, %v", names, err)
	}
	st, err := s.Status(ctx)
	if err != nil || st.TidiedAt == nil || st.Tidied != 3 {
		t.Errorf("status: %v, %d, %v; want 3 removed", st.TidiedAt, st.Tidied, err)
	}
}

// TestTidyWhen: not again right after a walk, but at once after a delete
// Qdrant did not take; and nothing while search by meaning is off.
func TestTidyWhen(t *testing.T) {
	s, vec, ids := tidyService(t, 2, 1)
	ctx := t.Context()
	run := func() {
		t.Helper()
		if err := s.runTidy(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if _, err := s.Pool.Exec(ctx, `DELETE FROM index_docs WHERE id = $1`, ids[0]); err != nil {
		t.Fatal(err)
	}
	run()
	if pointsOf(t, vec, ids[0]) != 1 {
		t.Fatal("walked again at once")
	}

	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer down.Close()
	s.vecMu.Lock()
	s.vec = vectors.New(down.URL, "", vec.Collection())
	s.vecMu.Unlock()
	if err := s.Forget(ctx, []string{"file"}, []string{"1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.runTidy(ctx, nil); err == nil {
		t.Fatal("a walk with Qdrant down ended well")
	}
	s.vecMu.Lock()
	s.vec = vec
	s.vecMu.Unlock()
	run()
	if a, b := pointsOf(t, vec, ids[0]), pointsOf(t, vec, ids[1]); a != 0 || b != 0 {
		t.Fatalf("after Qdrant was back: %d and %d points, want none", a, b)
	}

	addPoints(t, vec, ids[0], 1)
	if err := s.q.WantIndexTidy(ctx); err != nil {
		t.Fatal(err)
	}
	s.setMu.Lock()
	s.set.EmbedModel = ""
	s.setMu.Unlock()
	run()
	if pointsOf(t, vec, ids[0]) != 1 {
		t.Fatal("walked with search by meaning off")
	}
}

// TestModelChosenAgain: a model left and chosen again starts with an
// empty collection, and the documents it held are embedded again.
func TestModelChosenAgain(t *testing.T) {
	s, vec, ids := tidyService(t, 1, 1)
	ctx := t.Context()
	hash := sha256.Sum256([]byte("tidy 0"))
	if err := s.q.SetIndexDocVectors(ctx, setVec(ids[0], hash[:])); err != nil {
		t.Fatal(err)
	}
	set, _ := s.Settings(ctx)
	for _, model := range []string{"", "standin-embed"} {
		set.EmbedModel = model
		if _, err := s.SetSettings(ctx, set); err != nil {
			t.Fatal(err)
		}
	}
	embedded := func() {
		t.Helper()
		if err := s.runEmbed(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if n := pointsOf(t, vec, ids[0]); n != 1 {
			t.Fatalf("%d points, want 1", n)
		}
	}
	embedded()

	// Qdrant lost its data while Hearth runs: writing fails, and the next
	// try makes the collection again.
	if err := vec.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE index_docs SET vec_model = ''`); err != nil {
		t.Fatal(err)
	}
	if err := s.runEmbed(ctx, nil); err == nil {
		t.Fatal("points written to a missing collection")
	}
	embedded()
}
