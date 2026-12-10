package bibfmt

import (
	"errors"
	"strings"
	"testing"
)

// The CSV samples are generated for these tests (testdata/SOURCES.md):
// Zotero's full header with a BOM, Scopus's with CRLF line ends.

func TestZoteroCSV(t *testing.T) {
	res := readFile(t, "zotero-export.csv", CSV)
	if len(res.Entries) != 4 || len(res.Problems) != 0 {
		t.Fatalf("%d entries, %v", len(res.Entries), res.Problems)
	}
	e := &res.Entries[0]
	checkNEJM(t, &e.Item, 5)
	want(t, "key", e.Key, "A1B2C3D4")
	want(t, "PMID from Extra", e.Item.PMID, "33301246")
	want(t, "date", formatEDTF(e.Item.Issued), "2020-12-31")
	want(t, "tags", strings.Join(e.Tags, "|"), "Covid-19|vaccines|Humans")
	want(t, "unknown column", e.Extra["csv:Date Added"], "2026-11-24 10:00:00")
	if ab := res.Entries[1].Item.Abstract; !strings.Contains(ab, "sequences.\nThis line") || !strings.Contains(ab, `with "quotes" too`) {
		t.Errorf("multi-line cell %q", ab)
	}
	book := &res.Entries[2]
	want(t, "book", book.Item.Type, "book")
	want(t, "translator", formatNameComma(getNames(&book.Item, "translator")[0]), "Aardal, Jorunn")
	if len(book.Files) != 1 || book.Files[0].MIME != "application/pdf" {
		t.Errorf("files %+v", book.Files)
	}
	want(t, "conference", res.Entries[3].Item.Type, "paper-conference")
	want(t, "event", getText(&res.Entries[3].Item, "event-title"), "7th International Conference on Advanced Communication Technology")
}

func TestScopusCSV(t *testing.T) {
	res := readFile(t, "scopus-export.csv", CSV)
	if len(res.Entries) != 3 || len(res.Problems) != 0 {
		t.Fatalf("%d entries, %v", len(res.Entries), res.Problems)
	}
	e := &res.Entries[0]
	checkNEJM(t, &e.Item, 4)
	// The full names are read; the short ones and the ids kept.
	want(t, "author", formatNameComma(e.Item.Author[3]), "Pérez Marc, Gonzalo")
	want(t, "short names", e.Extra["csv:Authors"], "Polack F.P.; Thomas S.J.; Kitchin N.; Pérez Marc G.")
	want(t, "PMID", e.Item.PMID, "33301246")
	want(t, "source", getText(&e.Item, "source"), "Scopus")
	want(t, "cited by", e.Extra["csv:Cited by"], "100")
	// No pages: the article number is the page.
	want(t, "art. no.", res.Entries[1].Item.Page, "CD010126")
	want(t, "conference", res.Entries[2].Item.Type, "paper-conference")
}

func TestCSVShapes(t *testing.T) {
	// Semicolons, Scopus's short names alone, no type column: a journal
	// article when it names a journal, a document when not.
	in := "Title;Authors;Year;Journal;Notes\n" +
		"\"First; with a semicolon\";\"Smith J.; Doe A.B.\";2020;Some Journal;x\n" +
		"Second;van Maris A.J.A.;2021;;\n;;;;\n"
	res, err := Read(CSV, strings.NewReader(in), Limits{})
	if err != nil || len(res.Entries) != 2 {
		t.Fatalf("%v, %d entries, %v", err, len(res.Entries), res.Problems)
	}
	want(t, "quoted", res.Entries[0].Item.Title, "First; with a semicolon")
	want(t, "journal", res.Entries[0].Item.Type, "article-journal")
	want(t, "document", res.Entries[1].Item.Type, "document")
	want(t, "initials", formatNameComma(res.Entries[1].Item.Author[0]), "van Maris, A.J.A.")
	// A table that is not a reference list is refused.
	_, err = Read(CSV, strings.NewReader("Name,Price\nTea,3\n"), Limits{})
	if !errors.Is(err, errNoTitleColumn) {
		t.Errorf("no title column: %v", err)
	}
}
