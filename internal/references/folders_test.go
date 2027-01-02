package references

import (
	"context"
	"slices"
	"strings"
	"testing"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
)

// Tests for collections as folders, duplicates and merging
// (docs/plans/references-folders.md).

func TestISBNs(t *testing.T) {
	cases := map[string][]string{
		"978-0-19-852663-6":                {"9780198526636"},
		"0198526636 (pbk.)":                {"9780198526636"},
		"0-19-852663-6; 978-0-19-852663-6": {"9780198526636"},
		"9780198526636 9781444334203":      {"9780198526636", "9781444334203"},
		"0 19 852663 6":                    {"9780198526636"},
		"080442957x":                       {"9780804429573"},
		"9780198526637":                    nil, // a wrong check digit
		"12345":                            nil,
		"ISSN 0028-4793":                   nil,
		"ISBN 978-1-4443-3420-3, eISBN 978-1-118-35617-3": {"9781444334203", "9781118356173"},
	}
	for in, want := range cases {
		if got := isbns(in); !slices.Equal(got, want) {
			t.Errorf("isbns(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSameTitle(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Screening for Rheumatic Heart Disease", "Screening for rheumatic heart disease: evaluation of a focused cardiac ultrasound approach", true},
		{"The performance of tests of publication bias", "Performance of tests of publication bias", true},
		{"Handheld echocardiographic screening for rheumatic heart disease by non-experts", "Fragile X full mutation expansions are inhibited by one or more AGG interruptions", false},
		{"Short", "Something else entirely", true},
	} {
		if got := sameTitle(foldKey(c.a), foldKey(c.b)); got != c.want {
			t.Errorf("sameTitle(%q, %q) = %v (dice %.2f)", c.a, c.b, got, dice(foldKey(c.a), foldKey(c.b)))
		}
	}
}

func TestTitleMarkup(t *testing.T) {
	a := derive(csl.Item{Title: "<i>Staphylococcus aureus</i> bacteraemia in children"}, nil, nil)
	b := derive(csl.Item{Title: "Staphylococcus aureus bacteraemia in children."}, nil, nil)
	if a.TitleKey != b.TitleKey {
		t.Fatalf("markup kept in the key: %q %q", a.TitleKey, b.TitleKey)
	}
	// A real "<" is text, not markup.
	if k := foldKey(stripMarkup("p < 0.05 in children > 5 years")); !strings.Contains(k, "005inchildren5") {
		t.Fatalf("text taken for markup: %q", k)
	}
}

// Numbers in an otherwise close title can distinguish different papers.
// The same rule protects imports, duplicate review and DOI lookup by title.
func TestNumberedTitles(t *testing.T) {
	const stem = "Long-term outcomes following intervention in children "
	key := func(title string) dupKeys {
		return dupKeys{Title: foldKey(title), Author: "okello", Year: 2020}
	}
	for _, tc := range []struct {
		a, b  string
		match bool
	}{
		{"part 1", "part 2", false},
		{"part 1", "part 10", false},
		{"part 1", "part", false},
		{"part ١", "part ٢", false},
		{"age 1 with 23 cases", "age 12 with 3 cases", false},
		{"at 6 and 12 months", "at 6 and 18 months", false},
		{"at 6 and 12 months", "at 6 and 12 monts", true},
	} {
		a, b := key(stem+tc.a), key(stem+tc.b)
		if alike(a, b) != tc.match || alike(b, a) != tc.match {
			t.Errorf("title comparison %q and %q, want %v", tc.a, tc.b, tc.match)
		}
		works := []ncbi.Work{{DOI: "10.1000/followup", Title: stem + tc.b, Year: 2020, Authors: []string{"E. Okello"}}}
		if doi := foundBy(a, works); (doi != "") != tc.match {
			t.Errorf("title lookup %q and %q returned %q", tc.a, tc.b, doi)
		}
	}
}

func TestImportNumberedStudies(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	const first = "Study number 500 of something in children 6735"
	const second = "Study number 570 of something in children 673"
	entry := func(title string) string {
		return "TY  - JOUR\nAU  - Okello, E\nTI  - " + title + "\nPY  - 2020\nER  - \n\n"
	}
	ris := []byte(entry(first) + entry(second) + entry(first+"."))
	imp, err := w.s.ImportFile(ctx, w.dan, w.personal, "studies.ris", ris, ImportOptions{})
	if err != nil || imp.Added != 2 || len(imp.IDs) != 2 || imp.Duplicates != 1 || len(imp.Existing) != 1 || imp.Existing[0].ID != imp.IDs[0] {
		t.Fatalf("import of two studies and one repeat: %+v %v", imp, err)
	}
	if groups, err := w.s.Duplicates(ctx, w.personal, DuplicateQuery{}); err != nil || len(groups) != 0 {
		t.Fatalf("distinct studies grouped together: %+v %v", groups, err)
	}
	repeat, err := w.s.ImportFile(ctx, w.dan, w.personal, "again.ris", []byte(entry(second)), ImportOptions{})
	if err != nil || repeat.Added != 0 || len(repeat.Existing) != 1 || repeat.Existing[0].ID != imp.IDs[1] {
		t.Fatalf("repeat of second study matched the wrong record: %+v %v", repeat, err)
	}
}

func TestDuplicateRules(t *testing.T) {
	k := func(title string, year int, author, doi, pmid string) dupKeys {
		return dupKeys{Title: foldKey(title), Year: year, Author: author, DOI: doi, PMID: pmid}
	}
	long := "Echocardiographic screening for rheumatic heart disease in schoolchildren"
	x := newDupIndex()
	x.add(1, k(long, 2021, "okello", "10.1/a", ""))
	x.add(2, dupKeys{ISBN: []string{"9780198526636"}, Book: true})
	x.add(3, dupKeys{ISBN: []string{"9781444334203"}, Book: false}) // a chapter
	if id, why, _ := x.find(k(long, 2021, "okello", "", "")); id != 1 || why != "title" {
		t.Fatalf("title: %d %s", id, why)
	}
	if id, _, _ := x.find(k(long, 2021, "okello", "10.1/b", "")); id != 0 {
		t.Fatal("a title matched across different DOIs")
	}
	if id, why, _ := x.find(dupKeys{ISBN: []string{"9780198526636"}, Book: true}); id != 2 || why != "isbn" {
		t.Fatalf("isbn: %d %s", id, why)
	}
	if id, _, _ := x.find(dupKeys{ISBN: []string{"9781444334203"}, Book: true}); id != 0 {
		t.Fatal("a book matched a chapter's ISBN")
	}
	if id, _, _ := x.find(dupKeys{ISBN: []string{"9780198526636"}}); id != 0 {
		t.Fatal("a chapter matched its book")
	}
	// An identifier names a paper only with a title that agrees: a file's
	// wrong DOI never files the library's other paper in its place.
	if id, why, _ := x.find(k("Echocardiographic screening for rheumatic heart disease in school children.", 2021, "okello", "10.1/a", "")); id != 1 || why != "doi" {
		t.Fatalf("doi with the same title: %d %s", id, why)
	}
	if id, why, _ := x.find(k("Echocardiographic screening for rheumatic heart disease", 2021, "okello", "10.1/a", "")); id != 1 || why != "doi" {
		t.Fatalf("doi with the subtitle left out: %d %s", id, why)
	}
	fx := k("Fragile X full mutation expansions are inhibited by one or more AGG interruptions in premutation carriers", 2015, "nolin", "10.1/a", "")
	if id, _, clash := x.find(fx); id != 0 || clash != 1 {
		t.Fatalf("a wrong DOI matched another paper: id %d clash %d", id, clash)
	}
	x.add(-1, fx)
	if id, why, _ := x.find(k(long, 2021, "okello", "10.1/a", "")); id != 1 || why != "doi" {
		t.Fatalf("the paper added with a wrong DOI took it from the right one: %d %s", id, why)
	}
	// Possible: a year apart, or no authors on one side; never short.
	if !possibly(k(long, 2021, "okello", "", ""), k(long, 2022, "okello", "", "")) {
		t.Fatal("online first and print")
	}
	if !possibly(k(long, 2021, "", "", ""), k(long, 2021, "okello", "", "")) {
		t.Fatal("one copy without authors")
	}
	if possibly(k(long, 2021, "okello", "", ""), k(long, 2023, "okello", "", "")) ||
		possibly(k("Short title here", 2021, "a", "", ""), k("Short title here", 2022, "a", "", "")) ||
		possibly(k(long, 2021, "okello", "10.1/a", ""), k(long, 2022, "okello", "10.1/b", "")) {
		t.Fatal("a possible match too loose")
	}
}

// folderWorld is a library with a tree of collections:
// Thesis > Chapter 1 > Notes, and Grant.
type folderWorld struct {
	*world
	thesis, ch1, notes, grant int64
}

func newFolderWorld(t *testing.T) *folderWorld {
	w := newWorld(t)
	ctx := context.Background()
	mk := func(name string, parent int64) int64 {
		c, err := w.s.CreateCollection(ctx, w.personal, CollectionEdit{Name: name, Parent: parent})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	f := &folderWorld{world: w}
	f.thesis = mk("Thesis", 0)
	f.ch1 = mk("Chapter 1", f.thesis)
	f.notes = mk("Notes", f.ch1)
	f.grant = mk("Grant", 0)
	return f
}

func (f *folderWorld) add(t *testing.T, it csl.Item, coll int64) Record {
	t.Helper()
	r, err := f.s.Create(context.Background(), f.dan, f.personal, NewRecord{CSL: it, Collection: coll})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func ids(rows []Row) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	slices.Sort(out)
	return out
}

func TestListShapes(t *testing.T) {
	f := newFolderWorld(t)
	ctx := context.Background()
	g := f.personal
	art := func(title string) csl.Item { return csl.Item{Type: "article-journal", Title: title} }
	a := f.add(t, art("Valve repair in children with rheumatic disease"), f.thesis)
	b := f.add(t, art("Valve replacement outcomes in adults"), f.ch1)
	c := f.add(t, art("Handheld echo screening notes"), f.notes)
	d := f.add(t, art("Grant budget for screening"), f.grant)
	e := f.add(t, art("Unfiled paper on valve surgery"), 0)
	cases := []struct {
		name string
		lq   ListQuery
		want []int64
	}{
		{"library", ListQuery{}, []int64{a.ID, b.ID, c.ID, d.ID, e.ID}},
		{"one collection", ListQuery{Collections: []int64{f.thesis}}, []int64{a.ID}},
		{"deep", ListQuery{Collections: []int64{f.thesis}, Deep: true}, []int64{a.ID, b.ID, c.ID}},
		{"chosen", ListQuery{Collections: []int64{f.ch1, f.grant}}, []int64{b.ID, d.ID}},
		{"chosen deep", ListQuery{Collections: []int64{f.ch1, f.grant}, Deep: true}, []int64{b.ID, c.ID, d.ID}},
		{"unfiled", ListQuery{Unfiled: true}, []int64{e.ID}},
		{"words", ListQuery{Words: "valve"}, []int64{a.ID, b.ID, e.ID}},
		{"words in deep", ListQuery{Collections: []int64{f.thesis}, Deep: true, Words: "valve"}, []int64{a.ID, b.ID}},
		{"words in chosen", ListQuery{Collections: []int64{f.notes, f.grant}, Words: "screening"}, []int64{c.ID, d.ID}},
		{"words unfiled", ListQuery{Unfiled: true, Words: "valve"}, []int64{e.ID}},
		{"another library's collection", ListQuery{Collections: []int64{999999}}, []int64{}},
	}
	for _, c := range cases {
		rows, err := f.s.List(ctx, g, c.lq)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := ids(rows); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// A record in two collections of one scope is listed once.
	if err := f.s.Apply(ctx, g, Batch{IDs: []int64{a.ID}, AddTo: f.notes}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := f.s.List(ctx, g, ListQuery{Collections: []int64{f.thesis}, Deep: true}); len(rows) != 3 {
		t.Fatalf("listed twice: %v", ids(rows))
	}
	// A team library's collection never scopes dan's own list.
	tc, err := f.s.CreateCollection(ctx, f.teamLib, CollectionEdit{Name: "Team"})
	if err != nil {
		t.Fatal(err)
	}
	if rows, _ := f.s.List(ctx, g, ListQuery{Collections: []int64{tc.ID}, Deep: true}); len(rows) != 0 {
		t.Fatal("another library's collection listed records")
	}
}

func TestDuplicatesScopeAndDistinct(t *testing.T) {
	f := newFolderWorld(t)
	ctx := context.Background()
	g := f.personal
	title := "Penicillin prophylaxis for latent rheumatic heart disease"
	it := csl.Item{Type: "article-journal", Title: title, Author: []csl.Name{{Family: "Beaton", Given: "Andrea"}}, Issued: csl.NewDate(2022, 0, 0)}
	a := f.add(t, it, f.ch1)
	b := f.add(t, it, f.notes)
	other := it
	other.Title = "Another paper entirely, about valve surgery outcomes"
	c := f.add(t, other, f.grant)
	d := f.add(t, other, 0)
	// Online first: a year apart, possible only.
	late := it
	late.Issued = csl.NewDate(2023, 0, 0)
	e := f.add(t, late, 0)
	// The same title with different DOIs: two papers.
	r1, r2 := it, it
	r1.Title, r1.DOI = "A reply to the letter about prophylaxis trials", "10.1/r1"
	r2.Title, r2.DOI = r1.Title, "10.1/r2"
	f.add(t, r1, 0)
	f.add(t, r2, 0)

	all, err := f.s.Duplicates(ctx, g, DuplicateQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || !slices.Equal(all[0].IDs, []int64{a.ID, b.ID}) || !slices.Equal(all[1].IDs, []int64{c.ID, d.ID}) ||
		!all[2].Possible || !slices.Equal(all[2].IDs, []int64{a.ID, b.ID, e.ID}) || len(all[0].Items) != 2 || all[0].Items[0].Title != title {
		t.Fatalf("groups %+v", all)
	}
	// In Thesis (deep) only the first group has two records.
	in, err := f.s.Duplicates(ctx, g, DuplicateQuery{Collections: []int64{f.thesis}, Deep: true})
	if err != nil || len(in) != 2 || !slices.Equal(in[0].IDs, []int64{a.ID, b.ID}) || !in[1].Possible {
		t.Fatalf("in Thesis %+v %v", in, err)
	}
	if in, _ := f.s.Duplicates(ctx, g, DuplicateQuery{Collections: []int64{f.thesis}}); len(in) != 0 {
		t.Fatalf("Thesis alone has none of them: %+v", in)
	}
	// Not duplicates: the group goes, and comes back on undo.
	if err := f.s.MarkDistinct(ctx, g, []int64{c.ID, d.ID}, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.Duplicates(ctx, g, DuplicateQuery{}); len(got) != 2 {
		t.Fatalf("after Not duplicates %+v", got)
	}
	if err := f.s.MarkDistinct(ctx, g, []int64{c.ID, d.ID}, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.Duplicates(ctx, g, DuplicateQuery{}); len(got) != 3 {
		t.Fatalf("after undo %+v", got)
	}
}

func TestMerge(t *testing.T) {
	f := newFolderWorld(t)
	ctx := context.Background()
	g := f.personal
	// PubMed's record: initials, the journal's abbreviation, a PMID.
	pm := csl.Item{Type: "article-journal", Title: "Secondary antibiotic prophylaxis for latent rheumatic heart disease",
		Author: []csl.Name{{Family: "Beaton", Given: "A"}, {Family: "Okello", Given: "E"}}, ContainerTitle: "N Engl J Med",
		Issued: csl.NewDate(2022, 1, 0), PMID: "34767324", Volume: "386", Page: "230-240"}
	// Crossref's: full names, the full title, the day, a DOI, an abstract.
	cr := csl.Item{Type: "article-journal", Title: "Secondary Antibiotic Prophylaxis for Latent Rheumatic Heart Disease",
		Author:         []csl.Name{{Family: "Beaton", Given: "Andrea"}, {Family: "Okello", Given: "Emmy"}, {Family: "Sable", Given: "Craig"}},
		ContainerTitle: "New England Journal of Medicine", Issued: csl.NewDate(2022, 1, 20), DOI: "10.1056/NEJMoa2102074",
		Abstract: "Latent rheumatic heart disease is common.", Volume: "386"}
	a := f.add(t, pm, f.ch1)
	b := f.add(t, cr, f.grant)
	if _, err := f.s.AddNote(ctx, f.dan, g, b.ID, 0, "Read for chapter 2"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Apply(ctx, g, Batch{IDs: []int64{a.ID}, AddTags: []string{"rhd"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Apply(ctx, g, Batch{IDs: []int64{b.ID}, AddTags: []string{"prophylaxis"}}); err != nil {
		t.Fatal(err)
	}
	plan, err := f.s.PlanMerge(ctx, f.dan, g, []int64{a.ID, b.ID}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Crossref's record is the fuller one; the picks are the best values.
	if plan.Keep != b.ID {
		t.Fatalf("keep %d, want %d", plan.Keep, b.ID)
	}
	picks := map[string]int64{}
	for _, fl := range plan.Fields {
		picks[fl.Field] = fl.Pick
	}
	if picks["author"] != b.ID || picks["issued"] != b.ID || picks["container-title"] != b.ID {
		t.Fatalf("picks %v", picks)
	}
	if _, ok := picks["title"]; ok {
		t.Fatal("a title in another case was a choice")
	}
	if !slices.Contains(plan.Filled, "PMID") || !slices.Contains(plan.Filled, "page") {
		t.Fatalf("filled %v", plan.Filled)
	}
	// Keep the PubMed record, but take Crossref's authors.
	merged, err := f.s.Merge(ctx, f.dan, g, MergeRequest{IDs: []int64{a.ID, b.ID}, Keep: a.ID, Picks: map[string]int64{"author": b.ID, "container-title": a.ID}})
	if err != nil {
		t.Fatal(err)
	}
	c := merged.CSL
	if merged.ID != a.ID || len(c.Author) != 3 || c.Author[0].Given != "Andrea" || c.ContainerTitle != "N Engl J Med" ||
		c.DOI != "10.1056/NEJMoa2102074" || c.PMID != "34767324" || c.Page != "230-240" || c.Abstract == "" || c.ID != a.Key {
		t.Fatalf("merged %+v", c)
	}
	if !slices.Equal(merged.Tags, []string{"rhd", "prophylaxis"}) || len(merged.Notes) != 1 ||
		!slices.Contains(merged.Collections, f.ch1) || !slices.Contains(merged.Collections, f.grant) {
		t.Fatalf("merged tags %v notes %d collections %v", merged.Tags, len(merged.Notes), merged.Collections)
	}
	// The other is in the trash, whole.
	other, err := f.s.Get(ctx, f.dan, g, b.ID)
	if err != nil || !other.Trashed || len(other.Notes) != 1 {
		t.Fatalf("the copy %+v %v", other, err)
	}
	// Its note feeds the kept record's search.
	if rows, _ := f.s.List(ctx, g, ListQuery{Words: "chapter"}); len(rows) != 1 || rows[0].ID != a.ID {
		t.Fatalf("search after merge %v", rows)
	}
	// A citation of the merged copy finds the kept record at once, the copy
	// itself only when it is taken out of the trash again, and the kept
	// record after the trash is emptied.
	if got, err := f.s.Resolve(ctx, f.dan, nil, []string{other.URI}); err != nil || got[other.URI].ID != a.ID {
		t.Fatalf("resolve the merged URI, its copy in the trash: %+v %v", got, err)
	}
	if err := f.s.Restore(ctx, g, []int64{b.ID}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.Resolve(ctx, f.dan, nil, []string{other.URI}); err != nil || got[other.URI].ID != b.ID {
		t.Fatalf("resolve the restored copy: %+v %v", got, err)
	}
	if err := f.s.Trash(ctx, g, []int64{b.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EmptyTrash(ctx, g); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.Resolve(ctx, f.dan, nil, []string{other.URI})
	if err != nil || got[other.URI].ID != a.ID {
		t.Fatalf("resolve the merged URI %+v %v", got, err)
	}
	if other2, _ := f.s.Resolve(ctx, f.carol, nil, []string{other.URI}); len(other2) != 0 {
		t.Fatal("carol resolved dan's merged record")
	}
	// A later merge carries the alias on.
	c3 := f.add(t, cr, 0)
	if _, err := f.s.Merge(ctx, f.dan, g, MergeRequest{IDs: []int64{a.ID, c3.ID}, Keep: c3.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.Resolve(ctx, f.dan, nil, []string{other.URI}); got[other.URI].ID != c3.ID {
		t.Fatalf("the alias did not move on: %+v", got)
	}
	// Records that agree on everything: empty lists, never null.
	same1, same2 := f.add(t, pm, 0), f.add(t, pm, 0)
	if p, err := f.s.PlanMerge(ctx, f.dan, g, []int64{same1.ID, same2.ID}, 0); err != nil || p.Fields == nil || p.Filled == nil {
		t.Fatalf("plan of equal records %+v %v", p, err)
	}
	// Refusals: a pick that is no record's, a record of another library.
	d := f.add(t, pm, 0)
	if _, err := f.s.Merge(ctx, f.dan, g, MergeRequest{IDs: []int64{c3.ID, d.ID}, Keep: c3.ID, Picks: map[string]int64{"author": 42}}); err == nil {
		t.Fatal("a pick from outside the merge was taken")
	}
	team, _ := f.s.Create(ctx, f.dan, f.teamLib, NewRecord{CSL: pm})
	if _, err := f.s.Merge(ctx, f.dan, g, MergeRequest{IDs: []int64{c3.ID, team.ID}, Keep: c3.ID}); err == nil {
		t.Fatal("a record of another library was merged")
	}
}

func TestImportIntoCollection(t *testing.T) {
	f := newFolderWorld(t)
	ctx := context.Background()
	g := f.personal
	have := f.add(t, csl.Item{Type: "article-journal", Title: "Rheumatic heart disease in Uganda", DOI: "10.1/rhd"}, 0)
	ris := "TY  - JOUR\nTI  - Rheumatic heart disease in Uganda\nDO  - 10.1/RHD\nER  - \n\n" +
		"TY  - JOUR\nTI  - A new paper on screening programmes\nAU  - Okello, Emmy\nPY  - 2020\nER  - \n\n" +
		"TY  - JOUR\nTI  - A new paper on screening programmes\nAU  - Okello, Emmy\nPY  - 2020\nER  - \n"
	res, err := f.s.ImportFile(ctx, f.dan, g, "refs.ris", []byte(ris), ImportOptions{Collection: f.ch1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Duplicates != 2 || res.Linked != 2 || len(res.Existing) != 2 ||
		res.Existing[0].ID != have.ID || res.Existing[0].Reason != "doi" || res.Existing[1].ID != res.IDs[0] || res.Existing[1].Reason != "title" {
		t.Fatalf("import %+v", res)
	}
	// The folder is complete: the existing record joined it.
	if rows, _ := f.s.List(ctx, g, ListQuery{Collections: []int64{f.ch1}}); !slices.Equal(ids(rows), []int64{have.ID, res.IDs[0]}) {
		t.Fatalf("in Chapter 1: %v", ids(rows))
	}
	// A record whose DOI is another paper's (a wrong DOI in the file) is
	// added as its own record, named in the problems; the library's paper
	// is not filed in its place.
	wrong := "TY  - JOUR\nTI  - Handheld echocardiographic screening for rheumatic heart disease by non-experts\nDO  - 10.1/rhd\nER  - \n"
	w, err := f.s.ImportFile(ctx, f.dan, g, "wrong.ris", []byte(wrong), ImportOptions{Collection: f.notes})
	if err != nil || w.Added != 1 || w.Duplicates != 0 || len(w.Problems) != 1 || !strings.Contains(w.Problems[0], "another paper's") {
		t.Fatalf("a wrong DOI: %+v %v", w, err)
	}
	if rows, _ := f.s.List(ctx, g, ListQuery{Collections: []int64{f.notes}}); slices.Contains(ids(rows), have.ID) {
		t.Fatal("the paper the wrong DOI names was filed in the collection")
	}
	// As copies: everything goes in, to merge later.
	cp, err := f.s.ImportFile(ctx, f.dan, g, "refs.ris", []byte(ris), ImportOptions{Collection: f.grant, Copies: true})
	if err != nil || cp.Added != 3 || cp.Duplicates != 0 {
		t.Fatalf("copies %+v %v", cp, err)
	}
	if groups, _ := f.s.Duplicates(ctx, g, DuplicateQuery{Collections: []int64{f.grant}}); len(groups) != 1 {
		t.Fatalf("the copies' duplicate group in Grant: %+v", groups)
	}
	// Into another library's collection: refused.
	tc, _ := f.s.CreateCollection(ctx, f.teamLib, CollectionEdit{Name: "Team"})
	if _, err := f.s.ImportFile(ctx, f.dan, g, "refs.ris", []byte(ris), ImportOptions{Collection: tc.ID}); err == nil {
		t.Fatal("imported into another library's collection")
	}
	if _, err := f.s.AddFromPubMed(ctx, f.dan, g, []string{"31194879"}, tc.ID); err == nil {
		t.Fatal("PubMed added into another library's collection")
	}
	// Pasted identifiers and PubMed's Add put existing records into the
	// collection too.
	first, err := f.s.ImportIDs(ctx, f.dan, g, "31194879", 0)
	if err != nil || first.Added != 1 {
		t.Fatalf("paste %+v %v", first, err)
	}
	again, err := f.s.ImportIDs(ctx, f.dan, g, "31194879", f.notes)
	if err != nil || again.Linked != 1 || again.Existing[0].ID != first.IDs[0] {
		t.Fatalf("paste into Notes %+v %v", again, err)
	}
	if _, err := f.s.AddFromPubMed(ctx, f.dan, g, []string{"31194879"}, f.grant); err != nil {
		t.Fatal(err)
	}
	rec, _ := f.s.Get(ctx, f.dan, g, first.IDs[0])
	if !slices.Contains(rec.Collections, f.notes) || !slices.Contains(rec.Collections, f.grant) {
		t.Fatalf("collections %v", rec.Collections)
	}
}

func TestPubMedAbstracts(t *testing.T) {
	w := newWorld(t)
	got, err := w.s.PubMedAbstracts(context.Background(), w.dan, []string{"31194879"})
	if err != nil || len(got["31194879"]) < 100 {
		t.Fatalf("abstracts %v %v", got, err)
	}
	if _, err := w.s.PubMedAbstracts(context.Background(), w.dan, make([]string, 101)); err == nil {
		t.Fatal("101 abstracts asked for at once")
	}
}

func TestPubMedSpellingOnlyWhenFew(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	spelled := func() int {
		n := 0
		for _, c := range w.calls {
			if strings.Contains(c, "/espell.fcgi") {
				n++
			}
		}
		return n
	}
	// Plenty found: no spelling request.
	r, err := w.s.PubMed(ctx, w.dan, ncbi.Query{Terms: "asthma"})
	if err != nil || r.Suggestion != "" || spelled() != 0 {
		t.Fatalf("a full search asked for a spelling: %+v %v", r.Suggestion, err)
	}
	// Correcting PubMed field tags as words loses the query syntax.
	r, err = w.s.PubMed(ctx, w.dan, ncbi.Query{Terms: "rheumatik[ti] AND 2020[dp]"})
	if err != nil || r.Total != 0 || r.Suggestion != "" || spelled() != 0 {
		t.Fatalf("field search %+v %v, spell requests %d", r, err, spelled())
	}
	// Nothing found: PubMed's spelling is offered.
	r, err = w.s.PubMed(ctx, w.dan, ncbi.Query{Terms: "rheumatik hart desease childen"})
	if err != nil || r.Total != 0 || r.Suggestion != "rheumatic heart disease children" || spelled() != 1 {
		t.Fatalf("empty search %+v %v", r, err)
	}
	// A later page never asks.
	if _, err := w.s.PubMed(ctx, w.dan, ncbi.Query{Terms: "rheumatik hart", Offset: 20}); err != nil || spelled() != 1 {
		t.Fatalf("a later page asked for a spelling: %v", err)
	}
}

// TestQuickSearch: Title, Creator, Year finds words in titles, people
// and years, not in journals or abstracts; every field finds both.
func TestQuickSearch(t *testing.T) {
	f := newFolderWorld(t)
	ctx := context.Background()
	g := f.personal
	byTitle := f.add(t, csl.Item{Type: "article-journal", Title: "Handheld echocardiography in schools", Issued: &csl.Date{DateParts: [][]any{{2024}}},
		Author: []csl.Name{{Family: "Okello", Given: "Emmy"}}}, f.grant)
	byJournal := f.add(t, csl.Item{Type: "article-journal", Title: "Screening by nurses", ContainerTitle: "Echocardiography",
		Abstract: "Handheld devices", Issued: &csl.Date{DateParts: [][]any{{2015}}}, Author: []csl.Name{{Family: "Nolin", Given: "Sarah"}}}, f.grant)
	for _, c := range []struct {
		words string
		quick bool
		want  []int64
	}{
		{"echocardiography", true, []int64{byTitle.ID}},
		{"echocardiography", false, []int64{byTitle.ID, byJournal.ID}},
		{"nolin 2015", true, []int64{byJournal.ID}},
		{"okello 2015", true, nil},
	} {
		rows, err := f.s.List(ctx, g, ListQuery{Collections: []int64{f.grant}, Words: c.words, Quick: c.quick})
		if err != nil || !slices.Equal(ids(rows), c.want) {
			t.Errorf("%q quick %v: %v %v, want %v", c.words, c.quick, ids(rows), err, c.want)
		}
		found, _, _, err := f.s.SearchPage(ctx, f.dan, c.words, c.quick, 10, 0)
		var got []int64
		for _, x := range found {
			got = append(got, x.ID)
		}
		slices.Sort(got)
		want := slices.Clone(c.want)
		slices.Sort(want)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("search %q quick %v: %v %v, want %v", c.words, c.quick, got, err, want)
		}
	}
}
