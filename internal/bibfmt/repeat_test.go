package bibfmt

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// rdfItems is n small items, each with a title of its own and the
// property prop.
func rdfItems(n int, prop string) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(`<bib:Article rdf:about="#i` + itoa(i) + `"><z:itemType>journalArticle</z:itemType><dc:title>T` + itoa(i) + `</dc:title>` + prop + `</bib:Article>`)
	}
	return b.String()
}

// TestRepeatedText: text a file holds once and many records name must
// not grow with their number. Each file here is under 1 MB and would
// give some 200 MB (or, for the containers, millions of steps).
func TestRepeatedText(t *testing.T) {
	const n = 2000
	long := strings.Repeat("a", 100<<10)
	person := `<rdf:li><foaf:Person><foaf:surname>Family</foaf:surname><foaf:givenName>Given</foaf:givenName></foaf:Person></rdf:li>`
	parts := func(id, next string) string {
		return `<bib:Journal rdf:about="` + id + `">` + strings.Repeat(`<dcterms:isPartOf rdf:resource="`+next+`"/>`, 300) + `</bib:Journal>`
	}
	var fields strings.Builder
	for i := range n {
		fields.WriteString("<f" + itoa(i) + ">x</f" + itoa(i) + ">")
	}
	for name, c := range map[string]struct {
		f  Format
		in string
	}{
		"RDF note":      {ZoteroRDF, rdfHeader + `<bib:Memo rdf:about="#n"><rdf:value>&lt;p&gt;` + long + `&lt;/p&gt;</rdf:value></bib:Memo>` + rdfItems(n, `<dcterms:isReferencedBy rdf:resource="#n"/>`) + `</rdf:RDF>`},
		"RDF names":     {ZoteroRDF, rdfHeader + `<rdf:Seq rdf:about="#s">` + strings.Repeat(person, 1000) + `</rdf:Seq>` + rdfItems(n, `<bib:authors rdf:resource="#s"/>`) + `</rdf:RDF>`},
		"RDF container": {ZoteroRDF, rdfHeader + parts("#a", "#b") + parts("#b", "#c") + parts("#c", "#d") + `<bib:Journal rdf:about="#d"/>` + rdfItems(1, strings.Repeat(`<dcterms:isPartOf rdf:resource="#a"/>`, 300)) + `</rdf:RDF>`},
		"RDF namespace": {ZoteroRDF, strings.Replace(rdfHeader, "<rdf:RDF", `<rdf:RDF xmlns:q="`+long+`"`, 1) + rdfItems(n, `<q:x>y</q:x>`) + `</rdf:RDF>`},
		"crossref":      {BibTeX, strings.Repeat("@inproceedings{c, title={T}, crossref={p}}\n", n) + "@proceedings{p, title={P}, eventtitle={" + long + "}}\n"},
		"WoS header":    {WoS, "FN " + long + "\nVR 1.0\n" + strings.Repeat("PT J\nTI T\nER\n", n)},
		"CSV column":    {CSV, "Title," + long + "\n" + strings.Repeat("T,x\n", n)},
		"EndNote path":  {EndNoteXML, "<xml><records><record><titles><title>T</title></titles><" + long + ">" + fields.String() + "</" + long + "></record></records></xml>"},
	} {
		t.Run(name, func(t *testing.T) {
			if len(c.in) > 1<<20 {
				t.Fatalf("the file is %d bytes", len(c.in))
			}
			res, err := Read(c.f, strings.NewReader(c.in), Limits{MaxBytes: 1 << 20})
			if err != nil || len(res.Entries) == 0 {
				t.Fatalf("%v, %d entries", err, len(res.Entries))
			}
			size := 0
			for _, e := range res.Entries {
				out, err := json.Marshal(e)
				if err != nil {
					t.Fatal(err)
				}
				size += len(out)
			}
			if size > 12<<20 {
				t.Errorf("%d MB out of a file under 1 MB", size>>20)
			}
			if !strings.Contains(strings.Join(res.Problems, "\n"), "shared by many records") {
				t.Errorf("not named: %.300q", res.Problems)
			}
		})
	}
}

// TestSharedNodes: what Zotero shares between items still reaches each
// of them, and a resource written in two places is one item.
func TestSharedNodes(t *testing.T) {
	in := rdfHeader + `<bib:Memo rdf:about="#n"><rdf:value>&lt;p&gt;A &lt;b&gt;note&lt;/b&gt;&lt;/p&gt;</rdf:value></bib:Memo>` +
		`<bib:Journal rdf:about="#j"><dc:title>The Journal</dc:title></bib:Journal>` +
		rdfItems(3, `<dcterms:isReferencedBy rdf:resource="#n"/><dcterms:isPartOf rdf:resource="#j"/>`) +
		`<bib:Article rdf:about="#i0"><prism:volume>7</prism:volume></bib:Article></rdf:RDF>`
	res, err := Read(ZoteroRDF, strings.NewReader(in), Limits{})
	if err != nil || len(res.Entries) != 3 || len(res.Problems) != 0 {
		t.Fatalf("%v, %d entries, %v", err, len(res.Entries), res.Problems)
	}
	for _, e := range res.Entries {
		if len(e.Notes) != 1 || e.Notes[0] != "A **note**" || e.Item.ContainerTitle != "The Journal" {
			t.Errorf("%+v", e)
		}
	}
	want(t, "the volume written elsewhere", res.Entries[0].Item.Volume, "7")
}

// TestRepeatedFields: a record with very many values of one field takes
// time in proportion to them. Each of these took minutes or more when
// the list so far was copied for every value.
func TestRepeatedFields(t *testing.T) {
	ris := func(lines string) string { return "TY  - BOOK\nTI  - T\n" + lines + "ER  - \n" }
	var serials strings.Builder
	for i := range 300000 {
		serials.WriteString("SN  - 978" + itoa(1000000000+i) + "\n")
	}
	for name, c := range map[string]struct {
		f     Format
		in    string
		check func(e *Entry) int
		want  int
	}{
		"RIS names": {RIS, ris(strings.Repeat("A2  - Smith, Ann\n", 60000)),
			func(e *Entry) int { return len(getNames(&e.Item, "collection-editor")) }, 60000},
		"BibTeX names": {BibTeX, "@book{k, title={T}, translator={Ann Smith" + strings.Repeat(" and Ann Smith", 59999) + "}}",
			func(e *Entry) int { return len(getNames(&e.Item, "translator")) }, 60000},
		"kept field": {RIS, ris(strings.Repeat("AD  - a\n", 600000)),
			func(e *Entry) int { return strings.Count(e.Extra["ris:AD"], "\n") + 1 }, 600000},
		"serials": {RIS, ris(serials.String()),
			func(e *Entry) int { return strings.Count(e.Item.ISBN, ", ") + 1 }, 300000},
		"long field first": {RIS, ris("DP  - " + strings.Repeat("a", 1<<19) + "\n" + strings.Repeat("DP  - b\n", 60000)),
			func(e *Entry) int { return len(getText(&e.Item, "source")) }, 1 << 19},
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			res, err := Read(c.f, strings.NewReader(c.in), Limits{})
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("took %v", d)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := c.check(one(t, res)); got != c.want {
				t.Errorf("%d, want %d", got, c.want)
			}
		})
	}
}
