package bibfmt

import (
	"bytes"
	"strings"
	"testing"

	"hearth/internal/csl"
)

func readText(t *testing.T, f Format, s string) Result {
	t.Helper()
	res, err := Read(f, strings.NewReader(s), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func written(t *testing.T, f Format, e Entry) string {
	t.Helper()
	var b bytes.Buffer
	if err := Write(f, &b, []Entry{e}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// "and others" is BibTeX's "et al.": said, and nobody's name.
func TestBibTeXAndOthers(t *testing.T) {
	res := readText(t, BibTeX, "@article{a, title={T}, author={Vaswani, Ashish and Shazeer, Noam and others}}\n@book{b, title={U}, author={{others}}, editor={Lee, A and {others}}}")
	if len(res.Entries) != 2 || len(res.Problems) != 1 {
		t.Fatalf("%d entries, problems %v", len(res.Entries), res.Problems)
	}
	if as := res.Entries[0].Item.Author; len(as) != 2 || as[1].Family != "Shazeer" {
		t.Errorf("authors %+v", as)
	}
	if it := res.Entries[1].Item; len(it.Author) != 1 || len(it.Editor) != 2 {
		t.Errorf("a body called Others: %+v %+v", it.Author, it.Editor)
	}
}

// EndNote's year is a year, without the slashes RIS writes after it.
func TestEndNoteYear(t *testing.T) {
	for _, d := range []*csl.Date{csl.NewDate(2019, 0, 0), csl.NewDate(2019, 6, 10)} {
		if s := written(t, EndNoteXML, Entry{Item: csl.Item{Type: "book", Title: "T", Issued: d}}); !strings.Contains(s, ">2019</style></year>") {
			t.Errorf("%s", s)
		}
	}
}

// Groups stand among a MEDLINE record's authors where the record has them,
// with full names or initials.
func TestMEDLINEGroupOrder(t *testing.T) {
	for _, in := range []string{
		"PMID- 1\nTI  - T\nFAU - Smith, Ann\nAU  - Smith A\nCN  - Trial Group\nFAU - Jones, Bo\nAU  - Jones B\n",
		"PMID- 1\nTI  - T\nAU  - Smith A\nCN  - Trial Group\nAU  - Jones B\nAU  - et al.\n",
	} {
		as := one(t, readText(t, MEDLINE, in)).Item.Author
		if len(as) != 3 || as[0].Family != "Smith" || as[1].Literal != "Trial Group" || as[2].Family != "Jones" {
			t.Errorf("%+v", as)
		}
	}
}

// One CSL-JSON item is told from items keyed by id whatever its first
// field holds.
func TestCSLJSONOneItem(t *testing.T) {
	e := one(t, readText(t, CSLJSON, `{"issued":{"date-parts":[[2019]]},"odd\u0001":"x","id":"x","type":"book","title":"T"}`))
	if e.Item.Title != "T" || e.Item.Year() != 2019 {
		t.Errorf("%+v", e.Item)
	}
	if res := readText(t, CSLJSON, `{"a":{"type":"book","title":"A"},"b":{"type":"book","title":"B"}}`); len(res.Entries) != 2 {
		t.Errorf("keyed by id: %+v", res)
	}
}

// A report's series editors are written once.
func TestReportSeriesEditorsOnce(t *testing.T) {
	e := one(t, readText(t, CSLJSON, `[{"id":"r","type":"report","title":"T","collection-editor":[{"family":"Editor","given":"Ann"}]}]`))
	for _, f := range []Format{RIS, EndNoteXML} {
		if s := written(t, f, *e); strings.Count(s, "Editor, Ann") != 1 {
			t.Errorf("%s: %s", f, s)
		}
	}
}

// A kept field whose braces do not balance leaves the file readable.
func TestKeptFieldUnbalanced(t *testing.T) {
	for _, v := range []string{"a}b", "{a", `a\`, "{kept} whole"} {
		s := written(t, BibTeX, Entry{Key: "k", Item: csl.Item{Type: "book", Title: "T"}, Extra: map[string]string{"bibtex:foo": v}})
		res := readText(t, BibTeX, s+"\n@book{next, title={Next}}\n")
		if len(res.Entries) != 2 || len(res.Problems) != 0 {
			t.Errorf("%q: %v\n%s", v, res.Problems, s)
		}
	}
}
