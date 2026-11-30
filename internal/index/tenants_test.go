package index

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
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

// Search across many people's scopes, with shares between them
// (docs/copilot-v2.md, "Meaning: one collection, a graph per scope"): a
// made-up server of homes of very different sizes, team folders, a space
// library, folders and single files shared across homes. Each person's
// search must find what is theirs and what is shared with them, and
// nothing else (the filter's own test: the source here shows every
// candidate, so a leak of the filter would reach the results). The suite
// runs it on 20 people and about 8 000 parts; INDEX_BENCH=1 on 200 people
// and 100 000 parts, the figures in docs/performance.md.

// tworld is the made-up server.
type tworld struct {
	homes int
	docs  map[int64]tdoc
	// byScope lists each scope's documents (for queries aimed at shared
	// ones).
	byScope map[string][]int64
	// areas are each person's (by Viewer.ID).
	areas map[int64][]Area
	// shared are, per person, documents reachable only through a share
	// (a shared folder or file of another home).
	shared map[int64][]int64
}

type tdoc struct {
	id        int64
	kind, ref string
	scope     string
	dirs      []int64
	words     []string
}

// allowed says whether person v may read d, worked out from the world
// itself, not from the filter.
func (w *tworld) allowed(v int64, d tdoc) bool {
	for _, a := range w.areas[v] {
		switch {
		case a.Ref != "":
			if a.Kind == d.kind && a.Ref == d.ref {
				return true
			}
		case a.Dir != 0:
			if a.Scope == d.scope && slices.Contains(d.dirs, a.Dir) {
				return true
			}
		default:
			if a.Scope == d.scope {
				return true
			}
		}
	}
	return false
}

// tworldSource answers areas from the world and shows every candidate.
type tworldSource struct{ w *tworld }

func (tworldSource) Kinds() []string                                      { return []string{"file"} }
func (tworldSource) Register(*Service)                                    {}
func (tworldSource) Load(context.Context, string, string) (Loaded, error) { return Loaded{}, ErrGone }
func (s tworldSource) Areas(_ context.Context, v Viewer) ([]Area, error) {
	return s.w.areas[v.ID], nil
}
func (tworldSource) Within(context.Context, Viewer, string) (Area, error) { return Area{}, ErrGone }
func (tworldSource) Check(_ context.Context, _ Viewer, docs []Candidate) (map[int64]Shown, error) {
	out := map[int64]Shown{}
	for _, d := range docs {
		out[d.ID] = Shown{Title: d.Ref, Path: "/" + d.Ref}
	}
	return out, nil
}
func (tworldSource) Backfill(context.Context, bool) error { return nil }
func (tworldSource) Reconcile(context.Context) error      { return nil }

// tenantBench is the bench's server: the index with its world loaded.
type tenantBench struct {
	s     *Service
	w     *tworld
	vec   *vectors.Client
	words []string
	parts int
}

// newTenantBench loads the world. Every batch of points written to the
// index's collection is also handed to also (another layout's collection,
// for the comparison).
func newTenantBench(t *testing.T, homes, parts int, also func([]vectors.Point)) *tenantBench {
	pool := testenv.Postgres(t)
	qurl, qkey := os.Getenv("TEST_QDRANT_URL"), os.Getenv("TEST_QDRANT_KEY")
	if qurl == "" {
		t.Skip("TEST_QDRANT_URL not set; run scripts/test.sh")
	}
	ctx := context.Background()
	llm := httptest.NewServer(llmtest.New())
	t.Cleanup(llm.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &tworld{homes: homes, docs: map[int64]tdoc{}, byScope: map[string][]int64{}, areas: map[int64][]Area{}, shared: map[int64][]int64{}}
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, LiteLLMURL: llm.URL, LiteLLMKey: llmtest.Key,
		QdrantURL: qurl, QdrantKey: qkey, Collection: "tenants" + strconv.FormatInt(time.Now().UnixNano(), 36)})
	s.AddSource(tworldSource{w})
	s.Register()
	set, _ := s.Settings(ctx)
	set.EmbedModel = "standin-embed"
	if _, err := s.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	emb, vec, err := s.meaning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ensureCollection(ctx, emb, vec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vec.Drop(context.Background()) })
	emulateModelSize(t, vec)

	r := rand.New(rand.NewPCG(11, 13))
	words := vocabulary()
	// Scopes and their share of the parts: homes by 1/rank (the first
	// person holds about a sixth of everything, as one heavy user does),
	// ten team folders 12 %, a space library 3 %.
	type scope struct {
		key     string
		weight  float64
		folders []int64
	}
	var scopes []scope
	var harmonic float64
	for i := 1; i <= homes; i++ {
		harmonic += 1 / float64(i)
	}
	folderID := int64(1000)
	newFolders := func() []int64 {
		out := make([]int64, 8)
		for i := range out {
			folderID++
			out[i] = folderID
		}
		return out
	}
	for i := 1; i <= homes; i++ {
		scopes = append(scopes, scope{key: "home:" + strconv.Itoa(i), weight: 0.85 / float64(i) / harmonic, folders: newFolders()})
	}
	for i := 1; i <= 10; i++ {
		scopes = append(scopes, scope{key: "tf:" + strconv.Itoa(i), weight: 0.012, folders: newFolders()})
	}
	scopes = append(scopes, scope{key: "lib:1", weight: 0.03, folders: newFolders()})
	folders := map[string][]int64{}
	for _, sc := range scopes {
		folders[sc.key] = sc.folders
	}

	const per = 4 // parts a document
	// A part's words, and its rare ones (the far end of the vocabulary,
	// which few parts hold): a query of those is aimed at it.
	body := func() (string, []string) {
		var b strings.Builder
		var rare []string
		for range 300 {
			i := int(float64(len(words)) * r.Float64() * r.Float64() * r.Float64())
			b.WriteString(words[i] + " ")
			if len(rare) < 3 && i > len(words)/2 {
				rare = append(rare, words[i])
			}
		}
		return b.String(), rare
	}
	start := time.Now()
	n := 0
	for _, sc := range scopes {
		docs := max(1, int(sc.weight*float64(parts)/per))
		for range docs {
			n++
			ref := "t" + strconv.Itoa(n)
			// A document sits in one of the scope's folders, a third of
			// them one level further down.
			top := sc.folders[r.IntN(len(sc.folders))]
			dirs := []int64{top}
			if r.IntN(3) == 0 {
				dirs = append(dirs, top*100+int64(r.IntN(4)))
			}
			hash := sha256.Sum256(binary.BigEndian.AppendUint64(nil, uint64(n)))
			bodies := make([]string, per)
			// The document's aimed words are its first part's rare ones.
			var rare []string
			for i := range bodies {
				var rr []string
				bodies[i], rr = body()
				if i == 0 {
					rare = rr
				}
			}
			if err := s.storeParts(ctx, addText(hash[:]), strings.Join(bodies, "\n\n")); err != nil {
				t.Fatal(err)
			}
			date := time.Unix(int64(n)*3600, 0)
			row, err := s.q.PutIndexDoc(ctx, store.PutIndexDocParams{Kind: "file", Ref: ref, Scope: sc.key, Dirs: dirs, Title: "doc " + ref,
				Path: ref, People: []string{}, DocDate: date, Hash: hash[:], State: StateReady, TitleWords: "doc " + ref})
			if err != nil {
				t.Fatal(err)
			}
			stored, err := s.q.IndexPartsOf(ctx, hash[:])
			if err != nil {
				t.Fatal(err)
			}
			d := Doc{Kind: "file", Ref: ref, Scope: sc.key, Dirs: dirs, Date: date}
			points := make([]vectors.Point, len(stored))
			for i, p := range stored {
				points[i] = vectors.Point{ID: pointID(row.ID, int(p.N)), Vector: llmtest.Embedding(p.Body), Payload: payload(row.ID, int(p.N), d)}
			}
			if err := vec.Upsert(ctx, points); err != nil {
				t.Fatal(err)
			}
			if also != nil {
				also(points)
			}
			if err := s.q.SetIndexDocVectors(ctx, setVec(row.ID, hash[:])); err != nil {
				t.Fatal(err)
			}
			w.docs[row.ID] = tdoc{id: row.ID, kind: "file", ref: ref, scope: sc.key, dirs: dirs, words: rare}
			w.byScope[sc.key] = append(w.byScope[sc.key], row.ID)
		}
	}

	// Who reads what: their home, two team folders, the library, three
	// folders of other homes and two single files of others.
	for v := int64(1); v <= int64(homes); v++ {
		as := []Area{{Scope: "home:" + strconv.FormatInt(v, 10)}, {Scope: "lib:1"}}
		for _, tf := range r.Perm(10)[:2] {
			as = append(as, Area{Scope: "tf:" + strconv.Itoa(tf+1)})
		}
		other := func() string {
			for {
				if o := int64(1 + r.IntN(homes)); o != v {
					return "home:" + strconv.FormatInt(o, 10)
				}
			}
		}
		for range 3 {
			sc := other()
			as = append(as, Area{Scope: sc, Dir: folders[sc][r.IntN(8)]})
		}
		for range 2 {
			sc := other()
			list := w.byScope[sc]
			as = append(as, Area{Kind: "file", Ref: w.docs[list[r.IntN(len(list))]].ref})
		}
		w.areas[v] = as
	}
	for v := int64(1); v <= int64(homes); v++ {
		own := map[string]bool{}
		for _, a := range w.areas[v] {
			if a.Scope != "" && a.Dir == 0 {
				own[a.Scope] = true
			}
		}
		for _, d := range w.docs {
			if !own[d.scope] && w.allowed(v, d) {
				w.shared[v] = append(w.shared[v], d.id)
			}
		}
		slices.Sort(w.shared[v])
	}
	// Steady state, as TestSearchBudget: the word index's pending list
	// folded in (none with fastupdate off).
	if _, err := pool.Exec(ctx, `SELECT gin_clean_pending_list('index_parts_tsv'); ANALYZE index_parts; ANALYZE index_docs`); err != nil {
		t.Fatal(err)
	}
	var np int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM index_parts`).Scan(&np)
	waitIndexed(t, vec)
	t.Logf("%d people, %d documents, %d parts loaded and indexed in %v", homes, len(w.docs), np, time.Since(start).Round(time.Second))
	return &tenantBench{s: s, w: w, vec: vec, words: words, parts: np}
}

// emulateModelSize sets the collection's full-scan threshold to what it
// is for the live model's vectors: Qdrant counts it in kilobytes (10 000
// by default), which is 10 000 of the stand-in's 256-dimension vectors
// but 2 500 of a 1 024-dimension model's. Without it the bench would read
// every scope under 10 000 parts exactly and never walk a graph.
func emulateModelSize(t *testing.T, vec *vectors.Client) {
	t.Helper()
	if _, err := vec.Do(context.Background(), http.MethodPatch, "", map[string]any{"hnsw_config": map[string]any{"full_scan_threshold": 2500}}, nil); err != nil {
		t.Fatal(err)
	}
}

// waitIndexed waits for Qdrant's optimiser to build the graphs, so the
// searches timed walk them.
func waitIndexed(t *testing.T, vec *vectors.Client) {
	t.Helper()
	// The optimiser starts a moment after the last write.
	time.Sleep(3 * time.Second)
	deadline := time.Now().Add(20 * time.Minute)
	for {
		var info struct {
			Result struct {
				Status    string          `json:"status"`
				Optimizer json.RawMessage `json:"optimizer_status"`
			} `json:"result"`
		}
		if _, err := vec.Do(context.Background(), http.MethodGet, "", nil, &info); err != nil {
			t.Fatal(err)
		}
		if info.Result.Status == "green" && string(info.Result.Optimizer) == `"ok"` {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("collection %s not indexed: %s", vec.Collection(), info.Result.Status)
		}
		time.Sleep(time.Second)
	}
}

// tenantQueries are the bench's searches: for each person, words of a
// document shared with them (it must be found), and random words.
func (b *tenantBench) tenantQueries(r *rand.Rand, people []int64, each int) []tquery {
	var out []tquery
	for _, v := range people {
		for i := range each {
			q := tquery{viewer: v}
			if sh := b.w.shared[v]; i%2 == 0 && len(sh) > 0 {
				d := b.w.docs[sh[r.IntN(len(sh))]]
				if len(d.words) >= 2 {
					q.want = d.id
					q.text = strings.Join(d.words, " ")
				}
			}
			if q.text == "" {
				q.text = strings.Join([]string{b.words[r.IntN(len(b.words))], b.words[r.IntN(len(b.words))], b.words[r.IntN(300)]}, " ")
			}
			out = append(out, q)
		}
	}
	return out
}

type tquery struct {
	viewer int64
	text   string
	// want is a shared document the query's words come from (0: none).
	want int64
}

// benchPeople are the searchers: the heaviest homes, middling and small
// ones.
func benchPeople(homes int) []int64 {
	var out []int64
	for _, v := range []int{1, 2, 3, 5, 8, 13, 21, 34, 55, 89, 144, 199} {
		if v <= homes {
			out = append(out, int64(v))
		}
	}
	return out
}

func TestTenantSearch(t *testing.T) {
	homes, parts := 20, 8000
	if os.Getenv("INDEX_BENCH") != "" {
		homes, parts = 200, 100_000
	}
	b := newTenantBench(t, homes, parts, nil)
	ctx := context.Background()
	r := rand.New(rand.NewPCG(3, 5))
	queries := b.tenantQueries(r, benchPeople(homes), 12)
	var took []time.Duration
	leaks, aimed, found := 0, 0, 0
	for i, q := range queries {
		begin := time.Now()
		res, err := b.s.Search(ctx, Viewer{ID: q.viewer}, Query{Text: q.text, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if i >= 12 { // the first few warm the caches
			took = append(took, time.Since(begin))
		}
		if res.Meaning != "on" {
			t.Fatalf("meaning %s", res.Meaning)
		}
		for _, h := range res.Hits {
			if !b.w.allowed(q.viewer, b.w.docs[h.Doc]) {
				leaks++
				t.Errorf("person %d was shown document %d (%s) they may not read", q.viewer, h.Doc, b.w.docs[h.Doc].scope)
			}
		}
		// The aimed document by its words alone: the stand-in's vectors
		// know nothing of these words (they hash every word of a part
		// into 256 buckets, so a part is near whatever shares its common
		// words), and fused with them a document found first by its
		// words can fall out of the ten. Found by the words, it went
		// through the filter; TestTenantLayouts holds the meaning leg to
		// exact search over the same filters.
		if q.want != 0 {
			aimed++
			wres, err := b.s.Search(ctx, Viewer{ID: q.viewer}, Query{Text: q.text, Limit: 10, Match: MatchWords})
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(wres.Hits, func(h Hit) bool { return h.Doc == q.want }) {
				found++
			}
		}
	}
	if os.Getenv("INDEX_BENCH_LEGS") != "" {
		var tw, tt, tm, tp time.Duration
		for _, q := range queries[:40] {
			f := newFilter(b.w.areas[q.viewer], Query{})
			a := time.Now()
			wp, _ := b.s.wordParts(ctx, f, q.text)
			tw += time.Since(a)
			a = time.Now()
			_, _ = b.s.titleDocs(ctx, f, q.text)
			tt += time.Since(a)
			a = time.Now()
			mp, _ := b.s.meaningParts(ctx, f, q.text)
			tm += time.Since(a)
			fu := fuse(wp, nil, mp)
			a = time.Now()
			_, _ = b.s.passages(ctx, fu[:min(10, len(fu))], q.text)
			tp += time.Since(a)
		}
		t.Logf("legs, mean of 40: words %v, titles %v, meaning %v, passages %v", tw/40, tt/40, tm/40, tp/40)
	}
	slices.Sort(took)
	t.Logf("search on %d parts, %d people: p50 %v, p95 %v; %d leaks; shared documents found %d of %d", b.parts, homes,
		took[len(took)/2].Round(time.Millisecond), took[len(took)*95/100].Round(time.Millisecond), leaks, found, aimed)
	if leaks > 0 {
		t.Fatalf("%d leaks", leaks)
	}
	// The words of a shared document are its own rare words: it is
	// found in its person's first ten.
	if aimed == 0 || found < aimed {
		t.Fatalf("shared documents found %d of %d", found, aimed)
	}
	// The speed budget is TestSearchBudget's in the suite; here it is
	// judged on the measured run (INDEX_BENCH), where the world is the
	// budget's size.
	if p95 := took[len(took)*95/100]; os.Getenv("INDEX_BENCH") != "" && !raceOn && p95 > 300*time.Millisecond {
		t.Fatalf("search p95 %v over its 300 ms budget", p95)
	}
}
