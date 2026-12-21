package references

import (
	"testing"

	"hearth/internal/csl"
	"hearth/internal/db/store"
)

// A one-record addition must choose exactly what the full import index
// would, even when the first copy has a different title.
func TestReferenceDuplicateCandidates(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	paper := func(title, doi, pmid, author string, year int) csl.Item {
		it := csl.Item{Type: "article-journal", Title: title, DOI: doi, PMID: pmid}
		if author != "" {
			it.Author = []csl.Name{{Family: author}}
		}
		if year != 0 {
			it.Issued = csl.NewDate(year, 0, 0)
		}
		return it
	}
	const (
		title = "Echocardiographic screening for rheumatic heart disease in schoolchildren"
		near  = "Echocardiographic screning for rheumatic heart disease in schoolchildren"
		other = "Patterns of marine biodiversity across the Pacific Ocean"
		isbn  = "9780262033848"
	)
	records := []csl.Item{
		paper(title, "10.1234/one", "111", "Smith", 2021),
		paper(other, "10.1234/one", "222", "Kumar", 2018),
		paper(other, "10.1234/two", "333", "", 0),
		paper(title, "", "", "Okello", 2023),
		{Type: "chapter", ISBN: isbn, Title: "The central chapter"},
		{Type: "book", ISBN: isbn, Title: title},
		paper(other, "10.1234/mismatch", "444", "Lee", 2019),
		paper(title, "10.1234/trash", "555", "Jones", 2012),
	}
	rows := make([]newRow, len(records))
	for i, it := range records {
		rows[i].rec.CSL = it
	}
	rows[6].check.state = checkMismatch
	var ids []int64
	if err := w.s.tx(ctx, func(q *store.Queries) error {
		var err error
		ids, err = w.s.insertMany(ctx, q, w.personal.Library, w.dan.ID, rows)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.s.Trash(ctx, w.personal, []int64{ids[7]}); err != nil {
		t.Fatal(err)
	}
	team := paper("A paper only the team collected", "10.1234/team", "666", "Cole", 2022)
	if _, err := w.s.Create(ctx, w.dan, w.teamLib, NewRecord{CSL: team}); err != nil {
		t.Fatal(err)
	}
	full, err := dupIndexOf(ctx, w.s.q, w.personal.Library)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		what string
		it   csl.Item
		want int64
		why  string
	}{
		{"first DOI", paper(title, "10.1234/one", "", "", 0), ids[0], "doi"},
		{"PMID if the DOI names a different title", paper(other, "10.1234/one", "222", "", 0), ids[1], "pmid"},
		{"first DOI has another title", paper(other, "10.1234/one", "", "Ng", 2024), 0, ""},
		{"title without author or year", paper(other, "", "", "", 0), ids[2], "title"},
		{"different DOI", paper(other, "10.1234/new", "", "", 0), 0, ""},
		{"close title", paper(near, "10.1234/trial", "", "Okelo", 2023), ids[3], "title"},
		{"different year", paper(near, "", "", "Okelo", 2024), 0, ""},
		{"book ignores chapter ISBN", csl.Item{Type: "book", ISBN: isbn}, ids[5], "isbn"},
		{"chapter ignores ISBN", csl.Item{Type: "chapter", ISBN: isbn}, 0, ""},
		{"mismatch has no identifiers", paper(other, "10.1234/mismatch", "444", "Davis", 1983), 0, ""},
		{"mismatch keeps its title", paper(other, "", "", "Lee", 2019), ids[6], "title"},
		{"trash", records[7], 0, ""},
		{"another library", team, 0, ""},
	} {
		t.Run(tc.what, func(t *testing.T) {
			idx, err := addIndex(ctx, w.s.q, w.personal.Library, 1, tc.it)
			if err != nil {
				t.Fatal(err)
			}
			if len(idx.keys) >= len(full.keys) {
				t.Errorf("read all %d records for one addition", len(full.keys))
			}
			k := keysOf(tc.it)
			id, why, clash := idx.find(k)
			want, reason, conflict := full.find(k)
			if id != want || why != reason || clash != conflict || want != tc.want || reason != tc.why {
				t.Fatalf("candidate %d %q conflict %d, full %d %q conflict %d, want %d %q", id, why, clash, want, reason, conflict, tc.want, tc.why)
			}
		})
	}
}
