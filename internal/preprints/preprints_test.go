package preprints

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestArxivAndPreprints: arXiv's Atom answer and Europe PMC's JSON become
// papers with their ids, authors, dates, DOIs and links, and as CSL
// records with names in the right order; arXiv numbers are recognised in
// their usual spellings and nothing else is taken for one.
func TestArxivAndPreprints(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.String())
		file := "testdata/arxiv.xml"
		if strings.HasPrefix(r.URL.Path, "/epmc") {
			file = "testdata/europepmc.json"
		}
		b, _ := os.ReadFile(file)
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	c := New(Config{ArxivURL: srv.URL + "/arxiv", EuropePMCURL: srv.URL + "/epmc", AllowPrivate: true})
	ctx := context.Background()
	ps, err := c.Arxiv(ctx, "rag clinical", 5)
	if err != nil || len(ps) != 1 {
		t.Fatalf("arxiv %v %v", ps, err)
	}
	p := ps[0]
	if p.ID != "2401.01234v2" || p.Title != "Retrieval-Augmented Generation for Clinical Questions" || p.Year != 2024 || p.Date != "2024-01-03" ||
		p.DOI != "10.48550/arXiv.2401.01234" || p.URL != "https://arxiv.org/abs/2401.01234v2" || p.Category != "cs.CL" || len(p.Authors) != 2 {
		t.Fatalf("arxiv paper %+v", p)
	}
	if it := p.CSL(); it.Author[1].Family != "Turing" || it.Author[1].Given != "Alan Mathison" || it.Number != "2401.01234v2" || it.Issued.Year() != 2024 {
		t.Fatalf("arxiv csl %+v", it)
	}
	if !strings.Contains(asked[0], "search_query=all%3Arag+clinical") {
		t.Fatalf("asked %v", asked)
	}
	pp, err := c.Preprints(ctx, "rheumatic", 5)
	if err != nil || len(pp) != 1 || pp[0].Source != "medRxiv" || pp[0].URL != "https://doi.org/10.1101/2025.03.14.25323456" ||
		strings.Contains(pp[0].Abstract, "<h4>") || pp[0].Authors[0] != "Okello E" {
		t.Fatalf("preprints %+v %v", pp, err)
	}
	if it := pp[0].CSL(); it.Author[0].Family != "Okello" || it.Author[0].Given != "E" {
		t.Fatalf("preprint csl %+v", it.Author)
	}
	if !strings.Contains(asked[1], "SRC%3APPR") {
		t.Fatalf("not limited to preprints: %v", asked[1])
	}
	for s, want := range map[string]string{"2401.01234": "2401.01234", "arXiv:2401.01234v3": "2401.01234v3",
		"https://arxiv.org/abs/2401.01234": "2401.01234", "hep-th/9901001": "hep-th/9901001", "10.1056/NEJMoa1234": "", "31194879": ""} {
		got, ok := ArxivID(s)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", s, got, ok)
		}
	}
}
