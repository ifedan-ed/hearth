package index

import (
	"context"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// oldWordSQL is the word finder as it was before it read only the
// person's documents (docs/performance.md, "Many people at once"): every
// person's parts matched first, the person's filter after. Its only
// change is the order among equal scores (by document and part), which
// the old statement left to chance, so the two lists can be compared
// whole.
func oldWordSQL(f filter, lexemes []string, weights []float64) (string, []any) {
	cond, args := f.sql(3)
	return `
		WITH m AS (
			SELECT x.hash, x.n, sum(t.w) AS sc
			FROM unnest($1::text[], $2::float8[]) AS t (l, w)
			JOIN LATERAL (SELECT hash, n FROM index_parts WHERE tsv @@ quote_literal(t.l)::tsquery) x ON true
			GROUP BY x.hash, x.n),
		c AS (
			SELECT d.id, d.kind, d.ref, m.hash, m.n, m.sc
			FROM m JOIN index_docs d ON d.hash = m.hash
			WHERE d.state = 'ready' AND ` + cond + `
			ORDER BY m.sc DESC, d.id, m.n LIMIT ` + itoa(5*f.legs()) + `),
		q AS (SELECT ` + termsQuery + ` AS tq)
		SELECT c.id, c.kind, c.ref, c.n FROM c JOIN index_parts p ON p.hash = c.hash AND p.n = c.n, q
		ORDER BY c.sc DESC, ts_rank(p.tsv, q.tq, 1) DESC, c.id, c.n
		LIMIT ` + itoa(f.legs()), append([]any{lexemes, weights}, args...)
}

// TestWordFinderReadsOnlyThePersonsDocuments: the word finder that reads
// only the person's documents finds exactly what the one that read every
// person's parts found, in the same order, for every kind of person on
// the made-up server (a heavy home, small ones, readers of team folders,
// a space's library, folders and files shared from other homes), for
// shared documents' own words and for random ones. INDEX_BENCH=1 runs it
// on 200 people and 100,000 parts and prints both statements' times.
func TestWordFinderReadsOnlyThePersonsDocuments(t *testing.T) {
	homes, parts := 20, 8000
	if testing.Short() {
		t.Skip("-short leaves the made-up server out")
	}
	bench := false
	if os.Getenv("INDEX_BENCH") != "" {
		homes, parts, bench = 200, 100_000, true
	}
	b := newTenantBench(t, homes, parts, nil)
	ctx := context.Background()
	// The statistics the finder weighs words by.
	if _, err := b.s.Pool.Exec(ctx, `ANALYZE index_parts`); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(11, 13))
	var people []int64
	for v := range int64(homes) {
		people = append(people, v+1)
	}
	queries := b.tenantQueries(r, people, 6)
	run := func(build func(filter, []string, []float64) (string, []any), f filter, text string) ([]rankedPart, time.Duration) {
		t.Helper()
		terms, err := b.s.wordTerms(ctx, text)
		if err != nil {
			t.Fatal(err)
		}
		if len(terms) == 0 {
			return nil, 0
		}
		lex, w := make([]string, len(terms)), make([]float64, len(terms))
		for i, tm := range terms {
			lex[i], w[i] = tm.lexeme, tm.weight
		}
		sql, args := build(f, lex, w)
		began := time.Now()
		rows, err := b.s.Pool.Query(ctx, sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []rankedPart
		for rows.Next() {
			var p rankedPart
			if err := rows.Scan(&p.doc, &p.kind, &p.ref, &p.n); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out, time.Since(began)
	}
	var oldTook, newTook []time.Duration
	compared, nonEmpty, sharedFound := 0, 0, 0
	for _, q := range queries {
		for _, f := range []filter{
			newFilter(b.w.areas[q.viewer], Query{}),
			// Narrowed the way the Copilot and the filters narrow.
			newFilter(b.w.areas[q.viewer], Query{Kinds: []string{"file"}, Limit: 3}),
		} {
			before, tb := run(oldWordSQL, f, q.text)
			after, ta := run(wordSQL, f, q.text)
			if !slices.Equal(before, after) {
				t.Fatalf("person %d, %q: the finders disagree\nevery part first: %v\nthe person's first: %v", q.viewer, q.text, before, after)
			}
			// The other way through the statement finds the same.
			few := fewParts
			fewParts = 0
			byWords, _ := run(wordSQL, f, q.text)
			fewParts = few
			if !slices.Equal(after, byWords) {
				t.Fatalf("person %d, %q: by the words' index %v, by document %v", q.viewer, q.text, byWords, after)
			}
			compared++
			if len(after) > 0 {
				nonEmpty++
			}
			if q.want != 0 && slices.ContainsFunc(after, func(p rankedPart) bool { return p.doc == q.want }) {
				sharedFound++
			}
			oldTook, newTook = append(oldTook, tb), append(newTook, ta)
		}
	}
	// Not a vacuous comparison: most queries find something, and the
	// documents shared with people are among what their words find.
	if nonEmpty < compared/2 || sharedFound == 0 {
		t.Fatalf("%d of %d comparisons found anything, %d shared documents found", nonEmpty, compared, sharedFound)
	}
	slices.Sort(oldTook)
	slices.Sort(newTook)
	t.Logf("%d comparisons on %d parts and %d people, identical; word finder p50 / p95: every part first %v / %v, the person's first %v / %v (bench %v)",
		compared, b.parts, homes, oldTook[len(oldTook)/2], oldTook[len(oldTook)*95/100], newTook[len(newTook)/2], newTook[len(newTook)*95/100], bench)
	// The plans, for a heavy home and a small one.
	for _, v := range []int64{1, int64(homes)} {
		f := newFilter(b.w.areas[v], Query{})
		text := strings.Join([]string{b.words[100], b.words[2000]}, " ")
		terms, _ := b.s.wordTerms(ctx, text)
		lex, w := make([]string, len(terms)), make([]float64, len(terms))
		for i, tm := range terms {
			lex[i], w[i] = tm.lexeme, tm.weight
		}
		sql, args := wordSQL(f, lex, w)
		rows, err := b.s.Pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) "+sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var l string
			_ = rows.Scan(&l)
			plan = append(plan, l)
		}
		rows.Close()
		t.Logf("plan for person %d:\n%s", v, strings.Join(plan, "\n"))
	}
}
