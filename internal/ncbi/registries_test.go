package ncbi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The fixtures for the DOI registries, Open Library and OpenAlex are
// real answers recorded on 2026-12-15: DataCite's CSL for a Queen's
// University thesis (10.83197/11742), Open Library's books API for
// ISBN 9780262033848 (trimmed of subjects and covers), and OpenAlex's
// title search for the BNT162b2 trial and for words that match nothing
// (trimmed to three authors per work).

// registries is a stand-in for Crossref, DataCite, Open Library and
// OpenAlex; down makes every answer a 503 (a service that is down).
type registries struct {
	srv   *httptest.Server
	asked []string
	down  bool
}

func newRegistries(t *testing.T, openAlexKey string) (*registries, *Client) {
	t.Helper()
	f := &registries{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.asked = append(f.asked, r.URL.String())
		if f.down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		file := ""
		switch p := r.URL.EscapedPath(); {
		case strings.Contains(p, "/works/10.1056"):
			file = "crossref-csl.json"
		case strings.HasPrefix(p, "/dois/") && strings.HasSuffix(p, "10.83197%2F11742"):
			file = "datacite-csl.json"
		case p == "/api/books":
			file = "openlibrary-isbn.json"
			if r.URL.Query().Get("bibkeys") != "ISBN:9780262033848" {
				_, _ = w.Write([]byte(`{}`))
				return
			}
		case p == "/works":
			file = "openalex-empty.json"
			if strings.Contains(r.URL.Query().Get("filter"), "BNT162b2") {
				file = "openalex-title.json"
			}
		}
		if file == "" {
			http.Error(w, "Resource not found.", http.StatusNotFound)
			return
		}
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(f.srv.Close)
	svc, err := New(Config{Tool: "hearth-test", CrossrefMailto: "library@example.org", OpenAlexKey: openAlexKey,
		CrossrefURL: f.srv.URL, DataCiteURL: f.srv.URL, OpenLibraryURL: f.srv.URL, OpenAlexURL: f.srv.URL, AllowPrivate: true,
		NCBILimiter: noWait{}, CrossrefLimiter: noWait{}, DataCiteLimiter: noWait{}, OpenAlexLimiter: noWait{}, OpenLibraryLimiter: noWait{}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := svc.For(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

// TestResolveDOIAsksTheRegistryThatHoldsIt: a Crossref DOI comes from
// Crossref alone; a thesis's DOI, unknown to Crossref, from DataCite,
// with its one-literal author split into family and given names; a DOI
// neither knows is not found; and a registry that is down is an error of
// its own, never "not found" and never a question to the other registry.
func TestResolveDOIAsksTheRegistryThatHoldsIt(t *testing.T) {
	f, c := newRegistries(t, "")
	ctx := context.Background()
	it, from, err := c.ResolveDOI(ctx, "https://doi.org/10.1056/NEJMoa2034577")
	if err != nil || from != "Crossref" || it.DOI != "10.1056/nejmoa2034577" || it.Type != "article-journal" || len(f.asked) != 1 {
		t.Fatalf("crossref %v %s %+v %v", err, from, it, f.asked)
	}
	it, from, err = c.ResolveDOI(ctx, "10.83197/11742")
	if err != nil || from != "DataCite" || it.Type != "thesis" || it.Year() != 2016 ||
		it.Title != "Computational Methods for Identifying Hypertrophic Cardiomyopathy using 12-lead ECG" ||
		len(it.Author) != 1 || it.Author[0].Family != "Rahman" || it.Author[0].Given != "Quazi" || it.Publisher != "Queen's University" {
		t.Fatalf("datacite %v %s %+v", err, from, it)
	}
	if _, _, err := c.ResolveDOI(ctx, "10.9999/nothing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown DOI: %v", err)
	}
	f.down, f.asked = true, nil
	_, from, err = c.ResolveDOI(ctx, "10.5555/elsewhere")
	if err == nil || errors.Is(err, ErrNotFound) || from != "Crossref" {
		t.Fatalf("down: %v %s", err, from)
	}
	for _, a := range f.asked {
		if strings.HasPrefix(a, "/dois/") {
			t.Fatalf("DataCite was asked while Crossref was down: %v", f.asked)
		}
	}
}

// TestISBNReadsOpenLibrary: a book's title, its four authors in order,
// publisher, place and year; an ISBN Open Library does not know is not
// found.
func TestISBNReadsOpenLibrary(t *testing.T) {
	_, c := newRegistries(t, "")
	ctx := context.Background()
	it, err := c.ISBN(ctx, "9780262033848")
	if err != nil || it.Type != "book" || it.Title != "Introduction to Algorithms" || len(it.Author) != 4 ||
		it.Author[0].Family != "Cormen" || it.Author[0].Given != "Thomas H." || it.Publisher != "The MIT Press" ||
		it.PublisherPlace != "Cambridge, MA, USA" || it.Year() != 2009 || it.ISBN != "9780262033848" {
		t.Fatalf("book %+v %v", it, err)
	}
	if _, err := c.ISBN(ctx, "9780306406157"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown ISBN: %v", err)
	}
}

// TestWorksByTitle: OpenAlex is asked only with a key, with the title's
// words alone (its filter syntax gives punctuation meanings); the works
// come with their DOIs, years, types and first authors.
func TestWorksByTitle(t *testing.T) {
	_, off := newRegistries(t, "")
	if _, err := off.WorksByTitle(context.Background(), "Anything at all"); !errors.Is(err, ErrNoTitleLookups) {
		t.Fatalf("without a key: %v", err)
	}
	f, c := newRegistries(t, "oa-key")
	ws, err := c.WorksByTitle(context.Background(), "Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine")
	if err != nil || len(ws) != 5 {
		t.Fatalf("works %v %v", ws, err)
	}
	if w := ws[0]; w.DOI != "10.1056/nejmoa2034577" || w.Year != 2020 || w.Type != "article" || w.FirstFamily() != "Polack" {
		t.Fatalf("first work %+v", w)
	}
	if w := ws[1]; w.Type != "letter" || w.Year != 2021 || w.FirstFamily() != "Skowronski" {
		t.Fatalf("the letter %+v", w)
	}
	if ws[3].DOI != "" {
		t.Fatalf("a work without a DOI: %+v", ws[3])
	}
	if q := f.asked[0]; !strings.Contains(q, "title.search%3ASafety+and+Efficacy+of+the+BNT162b2+mRNA+Covid+19+Vaccine") || !strings.Contains(q, "api_key=oa-key") {
		t.Fatalf("asked %s", q)
	}
	if ws, err := c.WorksByTitle(context.Background(), "zzqq xxyy nothing here"); err != nil || len(ws) != 0 {
		t.Fatalf("no works: %v %v", ws, err)
	}
}

func TestPersonName(t *testing.T) {
	for in, want := range map[string]string{"Thomas H. Cormen": "Cormen|Thomas H.|", "Ludwig van Beethoven": "van Beethoven|Ludwig|",
		"Edson D. Moreira Jr.": "Moreira|Edson D.|Jr.", "Plato": "|||Plato"} {
		n := personName(in)
		got := n.Family + "|" + n.Given + "|" + n.Suffix
		if n.Literal != "" {
			got = "|||" + n.Literal
		}
		if got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
