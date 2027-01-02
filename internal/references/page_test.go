package references

import (
	"fmt"
	"slices"
	"testing"

	"hearth/internal/csl"
	"hearth/internal/db"
)

// The picker must give the same order, fields and count as List even
// when several records share a timestamp and one belongs to two folders.
func TestCitationPages(t *testing.T) {
	f := newFolderWorld(t)
	ctx, g := t.Context(), f.personal
	citation := csl.Item{Type: "article-journal", Title: "Valve repair in children", Author: []csl.Name{{Family: "Okello", Given: "Y"}}, Issued: csl.NewDate(2023, 1, 1), ContainerTitle: "Clinical trials", Abstract: "Echocardiography results", DOI: "10.1000/trial.7", PMID: "31194879"}
	a := f.add(t, citation, f.notes)
	f.add(t, csl.Item{Type: "book", Title: "Valve repair without surgery"}, f.ch1)
	f.add(t, csl.Item{Type: "book", Title: "Valve replacement"}, f.grant)
	f.add(t, csl.Item{Type: "book", Title: "Valve repair for adults"}, 0)
	f.add(t, csl.Item{Type: "book", Title: "A second unfiled report", Abstract: "Valve repair"}, 0)
	gone := f.add(t, csl.Item{Type: "book", Title: "Valve repair in the trash"}, f.notes)
	if err := f.s.Trash(ctx, g, []int64{gone.ID}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Apply(ctx, g, Batch{IDs: []int64{a.ID}, AddTo: f.thesis}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE ref_items SET created_at=now() WHERE library_id=$1", g.Library); err != nil {
		t.Fatal(err)
	}
	other, err := f.s.CreateCollection(ctx, f.teamLib, CollectionEdit{Name: "Other library"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []PageQuery{
		{}, {Collection: f.thesis}, {Collection: f.notes}, {Collection: other.ID}, {Collection: 999999}, {Unfiled: true},
		{Words: "  valve "}, {Words: "\"valve repair\"", Collection: f.thesis, Unfiled: true},
		{Words: "valve", Unfiled: true}, {Words: "valve", Quick: true, Unfiled: true},
		{Words: "echocardiography"}, {Words: "echocardiography", Quick: true}, {Words: "Okello", Quick: true},
		{Words: "2023", Quick: true}, {Words: "10.1000/TRIAL.7", Quick: true, Collection: f.thesis},
		{Words: "31194879", Quick: true}, {Words: "trial -adults"}, {Words: "  "}, {Words: "nomatch"},
	} {
		t.Run(fmt.Sprintf("%+v", p), func(t *testing.T) {
			lq := ListQuery{Unfiled: p.Unfiled, Words: p.Words, Quick: p.Quick}
			if p.Collection != 0 {
				lq.Collections = []int64{p.Collection}
				lq.Deep = true
			}
			rows, err := f.s.List(ctx, g, lq)
			if err != nil {
				t.Fatal(err)
			}
			want := make([]PageRow, len(rows))
			for i, r := range rows {
				want[i] = PageRow{ID: r.ID, Title: r.Title, Authors: r.Authors, Year: r.Year, Container: r.Container, DOI: r.DOI, PMID: r.PMID}
			}
			const limit = 2
			p.Limit = limit
			for off := 0; off < len(rows)+limit+1; off += limit {
				p.Offset = int32(off)
				before := db.QueryCount()
				page, err := f.s.Page(ctx, g, p)
				if err != nil {
					t.Fatal(err)
				}
				budget := 1
				if p.Collection != 0 {
					budget++
				}
				if n := db.QueryCount() - before; n > int64(budget) {
					t.Fatalf("offset %d: %d queries, maximum %d", off, n, budget)
				}
				part := want[min(off, len(rows)):min(off+limit, len(rows))]
				if page.Total != int64(len(rows)) || page.Items == nil || !slices.Equal(page.Items, part) {
					t.Fatalf("offset %d: got %+v, want %+v of %d", off, page, part, len(rows))
				}
			}
		})
	}
}

// Libraries stay in navigation order and counts belong to the direct
// collection. Neither adding libraries nor adding collections adds SQL.
func TestCitationTree(t *testing.T) {
	f := newFolderWorld(t)
	ctx := t.Context()
	f.add(t, csl.Item{Type: "book", Title: "In the notes"}, f.notes)
	gone := f.add(t, csl.Item{Type: "book", Title: "Replaced report"}, f.notes)
	if err := f.s.Trash(ctx, f.personal, []int64{gone.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateCollection(ctx, f.teamLib, CollectionEdit{Name: "Team"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []Actor{f.dan, f.mel, f.gus, f.carol} {
		before := db.QueryCount()
		tree, err := f.s.Tree(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if n := db.QueryCount() - before; n != 4 {
			t.Fatalf("%s tree: %d statements, want 4", a.Username, n)
		}
		libs, err := f.s.Libraries(ctx, a)
		if err != nil || len(libs) != len(tree) {
			t.Fatalf("%s libraries: %v, %v %v", a.Username, libs, tree, err)
		}
		for i, l := range libs {
			grant, err := f.s.Authorize(ctx, a, Target{Kind: OnLibrary, ID: l.ID}, NeedRead)
			if err != nil {
				t.Fatal(err)
			}
			groups, err := f.s.Collections(ctx, grant)
			if err != nil || l != tree[i].Library || tree[i].Collections == nil || !slices.Equal(groups, tree[i].Collections) {
				t.Fatalf("%s tree: %+v, want %+v and %+v: %v", a.Username, tree[i], l, groups, err)
			}
			for _, c := range groups {
				if c.ID == f.notes && (c.Parent != f.ch1 || c.Items != 1) || c.ID != f.notes && c.Items != 0 {
					t.Fatalf("wrong direct count or parent for %+v", c)
				}
			}
		}
	}
}

// A document can refer to the same record by id and by URI, including
// a citation written before that record was moved to the trash.
func TestCitationResolveMixed(t *testing.T) {
	f := newFolderWorld(t)
	ctx := t.Context()
	a := f.add(t, csl.Item{Type: "book", Title: "Current"}, 0)
	b := f.add(t, csl.Item{Type: "book", Title: "Old citation"}, 0)
	if err := f.s.Trash(ctx, f.personal, []int64{b.ID}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ids  []int64
		uris []string
		want map[string]int64
	}{
		{"ids", []int64{a.ID, a.ID}, nil, map[string]int64{fmt.Sprint(a.ID): a.ID}},
		{"uris", nil, []string{a.URI, a.URI, b.URI}, map[string]int64{a.URI: a.ID, b.URI: b.ID}},
		{"mixed", []int64{a.ID}, []string{a.URI, b.URI, a.URI + "/suffix", "https://other.invalid/" + a.Key}, map[string]int64{fmt.Sprint(a.ID): a.ID, a.URI: a.ID, b.URI: b.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := db.QueryCount()
			out, err := f.s.Resolve(ctx, f.dan, tc.ids, tc.uris)
			statements := int64(2)
			if tc.uris != nil {
				statements++ // the records others were merged into
			}
			if n := db.QueryCount() - before; n != statements {
				t.Fatalf("%d statements, want %d", n, statements)
			}
			if err != nil || len(out) != len(tc.want) {
				t.Fatalf("resolved %d: %v", len(out), err)
			}
			for key, id := range tc.want {
				if c := out[key]; c.ID != id || c.URI == "" || c.CSL.Title == "" {
					t.Fatalf("missing citation for %s", key)
				}
			}
			if hidden, err := f.s.Resolve(ctx, f.carol, tc.ids, tc.uris); err != nil || len(hidden) > 0 {
				t.Fatalf("another account saw %d records: %v", len(hidden), err)
			}
		})
	}
}
