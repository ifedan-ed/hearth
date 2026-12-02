package bibfmt

import (
	"strings"
	"testing"
)

// A journal's "EndNote" download as journals write it: names in both
// orders, a DOI in %R, a wrapped abstract, then a book whose %N is a
// series number, not an issue.
const referSample = `%0 Journal Article
%T Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine
%A Polack, Fernando P.
%A Stephen J. Thomas
%A Ludwig van Beethoven
%A World Health Organization,
%J New England Journal of Medicine
%V 383
%N 27
%P 2603-2615
%D 2020
%8 Dec 31
%R 10.1056/NEJMoa2034577
%U https://www.nejm.org/doi/full/10.1056/NEJMoa2034577
%X BACKGROUND: Severe acute respiratory syndrome coronavirus 2
   infection has afflicted tens of millions of people.
%K Covid-19
%K vaccines
%@ 0028-4793
%+ Pfizer, New York

%0 Book
%T Usynlige byer
%A Calvino, Italo
%N 12
%I Aschehoug
%C Oslo
%D 1982
`

func TestReferRead(t *testing.T) {
	res, err := Read(Refer, strings.NewReader(referSample), Limits{})
	if err != nil || len(res.Entries) != 2 {
		t.Fatalf("%v, %d entries, %v", err, len(res.Entries), res.Problems)
	}
	it := &res.Entries[0].Item
	want(t, "type", it.Type, "article-journal")
	want(t, "journal", it.ContainerTitle, "New England Journal of Medicine")
	want(t, "issue", it.Issue, "27")
	want(t, "DOI", it.DOI, "10.1056/nejmoa2034577")
	want(t, "ISSN", it.ISSN, "0028-4793")
	want(t, "abstract", it.Abstract, "BACKGROUND: Severe acute respiratory syndrome coronavirus 2\ninfection has afflicted tens of millions of people.")
	want(t, "date", formatEDTF(it.Issued), "2020-12-31")
	var names []string
	for _, n := range it.Author {
		names = append(names, formatNameComma(n))
	}
	want(t, "authors", strings.Join(names, "; "), "Polack, Fernando P.; Thomas, Stephen J.; van Beethoven, Ludwig; World Health Organization")
	want(t, "particle", it.Author[2].NonDroppingParticle, "van")
	want(t, "tags", strings.Join(res.Entries[0].Tags, "; "), "Covid-19; vaccines")
	want(t, "kept address", res.Entries[0].Extra["refer:%+"], "Pfizer, New York")

	book := &res.Entries[1].Item
	want(t, "book type", book.Type, "book")
	want(t, "book issue", book.Issue, "")
	want(t, "series number", getText(book, "collection-number"), "12")
	want(t, "place", book.PublisherPlace, "Oslo")
}

func TestReferOddities(t *testing.T) {
	// A record without %0 is a book; an unknown type is generic and
	// named; %R that is not a DOI is kept; %N of a book type EndNote
	// has no number for is kept as %N.
	in := "%T Corn\n%A Newman, W. H.\n\n%0 Hologram\n%T Odd\n%R oai:example:1\n\n%0 Thesis\n%T A thesis\n%N 7\n"
	res, _ := Read(Refer, strings.NewReader(in), Limits{})
	if len(res.Entries) != 3 {
		t.Fatalf("%d entries, %v", len(res.Entries), res.Problems)
	}
	want(t, "no %0", res.Entries[0].Item.Type, "book")
	want(t, "unknown", res.Entries[1].Item.Type, "document")
	want(t, "kept %R", res.Entries[1].Extra["refer:%R"], "oai:example:1")
	want(t, "kept %N", res.Entries[2].Extra["refer:%N"], "7")
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], `"Hologram"`) {
		t.Errorf("problems %v", res.Problems)
	}
}
