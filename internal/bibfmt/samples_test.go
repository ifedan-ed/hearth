package bibfmt

import (
	"os"
	"slices"
	"strings"
	"testing"

	"hearth/internal/csl"
)

// The real files in testdata (SOURCES.md): Crossref's RIS and BibTeX for
// one NEJM paper, PubMed's MEDLINE text and XML for public records,
// biblatex's own example bibliography, JabRef's EndNote XML samples and
// Zotero RDF exports with notes, files and collections.

func readFile(t *testing.T, name string, f Format) Result {
	t.Helper()
	fh, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	res, err := Read(f, fh, Limits{})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func one(t *testing.T, res Result) *Entry {
	t.Helper()
	if len(res.Entries) != 1 {
		t.Fatalf("%d entries, want 1 (problems %v)", len(res.Entries), res.Problems)
	}
	return &res.Entries[0]
}

func want(t *testing.T, what, got, exp string) {
	t.Helper()
	if got != exp {
		t.Errorf("%s: got %q, want %q", what, got, exp)
	}
}

// checkNEJM holds the fields every source of the BNT162b2 paper agrees on.
func checkNEJM(t *testing.T, it *csl.Item, authors int) {
	t.Helper()
	want(t, "type", it.Type, "article-journal")
	want(t, "title", it.Title, "Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine")
	want(t, "DOI", it.DOI, "10.1056/nejmoa2034577")
	want(t, "volume", it.Volume, "383")
	want(t, "issue", it.Issue, "27")
	want(t, "page", it.Page, "2603-2615")
	if it.Year() != 2020 {
		t.Errorf("year %d", it.Year())
	}
	if len(it.Author) != authors {
		t.Errorf("%d authors, want %d", len(it.Author), authors)
	}
}

func TestCrossrefRIS(t *testing.T) {
	e := one(t, readFile(t, "crossref-nejmoa2034577.ris", RIS))
	checkNEJM(t, &e.Item, 29)
	want(t, "journal", e.Item.ContainerTitle, "New England Journal of Medicine")
	want(t, "ISSN", e.Item.ISSN, "0028-4793, 1533-4406")
	want(t, "author 8", formatNameComma(e.Item.Author[7]), "Pérez Marc, Gonzalo")
	want(t, "author 27", e.Item.Author[26].Family, "Şahin")
}

func TestCrossrefBibTeX(t *testing.T) {
	e := one(t, readFile(t, "crossref-nejmoa2034577.bib", BibTeX))
	checkNEJM(t, &e.Item, 29)
	want(t, "key", e.Key, "Polack_2020")
	want(t, "month", formatEDTF(e.Item.Issued), "2020-12")
}

func TestPubMedMEDLINE(t *testing.T) {
	res := readFile(t, "pubmed-3.nbib", MEDLINE)
	if len(res.Entries) != 3 {
		t.Fatalf("%d entries", len(res.Entries))
	}
	a, g, n := &res.Entries[0], &res.Entries[1], &res.Entries[2]
	want(t, "PMID", a.Item.PMID, "31194879")
	want(t, "PMCID", a.Item.PMCID, "PMC6564081")
	want(t, "DOI", a.Item.DOI, "10.1002/14651858.cd010126.pub2")
	want(t, "date", formatEDTF(a.Item.Issued), "2019-06-10")
	want(t, "journal", a.Item.ContainerTitleShort, "Cochrane Database Syst Rev")
	want(t, "title", g.Item.Title, "GenBank")
	want(t, "issue", g.Item.Issue, "Database issue")
	want(t, "pages", g.Item.Page, "D36-42")
	checkNEJM(t, &n.Item, 30)
	want(t, "first author", n.Item.Author[0].Family, "Polack")
	want(t, "group author", n.Item.Author[29].Literal, "C4591001 Clinical Trial Group")
	if !slices.Contains(n.Tags, "COVID-19 Vaccines") && !slices.ContainsFunc(n.Tags, func(s string) bool { return strings.HasPrefix(s, "COVID-19 Vaccines") }) {
		t.Errorf("MeSH tags missing: %v", n.Tags)
	}
}

func TestPubMedXML(t *testing.T) {
	e := one(t, readFile(t, "pubmed-23193287.xml", PubMedXML))
	want(t, "PMID", e.Item.PMID, "23193287")
	want(t, "title", e.Item.Title, "GenBank")
	if len(e.Tags) == 0 {
		t.Error("no MeSH tags")
	}
}

func TestBiblatexExamples(t *testing.T) {
	res := readFile(t, "biblatex-examples.bib", BibLaTeX)
	// 100 @-records: 8 @string, 2 @set; the rest are entries.
	if len(res.Entries) != 90 {
		t.Fatalf("%d entries (problems %v)", len(res.Entries), res.Problems)
	}
	by := map[string]*Entry{}
	for i := range res.Entries {
		by[res.Entries[i].Key] = &res.Entries[i]
	}
	aksin := by["aksin"].Item
	got := []string{}
	for _, n := range aksin.Author {
		got = append(got, n.Family+", "+n.Given)
	}
	want(t, "aksin authors", strings.Join(got, "; "), "Aksın, Özge; Türkmen, Hayati; Artok, Levent; Çetinkaya, Bekir; Ni, Chaoying; Büyükgüngör, Orhan; Özkal, Erhan")
	want(t, "aksin journal", aksin.ContainerTitle, "J. Organomet. Chem.") // @string jomch
	// A crossref'd chapter takes its book's title as container.
	want(t, "westfahl:space container", by["westfahl:space"].Item.ContainerTitle, "Space and Beyond: The Frontier Theme in Science Fiction")
	want(t, "westfahl:space subtitle", by["westfahl:space"].Item.Title, "The True Frontier: Confronting and Avoiding the Realities of Space in American Science Fiction Films")
	vg := by["vangennep"].Item.Author[0]
	want(t, "particle", vg.NonDroppingParticle+"|"+vg.Family, "van|Gennep")
	want(t, "date range", formatEDTF(by["knuth:ct"].Item.Issued), "1984/1986")
	want(t, "online date", formatEDTF(by["baez/online"].Item.Issued), "2004-10-27")
	want(t, "thesis type", by["geer"].Item.Genre, "PhD thesis")
	want(t, "dash", by["reese"].Item.Title, "Georgia in Anglo-Spanish Diplomacy, 1736–1739")
}

func TestJabRefEndNote(t *testing.T) {
	e := one(t, readFile(t, "jabref-endnote-article.xml", EndNoteXML))
	it := e.Item
	want(t, "title", it.Title, "Trends in the lifetime risk of developing cancer in Great Britain: comparison of risk for those born from 1930 to 1960")
	want(t, "journal", it.ContainerTitle, "Br J Cancer")
	want(t, "pages", it.Page, "943-7")
	want(t, "issue", it.Issue, "5")
	want(t, "DOI", it.DOI, "10.1038/bjc.2014.606")
	want(t, "date", formatEDTF(it.Issued), "2015-03-03")
	want(t, "note", strings.Join(e.Notes, "|"), "some notes")
	if len(e.Tags) != 13 || len(it.Author) != 3 || len(e.Files) != 1 {
		t.Errorf("tags %d authors %d files %d", len(e.Tags), len(it.Author), len(e.Files))
	}
	want(t, "file", e.Files[0].Path, "/Users/user/Documents/Bookends/Attachments/Ahmad et al 2015.pdf")
	r := one(t, readFile(t, "jabref-endnote-report.xml", EndNoteXML))
	want(t, "report type", r.Item.Type, "report")
	want(t, "label as key", r.Key, "B1040")
	want(t, "publisher", r.Item.Publisher, "USDA Forest Service, Rocky Mountain Region")
}

func TestZoteroRDFSamples(t *testing.T) {
	res := readFile(t, "zothero-demo.rdf", ZoteroRDF)
	if len(res.Entries) != 8 {
		t.Fatalf("%d entries", len(res.Entries))
	}
	a := res.Entries[0].Item
	want(t, "container", a.ContainerTitle, "PLoS Biology")
	want(t, "DOI on the journal", a.DOI, "10.1371/journal.pbio.1001744")
	want(t, "PMID from Extra", a.PMID, "24409093")
	if len(a.Author) != 4 || a.Note != "" {
		t.Errorf("authors %d, note %q", len(a.Author), a.Note)
	}
	cols := 0
	for _, e := range res.Entries {
		cols += len(e.Collections)
	}
	if cols == 0 {
		t.Error("no collections read")
	}

	n := readFile(t, "zotero-notes.rdf", ZoteroRDF)
	if len(n.Entries) != 2 || strings.Join(n.Entries[0].Notes, ",") != "C,D" || n.Entries[0].Item.ISBN != "1-4214-0283-1" {
		t.Errorf("notes file: %+v", n.Entries)
	}
	want(t, "webpage URL", n.Entries[1].Item.URL, "http://example.com")

	s := one(t, readFile(t, "zotero-book-and-snapshot.rdf", ZoteroRDF))
	if len(s.Files) != 1 || s.Files[0] != (File{Path: "files/2/test.html", URL: "http://example.com/", Title: "Test", MIME: "text/html"}) {
		t.Errorf("files %+v", s.Files)
	}

	sb := readFile(t, "scrapbook2zotero.rdf", ZoteroRDF)
	var nested []string
	for _, e := range sb.Entries {
		for _, c := range e.Collections {
			if len(c) == 2 {
				nested = append(nested, strings.Join(c, "/"))
			}
		}
	}
	want(t, "nested collection", strings.Join(nested, ","), "Второй корневой каталог/Подкаталогг")
}
