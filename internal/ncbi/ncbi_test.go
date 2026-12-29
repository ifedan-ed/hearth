package ncbi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The fixtures in testdata are real answers recorded on 2026-11-24 from
// eutils.ncbi.nlm.nih.gov, pmc.ncbi.nlm.nih.gov's ID converter and
// api.crossref.org (public records: Cochrane review PMID 31194879,
// GenBank 2013 PMC3531190, the BNT162b2 trial DOI 10.1056/NEJMoa2034577).

// fake is a stand-in for the three services, answering from testdata.
type fake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	paths []string // every request's path and query, in order
	// hook may answer a request itself (true when it did).
	hook func(w http.ResponseWriter, r *http.Request) bool
	// keys are people's own NCBI keys (the KeyStore).
	keys map[int64]string
	svc  *Service
}

func (f *fake) PersonalKey(_ context.Context, id int64) (string, error) { return f.keys[id], nil }

func newFake(t *testing.T) (*fake, *Client) {
	t.Helper()
	f := &fake{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path+"?"+r.URL.RawQuery)
		hook := f.hook
		f.mu.Unlock()
		if hook != nil && hook(w, r) {
			return
		}
		q := r.URL.Query()
		file := ""
		switch {
		case strings.HasSuffix(r.URL.Path, "/esearch.fcgi"):
			file = "esearch.json"
			if strings.Contains(q.Get("term"), "zzqq") {
				file = "esearch-empty.json"
			}
		case strings.HasSuffix(r.URL.Path, "/esummary.fcgi"):
			file = "esummary.json"
		case strings.HasSuffix(r.URL.Path, "/espell.fcgi"):
			file = "espell-none.xml"
			if strings.Contains(q.Get("term"), "rheumatik") {
				file = "espell.xml"
			}
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi") && q.Get("db") == "pubmed":
			file = "efetch.xml"
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi") && q.Get("db") == "pmc":
			file = map[string]string{"3531190": "pmc.xml", "6564081": "pmc-closed.xml"}[q.Get("id")]
		case strings.HasPrefix(r.URL.Path, "/idconv"):
			file = map[string]string{"pmid": "idconv-pmid.json", "pmcid": "idconv-pmc.json"}[q.Get("idtype")]
		case strings.Contains(r.URL.Path, "/works/10.1056"):
			file = "crossref-csl.json"
		}
		if file == "" {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Errorf("fixture %s: %v", file, err)
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(f.srv.Close)
	svc, err := New(Config{Tool: "hearth-test", Email: "library@example.org", APIKey: "secret-key", CrossrefMailto: "library@example.org",
		EutilsURL: f.srv.URL + "/eutils", IDConvURL: f.srv.URL + "/idconv/", CrossrefURL: f.srv.URL, AllowPrivate: true,
		NCBILimiter: noWait{}, CrossrefLimiter: noWait{}, Keys: f, PersonalLimiter: func(string) Limiter { return noWait{} }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	c, err := svc.For(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

type noWait struct{}

func (noWait) Wait(context.Context) error { return nil }

func (f *fake) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

func TestSearchSendsWhatNCBIAsksAndTheFilters(t *testing.T) {
	f, c := newFake(t)
	hits, err := c.Search(context.Background(), Query{Terms: "asthma children inhaled corticosteroids", FromYear: 2015,
		Types: []string{"Systematic Review", "Meta-Analysis"}, FreeFullText: true, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if hits.Total != 5104 || len(hits.PMIDs) != 5 || hits.PMIDs[0] != "31194879" {
		t.Fatalf("hits %+v", hits)
	}
	req := f.requests()[0]
	for _, want := range []string{"tool=hearth-test", "email=library%40example.org", "api_key=secret-key", "retmax=5",
		"sort=relevance", "mindate=2015", "maxdate=3000", "datetype=pdat", "%22Systematic+Review%22%5Bpt%5D+OR+%22Meta-Analysis%22%5Bpt%5D",
		"free+full+text%5Bsb%5D"} {
		if !strings.Contains(req, want) {
			t.Errorf("request %q lacks %q", req, want)
		}
	}
	none, err := c.Search(context.Background(), Query{Terms: "zzqqxxnotaword123"})
	if err != nil || none.Total != 0 || len(none.PMIDs) != 0 {
		t.Fatalf("empty search %+v %v", none, err)
	}
	if blank, err := c.Search(context.Background(), Query{Terms: "  "}); err != nil || blank.Total != 0 || len(f.requests()) != 2 {
		t.Fatalf("a blank search asked PubMed: %+v %v", blank, err)
	}
}

func TestSpellSuggestsACorrection(t *testing.T) {
	f, c := newFake(t)
	got, err := c.Spell(context.Background(), "rheumatik hart desease childen")
	if err != nil || got != "rheumatic heart disease children" {
		t.Fatalf("spell %q %v", got, err)
	}
	req := f.requests()[0]
	for _, want := range []string{"/espell.fcgi", "db=pubmed", "tool=hearth-test", "api_key=secret-key"} {
		if !strings.Contains(req, want) {
			t.Errorf("request %q lacks %q", req, want)
		}
	}
	// Nothing to correct, and blank terms (not asked at all).
	if got, err := c.Spell(context.Background(), "asthma children"); err != nil || got != "" {
		t.Fatalf("no correction %q %v", got, err)
	}
	if got, err := c.Spell(context.Background(), "  "); err != nil || got != "" || len(f.requests()) != 2 {
		t.Fatalf("blank %q %v", got, err)
	}
	// A correction that only changes case is none.
	if got, _ := parseSpell([]byte(`<eSpellResult><CorrectedQuery>Asthma  Children</CorrectedQuery></eSpellResult>`), "asthma children"); got != "" {
		t.Fatalf("case only %q", got)
	}
	if _, err := parseSpell([]byte("not xml <"), "x"); err == nil {
		t.Fatal("junk read as an answer")
	}
}

func TestSummariesInOrderWithIdentifiers(t *testing.T) {
	_, c := newFake(t)
	got, err := c.Summaries(context.Background(), []string{"38227870", "31194879", "nonsense", "31194879"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].PMID != "38227870" || got[1].PMID != "31194879" {
		t.Fatalf("order or count: %+v", got)
	}
	s := got[1]
	if s.DOI != "10.1002/14651858.cd010126.pub2" || s.PMCID != "PMC6564081" || s.Year != 2019 || s.Journal != "Cochrane Database Syst Rev" ||
		len(s.Authors) != 4 || s.Authors[0] != "Axelsson I" {
		t.Fatalf("summary %+v", s)
	}
	it := s.CSL()
	if it.Author[0].Family != "Axelsson" || it.Author[0].Given != "I" || it.Year() != 2019 || it.Title[len(it.Title)-1] == '.' {
		t.Fatalf("csl %+v", it)
	}
}

func TestRecordsInFull(t *testing.T) {
	_, c := newFake(t)
	rs, err := c.Records(context.Background(), []string{"31194879", "10711858"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 {
		t.Fatalf("%d records", len(rs))
	}
	r := rs[0]
	it := r.CSL
	if r.PMID != "31194879" || r.PMCID != "PMC6564081" || r.DOI != "10.1002/14651858.cd010126.pub2" {
		t.Fatalf("ids %+v", r)
	}
	if it.Type != "article-journal" || !strings.HasPrefix(it.Title, "Inhaled corticosteroids in children") || strings.HasSuffix(it.Title, ".") ||
		it.ContainerTitle != "The Cochrane Database of Systematic Reviews" || it.ContainerTitleShort != "Cochrane Database Syst Rev" ||
		it.Volume != "6" || it.Issue != "6" || it.Page != "CD010126" || it.ISSN != "1469-493X" {
		t.Fatalf("citation %+v", it)
	}
	if len(it.Author) != 4 || it.Author[0].Family != "Axelsson" || it.Author[0].Given != "Inge" || it.Author[2].Given != "Sílvio Om" {
		t.Fatalf("authors %+v", it.Author)
	}
	if d := it.Issued.DateParts[0]; len(d) != 3 || d[0] != 2019 || d[1] != 6 || d[2] != 10 {
		t.Fatalf("date %v", d)
	}
	if !strings.HasPrefix(r.Abstract, "BACKGROUND: Inhaled corticosteroids") || !strings.Contains(r.Abstract, "\nOBJECTIVES: ") {
		t.Fatalf("abstract %q", r.Abstract[:80])
	}
	if len(r.MeSH) == 0 || len(r.PubTypes) == 0 {
		t.Fatalf("mesh %v types %v", r.MeSH, r.PubTypes)
	}
	if _, err := c.Record(context.Background(), "abc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a bad PMID: %v", err)
	}
}

func TestFullTextOpenAndClosed(t *testing.T) {
	_, c := newFake(t)
	ft, err := c.FullText(context.Background(), "PMC3531190")
	if err != nil {
		t.Fatal(err)
	}
	if ft.PMCID != "PMC3531190" || ft.PMID != "23193287" || ft.DOI != "10.1093/nar/gks1195" || ft.Title != "GenBank" ||
		!strings.Contains(ft.License, "creativecommons.org/licenses/by-nc/3.0") {
		t.Fatalf("meta %+v", ft)
	}
	if ft.Sections[0].Heading != "INTRODUCTION" || !strings.HasPrefix(ft.Sections[0].Paragraphs[0], "GenBank (1) is a comprehensive") {
		t.Fatalf("first section %+v", ft.Sections[0])
	}
	var sub bool
	for _, s := range ft.Sections {
		if s.Heading == "RECENT DEVELOPMENTS / Submission portal" {
			sub = true
		}
	}
	if !sub || !strings.Contains(ft.Text(), "\n\nINTRODUCTION\n") {
		t.Fatalf("sub-sections not joined: %+v", ft.Sections[:3])
	}
	if _, err := c.FullText(context.Background(), "PMC6564081"); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("a closed article: %v", err)
	}
	if _, err := c.FullText(context.Background(), "12345"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no PMC id: %v", err)
	}
}

func TestConvertAndIdentifiers(t *testing.T) {
	_, c := newFake(t)
	got, err := c.Convert(context.Background(), []IDs{{PMID: "23193287"}, {PMCID: "PMC3531190"}, {PMID: "31194879"}})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != (IDs{PMID: "23193287", PMCID: "PMC3531190", DOI: "10.1093/nar/gks1195"}) || got[1].PMID != "23193287" ||
		got[2].DOI != "10.1002/14651858.cd010126.pub2" {
		t.Fatalf("converted %+v", got)
	}
	cases := map[string]string{
		"https://doi.org/10.1056/NEJMoa2034577.": "10.1056/nejmoa2034577",
		"doi:10.1093/nar/gks1195":                "10.1093/nar/gks1195",
		"10.1000/a%2Fb":                          "10.1000/a/b",
		"not a doi":                              "",
	}
	for in, want := range cases {
		if got := NormalizeDOI(in); got != want {
			t.Errorf("NormalizeDOI(%q) = %q", in, got)
		}
	}
	if p, ok := ParsePMID("PMID: 31194879"); !ok || p != "31194879" {
		t.Error("PMID")
	}
	if _, ok := ParsePMID("1234567890"); ok {
		t.Error("a ten-digit PMID")
	}
	if p, ok := ParsePMCID("https://pmc.ncbi.nlm.nih.gov/articles/PMC3531190/"); !ok || p != "PMC3531190" {
		t.Error("PMCID")
	}
	ids, rest := FindList("31194879, PMC3531190\n10.1056/NEJMoa2034577; 31194879 rubbish")
	if len(ids) != 3 || ids[0].PMID != "31194879" || ids[1].PMCID != "PMC3531190" || ids[2].DOI != "10.1056/nejmoa2034577" || len(rest) != 1 || rest[0] != "rubbish" {
		t.Fatalf("list %+v rest %v", ids, rest)
	}
	found := FindIDs("Published as doi: 10.1093/nar/gks1195. PMID: 23193287")
	if len(found) != 2 || found[0].DOI != "10.1093/nar/gks1195" || found[1].PMID != "23193287" {
		t.Fatalf("in text %+v", found)
	}
}

func TestDOIAtCrossref(t *testing.T) {
	f, c := newFake(t)
	it, err := c.DOI(context.Background(), "https://doi.org/10.1056/NEJMoa2034577")
	if err != nil {
		t.Fatal(err)
	}
	if it.Title != "Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine" || it.ContainerTitle != "New England Journal of Medicine" ||
		it.Volume != "383" || it.Page != "2603-2615" || it.DOI != "10.1056/nejmoa2034577" || len(it.Author) < 10 || it.Author[0].Family != "Polack" {
		t.Fatalf("item %+v", it)
	}
	if _, ok := it.Extra["reference"]; ok {
		t.Fatal("Crossref's reference list was kept")
	}
	if !strings.Contains(f.requests()[0], "mailto=library%40example.org") {
		t.Fatalf("no mailto: %v", f.requests())
	}
	if _, err := c.DOI(context.Background(), "10.9999/none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown DOI: %v", err)
	}
}

// memCache is a Cache in memory.
type memCache struct {
	mu   sync.Mutex
	m    map[string][]byte
	keys []string
}

func (m *memCache) Get(_ context.Context, k string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.m[k]
	return b, ok
}
func (m *memCache) Set(_ context.Context, k string, v []byte, _ time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string][]byte{}
	}
	m.m[k] = v
	m.keys = append(m.keys, k)
}

// TestSpellFailureNotKept: ESpell answers its own failure with 200 and an
// ERROR element (NCBI, 2026-12-10). That is an error, not "no
// correction", and it is not cached: once the speller is back, the same
// terms are asked again and corrected.
func TestSpellFailureNotKept(t *testing.T) {
	f, c := newFake(t)
	mc := &memCache{}
	c.Service.cache = mc
	var down atomic.Bool
	down.Store(true)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if !down.Load() || !strings.HasSuffix(r.URL.Path, "/espell.fcgi") {
			return false
		}
		_, _ = w.Write([]byte(`<?xml version="1.0"?>
<eSpellResult><Database/><Query/><CorrectedQuery/><SpelledQuery/>
	<ERROR>Couldn&apos;t resolve #PubmedSpellSrv, the address table is empty.</ERROR>
</eSpellResult>`))
		return true
	}
	if got, err := c.Spell(context.Background(), "rheumatik hart desease childen"); err == nil || got != "" || !strings.Contains(err.Error(), "address table is empty") {
		t.Fatalf("a failed speller: %q %v", got, err)
	}
	down.Store(false)
	if got, err := c.Spell(context.Background(), "rheumatik hart desease childen"); err != nil || got != "rheumatic heart disease children" {
		t.Fatalf("the speller back: %q %v", got, err)
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("%d requests: the failure was kept", n)
	}
	// The good answer is kept.
	if _, err := c.Spell(context.Background(), "rheumatik hart desease childen"); err != nil || len(f.requests()) != 2 {
		t.Fatalf("the correction was not kept: %d requests, %v", len(f.requests()), err)
	}
}

func TestCacheAndKeyKeptOut(t *testing.T) {
	f, c := newFake(t)
	mc := &memCache{}
	c.Service.cache = mc
	for range 3 {
		if _, err := c.Search(context.Background(), Query{Terms: "asthma"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("%d requests for one search asked three times", n)
	}
	for _, k := range mc.keys {
		if strings.Contains(k, "secret") {
			t.Fatal("the API key is in a cache key")
		}
	}
	if cacheKey("a?x=1&api_key=k1&y=2") != cacheKey("a?x=1&api_key=k2&y=2") {
		t.Fatal("the key changes the cache key")
	}
}

func TestSlowsDownWhenAskedThenGivesUp(t *testing.T) {
	f, c := newFake(t)
	var n atomic.Int32
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		switch n.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		case 2:
			_, _ = w.Write([]byte(`{"error":"API rate limit exceeded","count":"11"}`))
			return true
		}
		return false
	}
	start := time.Now()
	hits, err := c.Search(context.Background(), Query{Terms: "asthma"})
	if err != nil || hits.Total != 5104 || n.Load() != 3 {
		t.Fatalf("after two refusals: %+v %v (%d calls)", hits, err, n.Load())
	}
	if time.Since(start) < 400*time.Millisecond {
		t.Fatal("did not wait after the rate-limit answer")
	}
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	if _, err := c.Search(context.Background(), Query{Terms: "other"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("always busy: %v", err)
	}
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		_, _ = w.Write([]byte(`{"error":"API key invalid","api-key":"x","type":"invalid"}`))
		return true
	}
	_, err = c.Search(context.Background(), Query{Terms: "third"})
	var e *Error
	if !errors.As(err, &e) || e.Message != "API key invalid" || e.Service != "PubMed" {
		t.Fatalf("a refused key: %v", err)
	}
}

// An answer cut off on the way (the connection dropped mid-body, as
// NCBI's servers now and then do) is asked for again: every call is a GET.
// Before, the person saw "PubMed answered 200: the answer was cut off"
// (references.spec on GitHub, 2026-12-01).
func TestCutOffAnswerAskedAgain(t *testing.T) {
	f, c := newFake(t)
	var n atomic.Int32
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if n.Add(1) > 1 {
			return false
		}
		// Promise more than is sent, then drop the connection.
		w.Header().Set("Content-Length", "100000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"header":`))
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
		return true
	}
	hits, err := c.Search(context.Background(), Query{Terms: "asthma"})
	if err != nil || hits.Total != 5104 || n.Load() != 2 {
		t.Fatalf("after a cut-off answer: %+v %v (%d calls)", hits, err, n.Load())
	}
	// Always cut off: given up, as busy, after the usual retries.
	n.Store(-100)
	if _, err := c.Search(context.Background(), Query{Terms: "other"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("always cut off: %v", err)
	}
}

func TestLimiterPacesEveryRequest(t *testing.T) {
	_, c := newFake(t)
	var waits atomic.Int32
	c.ncbiLimit = countWait{&waits}
	_, _ = c.Search(context.Background(), Query{Terms: "asthma"})
	_, _ = c.Records(context.Background(), []string{"31194879"})
	_, _ = c.Convert(context.Background(), []IDs{{PMID: "23193287"}})
	if waits.Load() != 3 {
		t.Fatalf("%d waits for three requests", waits.Load())
	}
	if NCBIRate(false) != 3 || NCBIRate(true) != 10 {
		t.Fatal("NCBI's rates")
	}
}

type countWait struct{ n *atomic.Int32 }

func (c countWait) Wait(context.Context) error { c.n.Add(1); return nil }

func TestPrivateAddressesRefusedOutsideTests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	svc, _ := New(Config{Tool: "t", EutilsURL: srv.URL, NCBILimiter: noWait{}})
	c, _ := svc.For(context.Background(), 0)
	_, err := c.Search(context.Background(), Query{Terms: "x"})
	if err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatalf("reached a local address: %v", err)
	}
	if _, err := New(Config{}); err == nil {
		t.Fatal("no tool name accepted")
	}
}

// TestLive asks the real services once, when the network reaches them
// (skipped otherwise, and in -short runs).
func TestLive(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	conn, err := net.DialTimeout("tcp", "eutils.ncbi.nlm.nih.gov:443", 3*time.Second)
	if err != nil {
		t.Skip("no network: ", err)
	}
	conn.Close()
	svc, err := New(Config{Tool: "hearth-test"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := svc.For(context.Background(), 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hits, err := c.Search(ctx, Query{Terms: "GenBank[ti] AND 2013[dp] AND Nucleic Acids Res[ta]", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range hits.PMIDs {
		found = found || id == "23193287"
	}
	if !found {
		t.Fatalf("GenBank 2013 not found: %+v", hits)
	}
	r, err := c.Record(ctx, "23193287")
	if err != nil || r.PMCID != "PMC3531190" || r.CSL.Year() != 2013 {
		t.Fatalf("record %+v %v", r, err)
	}
	it, err := c.DOI(ctx, "10.1093/nar/gks1195")
	if err != nil || !strings.EqualFold(it.Title, "GenBank") {
		t.Fatalf("crossref %+v %v", it, err)
	}
}

// TestWhichKey: a person's own key when they set one, else the
// deployment's; each key with its own pace; a refused personal key fails
// that person's lookups and is never replaced by the deployment's; a
// key is checked when saved.
func TestWhichKey(t *testing.T) {
	f, deployment := newFake(t)
	f.keys = map[int64]string{7: "mine-key", 8: "revoked-key"}
	var paced []string
	f.svc.cfg.PersonalLimiter = func(k string) Limiter { paced = append(paced, k); return noWait{} }
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("api_key") == "revoked-key" {
			// NCBI's own answer: 400 with the reason as JSON.
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"API key invalid","api-key":"revoked-key","type":"invalid"}`))
			return true
		}
		return false
	}
	ctx := context.Background()
	if k, own := deployment.HasKey(); !k || own {
		t.Fatal("nobody in particular: the deployment's key")
	}
	mine, err := f.svc.For(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if k, own := mine.HasKey(); !k || !own {
		t.Fatal("person 7 has their own key")
	}
	if _, err := mine.Search(ctx, Query{Terms: "asthma"}); err != nil {
		t.Fatal(err)
	}
	other, _ := f.svc.For(ctx, 9) // no key of their own
	if _, err := other.Search(ctx, Query{Terms: "asthma children"}); err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if !strings.Contains(reqs[0], "api_key=mine-key") || !strings.Contains(reqs[1], "api_key=secret-key") {
		t.Fatalf("keys sent: %v", reqs)
	}
	if len(paced) != 1 || paced[0] != "mine-key" {
		t.Fatalf("person 7's key not paced on its own: %v", paced)
	}
	// A revoked key fails, once, with the reason; no second request with
	// another key.
	revoked, _ := f.svc.For(ctx, 8)
	before := len(f.requests())
	if _, err := revoked.Search(ctx, Query{Terms: "growth"}); !errors.Is(err, ErrPersonalKey) {
		t.Fatalf("a revoked key: %v", err)
	}
	if n := len(f.requests()) - before; n != 1 {
		t.Fatalf("%d requests for a revoked key", n)
	}
	// Checking a key on saving it.
	if err := f.svc.CheckKey(ctx, "revoked-key"); !errors.Is(err, ErrKeyRefused) {
		t.Fatalf("check of a bad key: %v", err)
	}
	if err := f.svc.CheckKey(ctx, "mine-key"); err != nil {
		t.Fatalf("check of a good key: %v", err)
	}
	// Without a deployment key or one's own: no key, NCBI's 3 a second.
	plain, _ := New(Config{Tool: "t", AllowPrivate: true})
	pc, _ := plain.For(ctx, 1)
	if k, _ := pc.HasKey(); k {
		t.Fatal("a key from nowhere")
	}
}

// PubMed answers a search it failed with 200 and an ERROR: asked again, and
// busy when it goes on; never an empty list.
func TestASearchPubMedFailedIsNotAnEmptyOne(t *testing.T) {
	f, c := newFake(t)
	var n atomic.Int32
	failed := []byte(`{"header":{"type":"esearch","version":"0.3"},"esearchresult":{"ERROR":"Search Backend failed: read failed"}}`)
	f.hook = func(w http.ResponseWriter, _ *http.Request) bool {
		if n.Add(1) > 1 {
			return false
		}
		_, _ = w.Write(failed)
		return true
	}
	if hits, err := c.Search(context.Background(), Query{Terms: "asthma"}); err != nil || hits.Total != 5104 || n.Load() != 2 {
		t.Fatalf("after one failure: %+v %v (%d calls)", hits, err, n.Load())
	}
	f.hook = func(w http.ResponseWriter, _ *http.Request) bool { _, _ = w.Write(failed); return true }
	if hits, err := c.Search(context.Background(), Query{Terms: "other"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("always failing: %+v %v", hits, err)
	}
}
