package index

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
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
	"hearth/internal/signals"
	"hearth/internal/testenv"
	"hearth/internal/vectors"
)

// The search's speed budget (docs/copilot-v2.md C7): words and meaning
// together under 300 ms at the 95th percentile, without reranking, on
// 100 000 parts. The suite runs it on 10 000 parts (a few seconds to
// load); INDEX_BENCH=1 loads the budget's 100 000 (a few minutes),
// which is how the figure in docs/performance.md was measured.

// allSource is a source whose scope everyone reads: the budget is the
// index's own work, not a module's check. With extra set, the person also
// reads that many small scopes beside it (bench:2 on), as someone who
// reads many calendars, address books and task lists does: each scope is
// one more search in the vector store's batch.
type allSource struct{ extra *int }

func (allSource) Kinds() []string                                      { return []string{"file"} }
func (allSource) Register(*Service)                                    {}
func (allSource) Load(context.Context, string, string) (Loaded, error) { return Loaded{}, ErrGone }
func (a allSource) Areas(context.Context, Viewer) ([]Area, error) {
	out := []Area{{Scope: "bench:1"}}
	if a.extra != nil {
		for i := range *a.extra {
			out = append(out, Area{Scope: "bench:" + strconv.Itoa(i+2)})
		}
	}
	return out, nil
}
func (allSource) Within(context.Context, Viewer, string) (Area, error) {
	return Area{Scope: "bench:1"}, nil
}
func (allSource) Check(_ context.Context, _ Viewer, docs []Candidate) (map[int64]Shown, error) {
	out := map[int64]Shown{}
	for _, d := range docs {
		out[d.ID] = Shown{Title: d.Ref, Path: "/" + d.Ref}
	}
	return out, nil
}
func (allSource) Backfill(context.Context, bool) error { return nil }
func (allSource) Reconcile(context.Context) error      { return nil }

// vocabulary is the bench's words: a few thousand made-up ones, so word
// frequencies spread as in real text (a few common, most rare).
func vocabulary() []string {
	out := make([]string, 6000)
	for i := range out {
		out[i] = fmt.Sprintf("w%dx%d", i%97, i)
	}
	return out
}

func TestSearchBudget(t *testing.T) {
	pool := testenv.Postgres(t)
	qurl, qkey := os.Getenv("TEST_QDRANT_URL"), os.Getenv("TEST_QDRANT_KEY")
	if qurl == "" {
		t.Skip("TEST_QDRANT_URL not set; run scripts/test.sh")
	}
	parts := 10_000
	if os.Getenv("INDEX_BENCH") != "" {
		parts = 100_000
	}
	ctx := context.Background()
	llm := httptest.NewServer(llmtest.New())
	t.Cleanup(llm.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, LiteLLMURL: llm.URL, LiteLLMKey: llmtest.Key,
		QdrantURL: qurl, QdrantKey: qkey, Collection: "bench" + strconv.FormatInt(time.Now().UnixNano(), 36)})
	extra := 0
	s.AddSource(allSource{extra: &extra})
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

	// Four parts a document, each about 300 words.
	words := vocabulary()
	r := rand.New(rand.NewPCG(7, 9))
	body := func() string {
		var b strings.Builder
		for range 300 {
			// Zipf-like: low indexes far more often.
			b.WriteString(words[int(float64(len(words))*r.Float64()*r.Float64()*r.Float64())] + " ")
		}
		return b.String()
	}
	start := time.Now()
	const per = 4
	for d := 0; d < parts/per; d++ {
		hash := sha256.Sum256(binary.BigEndian.AppendUint64(nil, uint64(d)))
		bodies := make([]string, per)
		for i := range bodies {
			bodies[i] = body()
		}
		if err := s.storeParts(ctx, addText(hash[:]), strings.Join(bodies, "\n\n")); err != nil {
			t.Fatal(err)
		}
		doc, err := s.q.PutIndexDoc(ctx, putDoc(d, hash[:]))
		if err != nil {
			t.Fatal(err)
		}
		stored, err := s.q.IndexPartsOf(ctx, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		points := make([]vectors.Point, len(stored))
		dd := Doc{Kind: "file", Ref: strconv.Itoa(d), Scope: "bench:1", Date: time.Unix(int64(d), 0)}
		for i, p := range stored {
			points[i] = vectors.Point{ID: pointID(doc.ID, int(p.N)), Vector: llmtest.Embedding(p.Body), Payload: payload(doc.ID, int(p.N), dd)}
		}
		if err := vec.Upsert(ctx, points); err != nil {
			t.Fatal(err)
		}
		if err := s.q.SetIndexDocVectors(ctx, setVec(doc.ID, hash[:])); err != nil {
			t.Fatal(err)
		}
	}
	// Autovacuum would analyse the new rows within a minute; the test
	// does not wait for it.
	// The word index's pending list folded in, as autovacuum would by
	// now: the budget is for searches in steady state, and a search
	// otherwise reads the whole list the load left (about 400 ms a word
	// search; performance.md, "Words after a bulk load"). With fastupdate
	// off (migration 00052) there is no list and this does nothing.
	if _, err := pool.Exec(ctx, `SELECT gin_clean_pending_list('index_parts_tsv')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE index_parts`); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM index_parts`).Scan(&n)
	t.Logf("%d parts loaded in %v", n, time.Since(start).Round(time.Second))

	// The person searching has signals on two thousand of the documents
	// and fifty people, so the personal ranking (rank.go) does its real
	// work on every search; the same searches are timed with it switched
	// off first, for the difference.
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
		VALUES ('bench', 'x', sha256('bench')) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	sig := store.AddSignalsParams{Now: time.Now(), HalfLife: signals.HalfLife.Seconds()}
	for i := range 2050 {
		kind, ref := "file", strconv.Itoa(i)
		if i >= 2000 {
			kind, ref = signals.KindPerson, "person"+strconv.Itoa(i)+"@example.org"
		}
		sig.Users, sig.Kinds, sig.Refs, sig.Points = append(sig.Users, uid), append(sig.Kinds, kind), append(sig.Refs, ref), append(sig.Points, float32(1+i%5))
	}
	if err := s.q.AddSignals(ctx, sig); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE signals`); err != nil {
		t.Fatal(err)
	}
	v := Viewer{ID: uid}
	// timed runs sixty searches (the same words each time it is called)
	// and gives the times of all but the first ten, sorted.
	timed := func() []time.Duration {
		rr := rand.New(rand.NewPCG(7, 7))
		var took []time.Duration
		for i := range 60 {
			q := strings.Join([]string{words[rr.IntN(len(words))], words[rr.IntN(len(words))], words[rr.IntN(300)]}, " ")
			begin := time.Now()
			res, err := s.Search(ctx, v, Query{Text: q, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if i >= 10 { // the first few warm the caches
				took = append(took, time.Since(begin))
			}
			if res.Meaning != "on" {
				t.Fatalf("meaning %s", res.Meaning)
			}
		}
		slices.Sort(took)
		return took
	}
	switchSignals := func(on bool) {
		set, err := s.settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Straight to the row: SetSettings would empty the table on "off".
		if _, err := pool.Exec(ctx, `UPDATE index_settings SET signals = $1`, on); err != nil {
			t.Fatal(err)
		}
		s.setMu.Lock()
		set.Signals = on
		s.set, s.setAt = set, time.Now()
		s.setMu.Unlock()
	}
	switchSignals(false)
	off := timed()
	switchSignals(true)
	took := timed()
	t.Logf("search on %d parts without personal ranking: p50 %v, p95 %v", n, off[len(off)/2].Round(time.Millisecond), off[len(off)*95/100].Round(time.Millisecond))
	if os.Getenv("INDEX_BENCH_LEGS") != "" {
		f := newFilter([]Area{{Scope: "bench:1"}}, Query{})
		var tw, tt, tm, tp, ts time.Duration
		for range 20 {
			q := strings.Join([]string{words[r.IntN(len(words))], words[r.IntN(len(words))], words[r.IntN(300)]}, " ")
			a := time.Now()
			wp, _ := s.wordParts(ctx, f, q)
			tw += time.Since(a)
			a = time.Now()
			_, _ = s.titleDocs(ctx, f, q)
			tt += time.Since(a)
			a = time.Now()
			mp, _ := s.meaningParts(ctx, f, q)
			tm += time.Since(a)
			fu := fuse(wp, nil, mp)
			a = time.Now()
			fu = s.personal(ctx, uid, fu)
			ts += time.Since(a)
			a = time.Now()
			_, _ = s.passages(ctx, fu[:min(10, len(fu))], q)
			tp += time.Since(a)
		}
		t.Logf("legs, mean of 20: words %v, titles %v, meaning %v, personal ranking %v, passages %v", tw/20, tt/20, tm/20, ts/20, tp/20)
	}
	p50, p95 := took[len(took)/2], took[len(took)*95/100]
	t.Logf("search on %d parts with personal ranking: p50 %v, p95 %v", n, p50.Round(time.Millisecond), p95.Round(time.Millisecond))
	if !raceOn && p95 > 300*time.Millisecond {
		t.Fatalf("search p95 %v over its 300 ms budget", p95)
	}

	// A person who reads many calendars, address books and task lists
	// (docs/plans/one-index.md, step b): 60 small scopes of 20 one-part
	// documents beside the large one, every search naming all 61 (one
	// word search, 61 meaning searches in one batch). The same budget.
	const scopes, each = 60, 20
	for sc := 2; sc < 2+scopes; sc++ {
		scope := "bench:" + strconv.Itoa(sc)
		for d := range each {
			ref := strconv.Itoa(sc) + "-" + strconv.Itoa(d)
			hash := sha256.Sum256([]byte("scope " + ref))
			if err := s.storeParts(ctx, addText(hash[:]), body()); err != nil {
				t.Fatal(err)
			}
			pd := putDoc(0, hash[:])
			pd.Ref, pd.Scope, pd.Title, pd.Path, pd.TitleWords = ref, scope, "doc "+ref, ref, "doc "+ref
			doc, err := s.q.PutIndexDoc(ctx, pd)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := s.q.IndexPartsOf(ctx, hash[:])
			if err != nil {
				t.Fatal(err)
			}
			dd := Doc{Kind: "file", Ref: ref, Scope: scope, Date: time.Unix(int64(d), 0)}
			points := make([]vectors.Point, len(stored))
			for i, p := range stored {
				points[i] = vectors.Point{ID: pointID(doc.ID, int(p.N)), Vector: llmtest.Embedding(p.Body), Payload: payload(doc.ID, int(p.N), dd)}
			}
			if err := vec.Upsert(ctx, points); err != nil {
				t.Fatal(err)
			}
			if err := s.q.SetIndexDocVectors(ctx, setVec(doc.ID, hash[:])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := pool.Exec(ctx, `ANALYZE index_parts`); err != nil {
		t.Fatal(err)
	}
	extra = scopes
	took = timed()
	p50, p95 = took[len(took)/2], took[len(took)*95/100]
	t.Logf("search over %d scopes with personal ranking: p50 %v, p95 %v", 1+scopes, p50.Round(time.Millisecond), p95.Round(time.Millisecond))
	if !raceOn && p95 > 300*time.Millisecond {
		t.Fatalf("search over %d scopes: p95 %v over its 300 ms budget", 1+scopes, p95)
	}
}

func addText(hash []byte) store.AddIndexTextParams {
	return store.AddIndexTextParams{Hash: hash, State: "ready", Chars: 8000}
}

func putDoc(d int, hash []byte) store.PutIndexDocParams {
	ref := strconv.Itoa(d)
	return store.PutIndexDocParams{Kind: "file", Ref: ref, Scope: "bench:1", Dirs: []int64{}, Title: "doc " + ref, Path: ref,
		People: []string{}, DocDate: time.Unix(int64(d), 0), Hash: hash, State: StateReady, TitleWords: "doc " + ref}
}

func setVec(id int64, hash []byte) store.SetIndexDocVectorsParams {
	return store.SetIndexDocVectorsParams{ID: id, VecModel: "standin-embed", Hash: hash}
}
