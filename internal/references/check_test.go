package references

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
	"hearth/internal/preprints"
)

// The checks' tests answer from internal/ncbi's recorded fixtures:
// Crossref's record of the BNT162b2 trial (10.1056/NEJMoa2034577),
// DataCite's of a Queen's University thesis (10.83197/11742), OpenAlex's
// title search for the trial (five works, among them the letter about
// it with the same title), and arXiv's paper as preprints reads it.

// fakeArxiv knows one paper.
type fakeArxiv struct{}

func (fakeArxiv) ArxivPaper(_ context.Context, id string) (preprints.Paper, error) {
	if strings.TrimSuffix(id, "v7") != "1706.03762" {
		return preprints.Paper{}, preprints.ErrNotFound
	}
	return preprints.Paper{ID: "1706.03762v7", Source: "arXiv", Title: "Attention Is All You Need", Year: 2017,
		Authors: []string{"Ashish Vaswani", "Noam Shazeer"}, URL: "https://arxiv.org/abs/1706.03762v7"}, nil
}

// checkWorld is a world with checks on, the DataCite and OpenAlex
// fixtures, and Crossref down while down is set.
type checkWorld struct {
	*world
	down bool
}

func newCheckWorld(t *testing.T) *checkWorld {
	w := &checkWorld{world: newWorld(t)}
	w.s.arxiv = fakeArxiv{}
	w.hook = func(rw http.ResponseWriter, r *http.Request) bool {
		file := ""
		switch p := r.URL.Path; {
		case strings.HasPrefix(p, "/works/") && w.down:
			rw.WriteHeader(http.StatusBadGateway)
			return true
		case strings.HasPrefix(p, "/dois/") && strings.HasSuffix(p, "10.83197/11742"):
			file = "datacite-csl.json"
		case p == "/works":
			file = "openalex-empty.json"
			if strings.Contains(r.URL.Query().Get("filter"), "BNT162b2") {
				file = "openalex-title.json"
			}
		default:
			return false
		}
		b, err := os.ReadFile("../ncbi/testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		_, _ = rw.Write(b)
		return true
	}
	return w
}

const (
	trialDOI   = "10.1056/nejmoa2034577"
	trialTitle = "Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine"
	thesisDOI  = "10.83197/11742"
)

// TestImportChecksEachRecordAtItsSource: a correct DOI stores the
// registry's record (Crossref's or DataCite's); a wrong one keeps the
// record as it came, flagged, as a record of its own; a record without
// an identifier gets the one DOI OpenAlex has for its title and is then
// that paper; a second copy of a paper is filed, not added; a thesis
// with no identifier and its title misspelt is matched by title, year
// and author; and a source that is down leaves the record unverified,
// said so, for the background pass.
func TestImportChecksEachRecordAtItsSource(t *testing.T) {
	w := newCheckWorld(t)
	ctx := context.Background()
	coll, err := w.s.CreateCollection(ctx, w.personal, CollectionEdit{Name: "Vaccines"})
	if err != nil {
		t.Fatal(err)
	}
	ris := strings.Join([]string{
		// 1: the right DOI, the title as a person typed it.
		"TY  - JOUR\nTI  - Safety and efficacy of the BNT162b2 mRNA covid-19 vaccine.\nDO  - 10.1056/NEJMoa2034577\nAB  - Phase 3\nER  - ",
		// 2: the trial's DOI on another paper.
		"TY  - JOUR\nTI  - Fragile X syndrome in girls: a cohort study\nAU  - Nolin, S\nPY  - 2015\nDO  - 10.1056/NEJMoa2034577\nER  - ",
		// 3: the thesis by its DataCite DOI.
		"TY  - THES\nTI  - Computational methods for identifying hypertrophic cardiomyopathy using 12-lead ECG\nDO  - 10.83197/11742\nER  - ",
		// 4: the trial again, without its DOI: OpenAlex has one work of
		// this title by Polack in 2020 (and a letter with the same title
		// by others in 2021).
		"TY  - JOUR\nTI  - Safety and efficacy of the BNT162b2 mRNA Covid-19 vaccine\nAU  - Polack, Fernando P\nPY  - 2020\nER  - ",
		// 5: a report with no identifier OpenAlex knows nothing of.
		"TY  - RPRT\nTI  - Rheumatic heart disease register of the northern region 2019\nAU  - Okello, Emmy\nPY  - 2020\nER  - ",
	}, "\n\n") + "\n"
	res, err := w.s.ImportFile(ctx, w.dan, w.personal, "refs.ris", []byte(ris), ImportOptions{Collection: coll.ID})
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 4 || res.Duplicates != 1 || res.Existing[0].Reason != "doi" || res.Existing[0].ID != res.IDs[0] || res.Unchecked != 0 {
		t.Fatalf("import %+v", res)
	}
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "record 2") || !strings.Contains(res.Problems[0], "identifier doesn't match title") ||
		!strings.Contains(res.Problems[0], trialTitle) {
		t.Fatalf("problems %q", res.Problems)
	}
	// Both titles need their own verdict, but one official record decides them.
	asked := 0
	w.callsMu.Lock()
	for _, path := range w.calls {
		if strings.HasPrefix(strings.ToLower(path), "/works/"+trialDOI+"/") {
			asked++
		}
	}
	w.callsMu.Unlock()
	if asked != 1 {
		t.Errorf("asked Crossref %d times about the same DOI", asked)
	}
	if len(res.Recent) != res.Added || res.Recent[0].ID != res.IDs[0] || res.Recent[0].Title != trialTitle {
		t.Errorf("recent records did not use the official title: %+v", res.Recent)
	}
	get := func(id int64) Record {
		t.Helper()
		r, err := w.s.Get(ctx, w.dan, w.personal, id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	trial := get(res.IDs[0])
	if trial.Check.State != checkVerified || trial.Check.Source != "Crossref" || trial.CSL.Type != "article-journal" || trial.Check.Checked == nil || trial.CSL.Title != trialTitle ||
		len(trial.CSL.Author) == 0 || trial.CSL.Author[0].Family != "Polack" || trial.CSL.Abstract != "Phase 3" {
		t.Fatalf("the trial %+v", trial)
	}
	if wrong := get(res.IDs[1]); wrong.Check.State != checkMismatch || wrong.CSL.Title != "Fragile X syndrome in girls: a cohort study" {
		t.Fatalf("the wrong DOI %+v", wrong)
	}
	if thesis := get(res.IDs[2]); thesis.Check.Source != "DataCite" || thesis.CSL.Type != "thesis" || thesis.CSL.Author[0].Family != "Rahman" {
		t.Fatalf("the thesis %+v", thesis)
	}
	if report := get(res.IDs[3]); report.Check.State != checkNoID || report.Check.Source != "OpenAlex" {
		t.Fatalf("the report %+v", report)
	}
	// The wrong DOI is no key: the paper and the record carrying its DOI
	// are not one group.
	groups, err := w.s.Duplicates(ctx, w.personal, DuplicateQuery{})
	if err != nil || len(groups) != 0 {
		t.Fatalf("groups %+v %v", groups, err)
	}

	// Again, with the thesis's title misspelt, no DOI and its author's
	// name with a slip: the same paper by title, year and author.
	again := "TY  - THES\nTI  - Computational methods for identifing hypertrophic cardiomyopathy using 12 lead ECG\nAU  - Rahmann, Quazi\nPY  - 2016\nER  - \n"
	res2, err := w.s.ImportFile(ctx, w.dan, w.personal, "again.ris", []byte(again), ImportOptions{})
	if err != nil || res2.Added != 0 || res2.Duplicates != 1 || res2.Existing[0].ID != res.IDs[2] || res2.Existing[0].Reason != "title" {
		t.Fatalf("the thesis again %+v %v", res2, err)
	}

	// Crossref down: the record is stored as it came, said so, and
	// checked by the background pass once Crossref answers again, which
	// then stores Crossref's record.
	w.down = true
	down := "TY  - JOUR\nTI  - Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine\nDO  - 10.1056/NEJMoa2034577\nER  - \n"
	res3, err := w.s.ImportFile(ctx, w.dan, w.teamLib, "down.ris", []byte(down), ImportOptions{})
	if err != nil || res3.Added != 1 || res3.Unchecked != 1 || len(res3.Problems) != 1 || !strings.Contains(res3.Problems[0], "1 record: Crossref could not be reached") {
		t.Fatalf("Crossref down %+v %v", res3, err)
	}
	if r := get3(t, w, res3.IDs[0]); r.Check.State != checkUnreachable || len(r.CSL.Author) != 0 {
		t.Fatalf("stored while down %+v", r)
	}
	if n, err := w.s.CheckDue(ctx, 100, time.Minute); err != nil || n != 0 {
		t.Fatalf("checked before its wait was over: %d %v", n, err)
	}
	w.down = false
	if _, err := w.pool.Exec(ctx, `UPDATE ref_items SET check_after = now() - interval '1 minute' WHERE id = $1`, res3.IDs[0]); err != nil {
		t.Fatal(err)
	}
	if n, err := w.s.CheckDue(ctx, 100, time.Minute); err != nil || n != 1 {
		t.Fatalf("the background pass: %d %v", n, err)
	}
	if r := get3(t, w, res3.IDs[0]); r.Check.State != checkVerified || len(r.CSL.Author) == 0 || r.CSL.Author[0].Family != "Polack" {
		t.Fatalf("after the background pass %+v", r)
	}
}

// get3 reads a record of the team's library.
func get3(t *testing.T, w *checkWorld, id int64) Record {
	t.Helper()
	r, err := w.s.Get(context.Background(), w.dan, w.teamLib, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestCreateAndPastedIdentifiers: a record added by hand with a DOI the
// library holds already is that record, filed into the collection; an
// arXiv number is checked at arXiv; pasted arXiv numbers and DOIs come
// from their sources, verified; an edit that changes the DOI is checked
// again and its data then stands.
func TestCreateAndPastedIdentifiers(t *testing.T) {
	w := newCheckWorld(t)
	ctx := context.Background()
	g := w.personal
	first, err := w.s.Create(ctx, w.dan, g, NewRecord{CSL: csl.Item{Type: "article-journal", DOI: trialDOI}})
	if err != nil || first.Existing || first.Check.State != checkVerified || first.CSL.Title != trialTitle {
		t.Fatalf("by DOI %+v %v", first, err)
	}
	coll, _ := w.s.CreateCollection(ctx, g, CollectionEdit{Name: "Read"})
	second, err := w.s.Create(ctx, w.dan, g, NewRecord{CSL: csl.Item{Type: "article-journal", Title: trialTitle, DOI: "https://doi.org/10.1056/NEJMoa2034577"}, Collection: coll.ID})
	if err != nil || !second.Existing || second.ID != first.ID || !slices.Contains(second.Collections, coll.ID) {
		t.Fatalf("the same paper again %+v %v", second, err)
	}
	pre, err := w.s.Create(ctx, w.dan, g, NewRecord{CSL: csl.Item{Type: "article", Title: "Attention is all you need", URL: "https://arxiv.org/abs/1706.03762"}})
	if err != nil || pre.Check.State != checkVerified || pre.Check.Source != "arXiv" || pre.CSL.Author[0].Family != "Vaswani" {
		t.Fatalf("by arXiv %+v %v", pre, err)
	}
	pasted, err := w.s.ImportIDs(ctx, w.dan, g, "arXiv:1706.03762\n10.83197/11742\nnot-an-id", 0)
	if err != nil || pasted.Added != 1 || pasted.Duplicates != 1 || pasted.Existing[0].ID != pre.ID || len(pasted.Problems) != 1 {
		t.Fatalf("pasted %+v %v", pasted, err)
	}
	if thesis, _ := w.s.Get(ctx, w.dan, g, pasted.IDs[0]); thesis.Check.State != checkVerified || thesis.Check.Source != "DataCite" {
		t.Fatalf("the pasted thesis %+v", thesis)
	}
	// An edit that changes the DOI: checked again by the pass, which
	// flags it and leaves the person's data as it is.
	it := pre.CSL
	it.DOI = trialDOI
	if _, err := w.s.Update(ctx, w.dan, g, pre.ID, Change{CSL: &it}); err != nil {
		t.Fatal(err)
	}
	if r, _ := w.s.Get(ctx, w.dan, g, pre.ID); r.Check.State != checkPending {
		t.Fatalf("after the edit %+v", r.Check)
	}
	if n, err := w.s.CheckDue(ctx, 100, time.Minute); err != nil || n != 1 {
		t.Fatalf("pass %d %v", n, err)
	}
	if r, _ := w.s.Get(ctx, w.dan, g, pre.ID); r.Check.State != checkMismatch || r.CSL.Title != "Attention Is All You Need" {
		t.Fatalf("checked again %+v", r)
	}
}

// TestExistingLibraryPass: records stored before checks existed are
// checked once by the background pass, their data left as it is; a DOI
// found by title is attached, so Duplicates offers the merge.
func TestExistingLibraryPass(t *testing.T) {
	w := newCheckWorld(t)
	ctx := context.Background()
	g := w.personal
	old := func(it csl.Item) int64 {
		t.Helper()
		w.s.arxiv = nil // stored as before this release: not checked
		r, err := w.s.Create(ctx, w.dan, g, NewRecord{CSL: it})
		w.s.arxiv = fakeArxiv{}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.pool.Exec(ctx, `UPDATE ref_items SET check_fill = false WHERE id = $1`, r.ID); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	right := old(csl.Item{Type: "article-journal", Title: trialTitle + ".", DOI: trialDOI})
	wrong := old(csl.Item{Type: "article-journal", Title: "Measles outbreaks in Europe in 2019", DOI: trialDOI})
	bare := old(csl.Item{Type: "article-journal", Title: trialTitle, Author: []csl.Name{{Family: "Polack", Given: "F"}}, Issued: csl.NewDate(2020, 12, 10)})
	if groups, _ := w.s.Duplicates(ctx, g, DuplicateQuery{}); len(groups) != 0 {
		t.Fatalf("groups before the pass %+v", groups)
	}
	if n, err := w.s.CheckDue(ctx, 100, time.Minute); err != nil || n != 3 {
		t.Fatalf("pass %d %v", n, err)
	}
	if r, _ := w.s.Get(ctx, w.dan, g, right); r.Check.State != checkVerified || r.CSL.Title != trialTitle+"." || len(r.CSL.Author) != 0 {
		t.Fatalf("an old record verified was changed %+v", r)
	}
	if r, _ := w.s.Get(ctx, w.dan, g, wrong); r.Check.State != checkMismatch || r.CSL.Title != "Measles outbreaks in Europe in 2019" {
		t.Fatalf("an old record whose title is not its DOI's %+v", r)
	}
	b, _ := w.s.Get(ctx, w.dan, g, bare)
	if b.Check.State != checkFound || ncbi.NormalizeDOI(b.CSL.DOI) != trialDOI || len(b.CSL.Author) != 1 {
		t.Fatalf("the record without a DOI %+v", b)
	}
	// Nothing was merged or deleted: Duplicates offers the merge of the
	// two copies of the trial, and the record whose DOI names another
	// paper joins nothing.
	groups, err := w.s.Duplicates(ctx, g, DuplicateQuery{})
	if err != nil || len(groups) != 1 || groups[0].Reason != "doi" || !slices.Equal(groups[0].IDs, []int64{right, bare}) {
		t.Fatalf("groups after the pass %+v %v", groups, err)
	}
	if rows, _ := w.s.List(ctx, g, ListQuery{}); len(rows) != 3 {
		t.Fatalf("rows %+v", rows)
	}
	if n, _ := w.s.CheckDue(ctx, 100, time.Minute); n != 0 {
		t.Fatalf("checked twice: %d", n)
	}
}

func TestFoundByAndAlike(t *testing.T) {
	works := []ncbi.Work{
		{DOI: "10.1056/nejmoa2034577", Title: trialTitle, Year: 2020, Authors: []string{"Fernando P. Polack"}},
		{DOI: "10.1056/nejmc2036242", Title: trialTitle, Year: 2021, Authors: []string{"Danuta M. Skowronski"}},
		{DOI: "10.1056/nejmoa2110345", Title: trialTitle + " through 6 Months", Year: 2021, Authors: []string{"Stephen J. Thomas"}},
	}
	k := func(year int, author string) dupKeys {
		return dupKeys{Title: foldKey(trialTitle), Year: year, Author: author}
	}
	if got := foundBy(k(2020, "polack"), works); got != "10.1056/nejmoa2034577" {
		t.Fatalf("by title, year and author: %q", got)
	}
	if got := foundBy(k(2021, "skowronski"), works); got != "10.1056/nejmc2036242" {
		t.Fatalf("the letter: %q", got)
	}
	if got := foundBy(k(0, ""), works); got != "" {
		t.Fatalf("two papers fit, one was taken: %q", got)
	}
	if got := foundBy(dupKeys{Title: foldKey("Something else entirely here"), Year: 2020}, works); got != "" {
		t.Fatalf("another title: %q", got)
	}
	if !sameSurname("rahman", "rahmann") || !sameSurname("vanderberg", "berg") || sameSurname("li", "lu") || sameSurname("smith", "jones") ||
		!sameSurname("schwarzenegger", "schwartzenegger") {
		t.Fatal("surnames")
	}
	a := dupKeys{Title: foldKey("Computational methods for identifying hypertrophic cardiomyopathy"), Year: 2016, Author: "rahman"}
	b := dupKeys{Title: foldKey("Computational methods for identifing hypertrophic cardiomyopathy"), Year: 2016, Author: "rahmann"}
	if !alike(a, b) {
		t.Fatal("a slip in the title and the name")
	}
	later := b
	later.Year = 2017
	if alike(a, later) {
		t.Fatal("another year")
	}
	withA, withB := a, b
	withA.DOI, withB.DOI = "10.1/a", "10.1/b"
	if alike(withA, withB) {
		t.Fatal("two records with identifiers are judged by them")
	}
	for in, want := range map[string]string{"https://arxiv.org/abs/1706.03762v7": "1706.03762v7", "arXiv:2401.01234": "2401.01234"} {
		if got := arxivOf(csl.Item{URL: in, Number: in}, nil); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
	if got := arxivOf(csl.Item{}, map[string]string{"bibtex:eprint": "hep-th/9901001", "bibtex:eprinttype": "arxiv"}); got != "hep-th/9901001" {
		t.Errorf("bibtex eprint: %q", got)
	}
	if retryAfter(1) != retryFirst || retryAfter(2) != 2*retryFirst || retryAfter(40) != retryMost {
		t.Fatal("retry waits")
	}
}

// TestCrossrefDocumentsRetyped: migration 00239 marks the records stored
// as "document" from a Crossref lookup (before Crossref's type names
// were mapped), as Crossref gave them, to be checked again; the pass
// then stores Crossref's record with its type mapped. Records a person
// edited or typed keep theirs.
func TestCrossrefDocumentsRetyped(t *testing.T) {
	w := newCheckWorld(t)
	ctx := context.Background()
	g := w.personal
	stored := func(it csl.Item) int64 {
		t.Helper()
		w.s.arxiv = nil // stored as before: not checked
		r, err := w.s.Create(ctx, w.dan, g, NewRecord{CSL: it})
		w.s.arxiv = fakeArxiv{}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.pool.Exec(ctx, `UPDATE ref_items SET check_state = 'verified', check_source = 'Crossref', check_fill = false,
			updated_at = created_at WHERE id = $1`, r.ID); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	fromCrossref := csl.Item{Type: "document", Title: trialTitle, DOI: trialDOI, Extra: map[string]json.RawMessage{"source": json.RawMessage(`"Crossref"`)}}
	looked := stored(fromCrossref)
	edited := stored(fromCrossref)
	if _, err := w.pool.Exec(ctx, `UPDATE ref_items SET updated_at = created_at + interval '1 minute' WHERE id = $1`, edited); err != nil {
		t.Fatal(err)
	}
	typed := stored(csl.Item{Type: "document", Title: "A leaflet for parents", DOI: trialDOI})
	up, err := os.ReadFile("../db/migrations/00239_references_crossref_types.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := strings.Split(strings.Split(string(up), "-- +goose Up")[1], "-- +goose Down")[0]
	if _, err := w.pool.Exec(ctx, sql); err != nil {
		t.Fatal(err)
	}
	if n, err := w.s.CheckDue(ctx, 100, time.Minute); err != nil || n != 1 {
		t.Fatalf("pass %d %v", n, err)
	}
	for id, want := range map[int64]string{looked: "article-journal", edited: "document", typed: "document"} {
		if r, _ := w.s.Get(ctx, w.dan, g, id); r.CSL.Type != want || r.Check.State != checkVerified {
			t.Errorf("record %d: %s %+v, want %s", id, r.CSL.Type, r.Check, want)
		}
	}
}
