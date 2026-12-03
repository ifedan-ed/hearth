package bibfmt

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"hearth/internal/csl"
)

// The test cases embedded in Zotero's own translators (RIS.js,
// BibTeX.js, Endnote XML.js, MEDLINEnbib.js, PubMed XML.js, CSL JSON.js,
// ReferBibIX.js, Web of Science Tagged.js;
// testdata/SOURCES.md) give real inputs and the items Zotero makes of
// them. Each case is read here and the key fields of every item compared
// with Zotero's: type, title, creators, date, container, volume, issue,
// pages, DOI. Where Hearth reads a field differently on purpose, the
// difference is listed in zoteroDiffers with its reason.

type zoteroCase struct {
	Case  int               `json:"case"`
	Input string            `json:"input"`
	Items []json.RawMessage `json:"items"`
}

type zoteroItem struct {
	ItemType string `json:"itemType"`
	Title    string `json:"title"`
	Creators []struct {
		LastName    string `json:"lastName"`
		FirstName   string `json:"firstName"`
		CreatorType string `json:"creatorType"`
	} `json:"creators"`
	Date             string `json:"date"`
	IssueDate        string `json:"issueDate"`
	PublicationTitle string `json:"publicationTitle"`
	BookTitle        string `json:"bookTitle"`
	ProceedingsTitle string `json:"proceedingsTitle"`
	WebsiteTitle     string `json:"websiteTitle"`
	Volume           string `json:"volume"`
	Issue            string `json:"issue"`
	Pages            string `json:"pages"`
	DOI              string `json:"DOI"`
}

// zoteroDiffers are the deliberate differences, by "file case item
// field".
var zoteroDiffers = map[string]string{
	// GEN without a journal is a generic document in Hearth; Zotero
	// guesses a journal article.
	"ris 11 0 type": "GEN without a journal",
	// Zotero's PAT case reads PB as the assignee and puts the patent
	// number elsewhere; only the type and title are compared there.
	"ris 1 0 issue": "patent number",
	// RIS types Hearth maps to a nearer CSL type (types.go): an ancient
	// text is a classic, a catalogue a book, unpublished work a
	// manuscript.
	"ris 2 1 type":  "ANCIENT is classic",
	"ris 2 9 type":  "CTLG is a book",
	"ris 2 46 type": "UNPB is a manuscript",
	// BibTeX's own name rules: "American Rights at Work" is First "American
	// Rights", von "at", Last "Work"; Zotero takes the last word.
	"bibtex 7 0 authors":  "BibTeX name rule",
	"bibtex 17 0 authors": "BibTeX name rule",
	// Hearth resolves crossref inheritance; Zotero does not.
	"bibtex 2 0 container": "crossref inherited",
	// Malformed escapes in Zotero's escaping tests (a literal tab, "\\i").
	"bibtex 9 0 title":    "malformed input",
	"bibtex 18 0 authors": "malformed input",
	// "D\textquotesingle aspremont": TeX drops the space after a
	// command word; Zotero keeps it.
	"bibtex 21 0 authors": "space after a command",
	// internal/ncbi reads PubMed XML: it does not take a non-numeric
	// location id as pages, nor mark bioRxiv records as preprints.
	"pubmedxml 6 0 pages":     "internal/ncbi",
	"pubmedxml 8 0 type":      "internal/ncbi",
	"pubmedxml 8 0 container": "internal/ncbi (Zotero leaves a preprint's server out)",
	// A record with two %J (Wanfang's: the Chinese title, then the
	// English): Hearth keeps the first, the journal's own title; Zotero
	// the last.
	"refer 0 0 container": "first %J kept",
	// %R is EndNote's DOI; Zotero reads it as Refer's report type, which
	// a journal article has no field for.
	"refer 0 0 DOI": "%R is the DOI",
	// The record has a DOI; Zotero's book sections had no DOI field when
	// the case was written.
	"wos 3 0 DOI": "book section DOI",
}

// typeOnlyCases are Zotero's "every tag of every type" fixtures, whose
// values are the field labels themselves ("Volume", "Date Accessed"):
// they show where each tag lands among Zotero's type-specific fields,
// which CSL does not have, so only the type is compared.
var typeOnlyCases = map[string]map[string]bool{"ris 2": {"type": true}}

// keepCSLTypes are RIS types Hearth maps to a CSL type Zotero has no item
// type for (or a nearer one than Zotero's).
var keepCSLTypes = map[string]string{
	"standard": "report", "pamphlet": "manuscript", "figure": "artwork", "classic": "book", "periodical": "journalArticle",
	"dataset": "document", "article-journal": "manuscript", "graphic": "artwork",
}

func loadCases(t *testing.T, name string) []zoteroCase {
	t.Helper()
	b, err := os.ReadFile("testdata/zotero/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var cs []zoteroCase
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	return cs
}

var tagRe = regexp.MustCompile(`<[^>]+>`)

// fold makes two renderings of a field comparable: markup Zotero keeps
// in titles removed, spaces and dashes folded, a final full stop
// dropped (Hearth drops PubMed's), case kept.
func fold(s string) string {
	s = tagRe.ReplaceAllString(s, "")
	s = strings.NewReplacer(" ", " ", "–", "-", "—", "-", "℡", "TEL", "∼", "~", "₂", "2").Replace(s)
	return strings.TrimSuffix(strings.Join(strings.Fields(s), " "), ".")
}

// normGiven folds "M. J." and "M J" together.
func normGiven(s string) string {
	return strings.NewReplacer(".", "", " ", "", "-", "", ",", "").Replace(fold(s))
}

func runZoteroCases(t *testing.T, file string, f Format, check map[string]bool) {
	for _, c := range loadCases(t, file) {
		res, err := Read(f, strings.NewReader(c.Input), Limits{})
		if err != nil {
			t.Errorf("%s case %d: %v", file, c.Case, err)
			continue
		}
		if len(res.Entries) != len(c.Items) {
			t.Errorf("%s case %d: %d entries, Zotero has %d (problems %v)", file, c.Case, len(res.Entries), len(c.Items), res.Problems)
			continue
		}
		for i, raw := range c.Items {
			var z zoteroItem
			if err := json.Unmarshal(raw, &z); err != nil {
				t.Fatal(err)
			}
			fields := check
			if only, ok := typeOnlyCases[fmt.Sprintf("%s %d", file, c.Case)]; ok {
				fields = only
			}
			compareItem(t, fmt.Sprintf("%s %d %d", file, c.Case, i), &res.Entries[i].Item, &z, fields)
		}
	}
}

func compareItem(t *testing.T, where string, it *csl.Item, z *zoteroItem, check map[string]bool) {
	t.Helper()
	diff := func(field, got, want string) {
		if _, ok := zoteroDiffers[where+" "+field]; ok || !check[field] {
			return
		}
		if got != want {
			t.Errorf("%s %s: got %q, Zotero %q", where, field, got, want)
		}
	}
	want := zoteroToCSL[z.ItemType]
	if it.Type != want && keepCSLTypes[it.Type] != z.ItemType {
		diff("type", it.Type, want)
	}
	diff("title", fold(it.Title), fold(z.Title))
	// Zotero puts editors and others in creators too; authors are
	// compared in order, the rest by count.
	var authors []string
	others := 0
	for _, c := range z.Creators {
		switch c.CreatorType {
		case "author", "inventor", "artist", "programmer", "director", "contributor":
			authors = append(authors, fold(c.LastName)+"|"+normGiven(c.FirstName))
		default:
			others++
		}
	}
	var got []string
	for _, n := range it.Author {
		got = append(got, fold(strings.TrimSpace(n.NonDroppingParticle+" "+firstNonEmpty(n.Family, n.Literal)))+"|"+normGiven(strings.TrimSpace(n.Given+" "+n.Suffix)))
	}
	diff("authors", strings.Join(got, "; "), strings.Join(authors, "; "))
	if zd := firstNonEmpty(z.Date, z.IssueDate); zd != "" {
		if y := it.Year(); y == 0 || !strings.Contains(zd, fmt.Sprint(y)) {
			diff("date", fmt.Sprint(it.Issued), zd)
		}
	}
	diff("container", fold(it.ContainerTitle), fold(firstNonEmpty(z.PublicationTitle, z.BookTitle, z.ProceedingsTitle, z.WebsiteTitle)))
	diff("volume", it.Volume, z.Volume)
	diff("issue", it.Issue, z.Issue)
	// Zotero expands MEDLINE's "6913-7" to "6913-6917"; Hearth keeps the
	// range as written, so pages are compared by their first page.
	first := func(p string) string { a, _, _ := strings.Cut(fold(p), "-"); return a }
	diff("pages", first(it.Page), first(z.Pages))
	diff("DOI", it.DOI, strings.ToLower(z.DOI))
}

var allFields = map[string]bool{"type": true, "title": true, "authors": true, "date": true, "container": true, "volume": true, "issue": true, "pages": true, "DOI": true}

func TestZoteroRISCases(t *testing.T)       { runZoteroCases(t, "ris", RIS, allFields) }
func TestZoteroBibTeXCases(t *testing.T)    { runZoteroCases(t, "bibtex", BibTeX, allFields) }
func TestZoteroEndNoteCases(t *testing.T)   { runZoteroCases(t, "endnotexml", EndNoteXML, allFields) }
func TestZoteroMEDLINECases(t *testing.T)   { runZoteroCases(t, "medline", MEDLINE, allFields) }
func TestZoteroPubMedXMLCases(t *testing.T) { runZoteroCases(t, "pubmedxml", PubMedXML, allFields) }
func TestZoteroCSLJSONCases(t *testing.T)   { runZoteroCases(t, "csljson", CSLJSON, allFields) }
func TestZoteroReferCases(t *testing.T)     { runZoteroCases(t, "refer", Refer, allFields) }
func TestZoteroWoSCases(t *testing.T)       { runZoteroCases(t, "wos", WoS, allFields) }
