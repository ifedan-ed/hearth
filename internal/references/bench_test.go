package references

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"hearth/internal/csl"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// The 10,000-record library the speed figures in docs/performance.md
// ("References: collections and duplicates") are measured on: made-up
// journal articles with abstracts (so the rows are as large as PubMed's),
// 60 collections ten across and two deep, each record in one or two of
// them, and about 3% duplicates (a copy with another DOI form, a title
// in another case, or the same paper without identifiers).
//
// Run: TEST_DATABASE_URL=... go test ./internal/references -run '^$' -bench .
// (scripts/test.sh starts a database).

// benchLib is the generated library and what the benchmarks open.
type benchLib struct {
	s    *Service
	g    Grant
	top  int64 // a top-level collection with five under it
	leaf int64 // one of those five
}

var benchWords = strings.Fields(`cardiac surgery children outcomes randomized trial heart failure
valve repair replacement rheumatic disease echocardiography screening mortality cohort study
congenital defects pulmonary hypertension infants neonatal follow-up adults register meta-analysis
systematic review imaging risk factors prevalence incidence treatment therapy prophylaxis penicillin
antibiotic stroke atrial fibrillation anticoagulation warfarin pregnancy maternal fetal growth`)

var benchNames = strings.Fields(`Okafor Morgan Nair Smith Zhang Garcia Muller Rossi Kowalski Silva
Nakamura Hansen Dubois Novak Ahmed Kim Ivanova Jensen Costa Mensah Adeyemi Lindqvist`)

// benchItem is record i of the library: deterministic for its seed.
func benchItem(r *rand.Rand, i int) csl.Item {
	words := make([]string, 8+r.IntN(8))
	for k := range words {
		words[k] = benchWords[r.IntN(len(benchWords))]
	}
	// One of 400 rarer topic words, so a narrow search finds about 25.
	topic := "kawa" + string(rune('a'+i%400/20)) + string(rune('a'+i%20))
	title := strings.ToUpper(words[0][:1]) + words[0][1:] + " " + strings.Join(words[1:], " ") + " " + topic + fmt.Sprintf(" %d", i)
	var authors []csl.Name
	for k := 0; k < 2+r.IntN(5); k++ {
		authors = append(authors, csl.Name{Family: benchNames[r.IntN(len(benchNames))], Given: string(rune('A' + r.IntN(26)))})
	}
	var abs strings.Builder
	for abs.Len() < 1200 {
		abs.WriteString(benchWords[r.IntN(len(benchWords))])
		abs.WriteByte(' ')
	}
	it := csl.Item{Type: "article-journal", Title: title, Author: authors, Issued: csl.NewDate(1990+r.IntN(36), 1+r.IntN(12), 0),
		ContainerTitle: "Journal of " + strings.ToUpper(benchWords[r.IntN(len(benchWords))][:1]) + benchWords[r.IntN(len(benchWords))][1:],
		Volume:         fmt.Sprint(1 + r.IntN(80)), Page: fmt.Sprintf("%d-%d", 100+i%800, 110+i%800), Abstract: abs.String()}
	if r.IntN(10) < 8 {
		it.DOI = fmt.Sprintf("10.1000/bench.%d", i)
	}
	if r.IntN(10) < 6 {
		it.PMID = fmt.Sprint(30000000 + i)
	}
	return it
}

// newBenchLib fills a library of n records (the duplicates among them).
func newBenchLib(b *testing.B, n int) *benchLib {
	b.Helper()
	ctx := context.Background()
	pool := testenv.Postgres(b)
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, kind, webauthn_handle) VALUES ('bench', 'x', 'user', decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`).Scan(&uid); err != nil {
		b.Fatal(err)
	}
	s := New(pool, nil, nil, nil, nil, "https://hearth.example")
	a := Actor{ID: uid, Username: "bench"}
	libs, err := s.Libraries(ctx, a)
	if err != nil {
		b.Fatal(err)
	}
	g, err := s.Authorize(ctx, a, Target{Kind: OnLibrary, ID: libs[0].ID}, NeedDelete)
	if err != nil {
		b.Fatal(err)
	}
	bl := &benchLib{s: s, g: g}
	// Ten top-level collections, five under each.
	var leaves []int64
	for t := 0; t < 10; t++ {
		top, err := s.CreateCollection(ctx, g, CollectionEdit{Name: fmt.Sprintf("Project %d", t)})
		if err != nil {
			b.Fatal(err)
		}
		for k := 0; k < 5; k++ {
			c, err := s.CreateCollection(ctx, g, CollectionEdit{Name: fmt.Sprintf("Part %d.%d", t, k), Parent: top.ID})
			if err != nil {
				b.Fatal(err)
			}
			leaves = append(leaves, c.ID)
		}
		if t == 0 {
			bl.top, bl.leaf = top.ID, leaves[0]
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	rows := make([]newRow, 0, n)
	for i := 0; len(rows) < n; i++ {
		it := benchItem(r, i)
		rows = append(rows, newRow{rec: NewRecord{CSL: it, Collection: leaves[r.IntN(len(leaves))]}})
		// About 3% duplicates, each a kind the library must catch.
		if r.IntN(100) < 3 && len(rows) < n {
			d := it
			switch r.IntN(3) {
			case 0:
				d.DOI = "https://doi.org/" + strings.ToUpper(it.DOI)
			case 1:
				d.Title = strings.ToUpper(it.Title) + "."
			default:
				d.DOI, d.PMID = "", ""
			}
			rows = append(rows, newRow{rec: NewRecord{CSL: d, Collection: leaves[r.IntN(len(leaves))]}})
		}
	}
	err = s.tx(ctx, func(q *store.Queries) error {
		ids, err := s.insertMany(ctx, q, g.Library, uid, rows)
		if err != nil {
			return err
		}
		// A second collection for a third of the records.
		var extra []int64
		for i, id := range ids {
			if i%3 == 0 {
				extra = append(extra, id)
			}
		}
		return q.RefAddToCollection(ctx, store.RefAddToCollectionParams{CollectionID: leaves[1], Ids: extra, LibraryID: g.Library})
	})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE ref_items; ANALYZE ref_item_collections; ANALYZE ref_collections`); err != nil {
		b.Fatal(err)
	}
	return bl
}

// BenchmarkLibrary10k times what a person waits for in a library of
// 10,000 records: opening a collection (a folder switch), searching the
// library, and finding its duplicates.
func BenchmarkLibrary10k(b *testing.B) {
	bl := newBenchLib(b, 10000)
	ctx := context.Background()
	run := func(name string, fn func() (int, error)) {
		b.Run(name, func(b *testing.B) {
			n := 0
			for b.Loop() {
				got, err := fn()
				if err != nil {
					b.Fatal(err)
				}
				n = got
			}
			b.ReportMetric(float64(n), "rows")
		})
	}
	run("open-library", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{})
		return len(r), err
	})
	run("open-collection", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Collections: []int64{bl.leaf}})
		return len(r), err
	})
	run("search-library-broad", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Words: "rheumatic valve"})
		return len(r), err
	})
	run("search-library-narrow", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Words: "kawacd"})
		return len(r), err
	})
	run("search-collection-narrow", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Collections: []int64{bl.leaf}, Words: "kawacd"})
		return len(r), err
	})
	run("search-collection", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Collections: []int64{bl.leaf}, Words: "rheumatic valve"})
		return len(r), err
	})
	run("open-collection-deep", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Collections: []int64{bl.top}, Deep: true})
		return len(r), err
	})
	run("open-unfiled", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Unfiled: true})
		return len(r), err
	})
	run("search-chosen-collections", func() (int, error) {
		r, err := bl.s.List(ctx, bl.g, ListQuery{Collections: []int64{bl.top, bl.leaf + 7}, Deep: true, Words: "kawacd"})
		return len(r), err
	})
	run("duplicates-library", func() (int, error) {
		r, err := bl.s.Duplicates(ctx, bl.g, DuplicateQuery{})
		return len(r), err
	})
	run("duplicates-collection", func() (int, error) {
		r, err := bl.s.Duplicates(ctx, bl.g, DuplicateQuery{Collections: []int64{bl.top}, Deep: true})
		return len(r), err
	})
}
