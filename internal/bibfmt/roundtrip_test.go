package bibfmt

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"hearth/internal/csl"
)

// Read(Write(entries)) must give back the same citation in every format
// that can be written, for a varied set of records: authors with
// particles, suffixes and organisations; LaTeX's special characters in
// titles; each common type with its own fields. A CSL type a format has
// no type for comes back as that format's generic type (lossyTypes);
// everything else must match.

func roundTripSet() []Entry {
	date := func(y, m, d int) *csl.Date { return csl.NewDate(y, m, d) }
	return []Entry{
		{Key: "fujiwara2015", Tags: []string{"Shaken baby syndrome", "Public health"}, Notes: []string{"Read for the asthma review."},
			Item: csl.Item{Type: "article-journal", Title: "Inhaled corticosteroids & growth: 50% of DNA_1 cases {sic} in #Japan ~ $5",
				Author:         []csl.Name{{Family: "Berg", NonDroppingParticle: "van der", Given: "Jan"}, {Family: "Smith", Given: "John", Suffix: "Jr."}, {Literal: "World Health Organization"}},
				ContainerTitle: "Public Health", ContainerTitleShort: "Public Health", Volume: "129", Issue: "5", Page: "475-482",
				Issued: date(2015, 5, 12), DOI: "10.1016/j.puhe.2015.01.018", PMID: "25744111", PMCID: "PMC1234567", ISSN: "0033-3506",
				Abstract: "OBJECTIVES: To test the effect.", URL: "https://example.org/a?b=1&c=2", Language: "en", Note: "Reprinted 2016"}},
		{Key: "depenheuer2009", Item: csl.Item{Type: "book", Title: "Eigentumsverfassung und Finanzkrise",
			Author: []csl.Name{{Family: "Depenheuer", Given: "Otto"}}, Publisher: "Springer", PublisherPlace: "Berlin, Heidelberg",
			Edition: "2", ISBN: "9783642002304", Issued: date(2009, 0, 0), CollectionTitle: "Bibliothek des Eigentums"}},
		{Key: "gaonkar2001", Item: csl.Item{Type: "chapter", Title: "On Alternative Modernities",
			Author: []csl.Name{{Family: "Gaonkar", Given: "Dilip Parameshwar"}}, Editor: []csl.Name{{Family: "Gaonkar", Given: "Dilip P."}},
			ContainerTitle: "Alternative Modernities", Page: "1-23", Publisher: "Duke University Press", PublisherPlace: "Durham", Issued: date(2001, 0, 0)}},
		{Key: "loh1992", Item: csl.Item{Type: "thesis", Title: "High-Resolution Micromachined Interferometric Accelerometer",
			Author: []csl.Name{{Family: "Loh", Given: "Nin C."}}, Genre: "PhD thesis", Publisher: "Massachusetts Institute of Technology", PublisherPlace: "Cambridge, Mass.", Issued: date(1992, 0, 0)}},
		{Key: "moraux1979", Item: csl.Item{Type: "paper-conference", Title: "Le De Anima dans la tradition grècque",
			Author: []csl.Name{{Family: "Moraux", Given: "Paul"}}, ContainerTitle: "Aristotle on Mind and the Senses", Page: "281-324", Issued: date(1979, 10, 0),
			Publisher: "Cambridge University Press", PublisherPlace: "Cambridge"}},
		{Key: "chiu1978", Item: csl.Item{Type: "report", Title: "A Hybrid Hierarchical Model of a Multiple Virtual Storage (MVS) Operating System",
			Author: []csl.Name{{Family: "Chiu", Given: "Willy W."}, {Family: "Chow", Given: "We-Min"}}, Number: "RC-6947", Publisher: "IBM", PublisherPlace: "Yorktown Heights", Issued: date(1978, 0, 0)}},
		{Key: "ctan2019", Item: csl.Item{Type: "webpage", Title: "CTAN: The Comprehensive TeX Archive Network", ContainerTitle: "CTAN",
			URL: "http://www.ctan.org", Issued: date(2019, 6, 0), Accessed: date(2020, 12, 31)}},
		{Key: "west2021", Item: csl.Item{Type: "dataset", Title: "Moving language", Author: []csl.Name{{Family: "West", Given: "Kelsey Louise"}},
			DOI: "10.17910/b7.1322", Issued: date(2021, 0, 0), Publisher: "Databrary"}},
		{Key: "polack2020pre", Item: csl.Item{Type: "article", Title: "A preprint about vaccines", Author: []csl.Name{{Family: "Polack", Given: "Fernando P."}},
			ContainerTitle: "medRxiv", DOI: "10.1101/2020.01.01.000001", Issued: date(2020, 1, 2)}},
	}
}

// TestSeasonDate: some tools write a season as a month of 13 to 24. Every
// format still writes such a record, and BibTeX gives its year.
func TestSeasonDate(t *testing.T) {
	res, err := Read(CSLJSON, strings.NewReader(`[{"id":"a","type":"book","title":"T","issued":{"date-parts":[[2019,21]]}}]`), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range writable {
		var b bytes.Buffer
		if err := Write(f, &b, res.Entries); err != nil || !strings.Contains(b.String(), "2019") || f != CSLJSON && strings.Contains(b.String(), "2019-21") {
			t.Errorf("%s: %v\n%s", f, err, b.String())
		}
	}
}

// lossyTypes are the CSL types each format writes as its generic type.
var lossyTypes = map[Format]map[string]bool{
	RIS:        {"article": true},
	EndNoteXML: {"article": true},
	BibTeX:     {"article": true, "webpage": true, "dataset": true},
	BibLaTeX:   {"article": true},
}

var writable = []Format{RIS, BibTeX, BibLaTeX, CSLJSON, EndNoteXML, ZoteroRDF}

// citation is the part of an entry a round trip must keep, as text.
func citation(e *Entry, f Format) map[string]string {
	it := &e.Item
	names := func(ns []csl.Name) string {
		var out []string
		for _, n := range ns {
			given := strings.Join(strings.Fields(strings.ReplaceAll(n.Given+" "+n.Suffix, ",", "")), " ")
			out = append(out, n.Literal+"|"+n.NonDroppingParticle+"|"+n.Family+"|"+given)
		}
		return strings.Join(out, "; ")
	}
	c := map[string]string{
		"type": it.Type, "title": it.Title, "author": names(it.Author), "editor": names(it.Editor), "container": it.ContainerTitle,
		"volume": it.Volume, "issue": it.Issue, "page": it.Page, "issued": formatEDTF(it.Issued), "DOI": it.DOI, "PMID": it.PMID,
		"PMCID": it.PMCID, "ISBN": it.ISBN, "ISSN": it.ISSN, "publisher": it.Publisher, "place": it.PublisherPlace, "edition": it.Edition,
		"genre": it.Genre, "URL": it.URL, "accessed": formatEDTF(it.Accessed), "abstract": it.Abstract, "number": it.Number,
		"series": it.CollectionTitle, "note": it.Note, "key": e.Key, "tags": strings.Join(e.Tags, ","), "notes": strings.Join(e.Notes, "|"),
	}
	if f == CSLJSON {
		delete(c, "notes") // CSL-JSON has no notes
	}
	if lossyTypes[f][it.Type] {
		delete(c, "type")
	}
	return c
}

func TestRoundTrip(t *testing.T) {
	for _, f := range writable {
		t.Run(string(f), func(t *testing.T) {
			in := roundTripSet()
			var buf bytes.Buffer
			if err := Write(f, &buf, in); err != nil {
				t.Fatal(err)
			}
			res, err := Read(f, bytes.NewReader(buf.Bytes()), Limits{})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Entries) != len(in) {
				t.Fatalf("%d entries back, wrote %d; problems %v\n%s", len(res.Entries), len(in), res.Problems, buf.String())
			}
			for i := range in {
				w, g := citation(&in[i], f), citation(&res.Entries[i], f)
				for k, v := range w {
					if k == "type" && g[k] == "" {
						continue
					}
					if g[k] != v {
						t.Errorf("%s %s: got %q, wrote %q", in[i].Key, k, g[k], v)
					}
				}
			}
			if t.Failed() {
				os.WriteFile(fmt.Sprintf("../../.work/bibfmt/roundtrip.%s", f), buf.Bytes(), 0o644)
			}
		})
	}
}

// TestWriteDeterministic: the same entries give the same bytes, and a
// real file read, written and read again writes the same bytes again.
func TestWriteDeterministic(t *testing.T) {
	samples := readFile(t, "biblatex-examples.bib", BibLaTeX).Entries
	samples = append(samples, readFile(t, "pubmed-3.nbib", MEDLINE).Entries...)
	samples = append(samples, readFile(t, "zothero-demo.rdf", ZoteroRDF).Entries...)
	for _, f := range writable {
		var a, b bytes.Buffer
		if err := Write(f, &a, samples); err != nil {
			t.Fatal(err)
		}
		if err := Write(f, &b, samples); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a.Bytes(), b.Bytes()) {
			t.Errorf("%s: two writes differ", f)
		}
		res, err := Read(f, bytes.NewReader(a.Bytes()), Limits{})
		if err != nil || len(res.Entries) != len(samples) {
			t.Fatalf("%s: read back %d of %d: %v %v", f, len(res.Entries), len(samples), err, res.Problems)
		}
		var c bytes.Buffer
		if err := Write(f, &c, res.Entries); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a.Bytes(), c.Bytes()) {
			os.WriteFile("../../.work/bibfmt/stable-1."+string(f), a.Bytes(), 0o644)
			os.WriteFile("../../.work/bibfmt/stable-2."+string(f), c.Bytes(), 0o644)
			t.Errorf("%s: write, read, write is not stable (see .work/bibfmt/stable-*)", f)
		}
	}
}
