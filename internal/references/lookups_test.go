package references

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/csl"
)

// A PMID already names the full record. The converter being down should
// only affect a paste that needs it for a PMCID or a DOI.
func TestPastePMIDsGoesStraightToPubMed(t *testing.T) {
	w := newWorld(t)
	var conversions, fetches atomic.Int32
	w.hook = func(rw http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/idconv") {
			conversions.Add(1)
			rw.WriteHeader(http.StatusBadGateway)
			return true
		}
		if strings.HasSuffix(r.URL.Path, "/efetch.fcgi") {
			fetches.Add(1)
			if ids := r.URL.Query().Get("id"); ids != "10711858,31194879" {
				t.Errorf("PubMed asked for %q", ids)
			}
		}
		return false
	}
	got, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, "10711858 PMID:31194879 10711858", 0)
	if err != nil || got.Added != 2 || conversions.Load() != 0 || fetches.Load() != 1 {
		t.Fatalf("added %d, converter %d, PubMed %d, error %v", got.Added, conversions.Load(), fetches.Load(), err)
	}
	for _, id := range []string{"PMC6564081", trialDOI} {
		if _, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, id, 0); err == nil {
			t.Errorf("%s skipped a failed conversion", id)
		}
	}
}

// Once the first response uses up the budget, only requests already
// started can finish. Everything else stays available for the next pass.
func TestReferenceChecksRespectTheStartBudget(t *testing.T) {
	w := newCheckWorld(t)
	chk, err := w.s.checker(t.Context(), w.dan.ID, addBudget)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	chk.now = func() time.Time {
		if requests.Load() == 0 {
			return chk.until.Add(-time.Second)
		}
		return chk.until
	}
	w.hook = func(rw http.ResponseWriter, r *http.Request) bool {
		requests.Add(1)
		rw.WriteHeader(http.StatusBadGateway)
		return true
	}
	items := make([]csl.Item, 20)
	for i := range items {
		items[i] = csl.Item{Type: "article-journal", DOI: fmt.Sprintf("10.1234/part%d", i)}
	}
	got := chk.many(t.Context(), items, nil)
	attempted := 0
	for i, c := range got {
		if c.id.value != items[i].DOI {
			t.Fatalf("record %d checked as %s", i, c.id.value)
		}
		if c.state == "" {
			continue
		}
		if c.state != checkUnreachable || c.source != "Crossref" {
			t.Fatalf("record %d: %+v", i, c)
		}
		attempted++
	}
	if attempted < 1 || attempted > 4 || attempted != int(requests.Load()) {
		t.Fatalf("attempted %d records with %d requests", attempted, requests.Load())
	}
}

// The PubMed record still takes priority when the same paper is named
// by several identifiers. Each source's rows retain their original order.
func TestPasteMixedIdentifiersKeepsTheOfficialRecord(t *testing.T) {
	w := newCheckWorld(t)
	hook := w.hook
	var conversions atomic.Int32
	w.hook = func(rw http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasPrefix(r.URL.Path, "/idconv"):
			conversions.Add(1)
			switch r.URL.Query().Get("idtype") {
			case "pmcid":
				fmt.Fprint(rw, `{"status":"ok","records":[{"requested-id":"PMC6564081","pmid":31194879}]}`)
			case "doi":
				fmt.Fprint(rw, `{"status":"ok","records":[{"requested-id":"10.1056/nejmoa2034577","pmid":33301246}]}`)
			default:
				t.Error("attempted to convert a PMID")
				rw.WriteHeader(http.StatusBadGateway)
			}
			return true
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi"):
			if got := r.URL.Query().Get("id"); got != "10711858,31194879,33301246" {
				t.Errorf("PubMed asked for %q", got)
			}
		case r.URL.Path == "/api/books":
			body, err := os.ReadFile("../ncbi/testdata/openlibrary-isbn.json")
			if err != nil {
				t.Error(err)
			}
			_, _ = rw.Write(body)
			return true
		}
		return hook(rw, r)
	}
	text := "10711858 PMC6564081 31194879 " + trialDOI + " " + thesisDOI + " arXiv:1706.03762 9780262033848"
	got, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, text, 0)
	if err != nil || conversions.Load() != 2 || got.Added != 5 || len(got.Problems) != 1 || got.Problems[0] != "PMID 33301246: not in PubMed" {
		t.Fatalf("conversions %d, import %+v, error %v", conversions.Load(), got, err)
	}
	checkRetry(t, got, trialDOI)
	if len(got.Recent) != 5 {
		t.Fatalf("new records %+v", got.Recent)
	}
	for i, source := range []string{"PubMed", "PubMed", "DataCite", "arXiv", "Open Library"} {
		rec, err := w.s.Get(t.Context(), w.dan, w.personal, got.IDs[i])
		if err != nil || rec.Check.State != checkVerified || rec.Check.Source != source {
			t.Errorf("record %d: source %q, check %q, error %v", i, rec.Check.Source, rec.Check.State, err)
		}
		if got.Recent[i].ID != got.IDs[i] || got.Recent[i].Title != strings.TrimSpace(stripMarkup(rec.CSL.Title)) {
			t.Errorf("record %d was reported as %+v", i, got.Recent[i])
		}
	}
}

// The report previews only new records, in the order they were stored.
func TestReferenceRecentSkipsDuplicatesAndStopsAtFive(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	entry := func(i int) string {
		return fmt.Sprintf("TY  - JOUR\nTI  - Annual survey number %d\nER  - \n\n", i)
	}
	importFile := func(raw string) Imported {
		t.Helper()
		out, err := w.s.ImportFile(ctx, w.dan, w.personal, "survey.ris", []byte(raw), ImportOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	importFile(entry(0))
	raw := entry(0) + entry(1) + entry(1)
	for i := 2; i <= 7; i++ {
		raw += entry(i)
	}
	got := importFile(raw)
	if got.Added != 7 || got.Duplicates != 2 || len(got.IDs) != 7 || len(got.Recent) != 5 {
		t.Fatalf("report %+v", got)
	}
	for i, r := range got.Recent {
		if r.ID != got.IDs[i] || r.Title != fmt.Sprintf("Annual survey number %d", i+1) {
			t.Errorf("record %d: %+v", i, r)
		}
	}
}

// A long wait at either slower service must leave room for the rest.
// Hold all four lookups until we can see which sources got a worker.
func TestReferenceSourceCapacity(t *testing.T) {
	ids := []ident{
		{"ISBN", "1"}, {"ISBN", "2"}, {"arXiv", "1"}, {"arXiv", "2"},
		{"DOI", "1"}, {"DOI", "2"}, {"DOI", "3"}, {"DOI", "1"}, {}, {},
	}
	in := make(chan string, len(ids))
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runLookups(t.Context(), ids, func(id ident, at []int) bool {
			in <- id.kind
			if id == (ident{"DOI", "1"}) && (len(at) != 2 || at[0] != 4 || at[1] != 7) {
				t.Errorf("DOI rows %v", at)
			}
			<-release
			return true
		})
	}()
	got := map[string]int{}
	timeout := time.After(3 * time.Second)
	for range 4 {
		select {
		case kind := <-in:
			got[kind]++
		case <-timeout:
			close(release)
			<-done
			t.Fatalf("sources started: %v", got)
		}
	}
	close(release)
	<-done
	if got["ISBN"] != 1 || got["arXiv"] != 1 || got["DOI"] != 2 {
		t.Errorf("sources started: %v", got)
	}
	if len(in) != 5 {
		t.Errorf("got %d requests, want nine including two separate title searches", 4+len(in))
	}
}

// Hold the first reply until another lookup starts. Finishing the later
// records first must not reorder either the saved records or the problems.
func TestPasteRegistryChecksOverlapInOrder(t *testing.T) {
	w := newWorld(t)
	next := make(chan struct{})
	var active, peak, arrived atomic.Int32
	w.hook = func(rw http.ResponseWriter, r *http.Request) bool {
		doi, ok := strings.CutPrefix(r.URL.Path, "/works/")
		if !ok {
			return false
		}
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		switch arrived.Add(1) {
		case 1:
			select {
			case <-next:
			case <-time.After(2 * time.Second):
				t.Error("second lookup waited for the first answer")
			}
		case 2:
			close(next)
		}
		doi, _, _ = strings.Cut(doi, "/transform/")
		switch doi {
		case "10.1234/missing":
			http.NotFound(rw, r)
			return true
		case "10.1234/busy":
			rw.WriteHeader(http.StatusBadGateway)
			return true
		}
		fmt.Fprintf(rw, `{"DOI":%q,"title":%q,"type":"journal-article"}`, doi, "Research paper "+doi)
		return true
	}
	got, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, "10.1234/first 10.1234/missing 10.1234/last 10.1234/busy", 0)
	if err != nil || got.Added != 2 || peak.Load() < 2 || len(got.Problems) != 2 || got.Problems[0] != "10.1234/missing: not found" || !strings.HasPrefix(got.Problems[1], "10.1234/busy: Crossref") {
		t.Fatalf("import %+v, concurrent requests %d, error %v", got, peak.Load(), err)
	}
	checkRetry(t, got, "10.1234/missing", "10.1234/busy")
	for i, want := range []string{"10.1234/first", "10.1234/last"} {
		rec, err := w.s.Get(t.Context(), w.dan, w.personal, got.IDs[i])
		if err != nil || rec.CSL.DOI != want {
			t.Errorf("record %d has DOI %q, want %q, error %v", i, rec.CSL.DOI, want, err)
		}
	}
}
