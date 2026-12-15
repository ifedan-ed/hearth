package literature

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"hearth/internal/copilot/tool"
	"hearth/internal/ncbi"
	"hearth/internal/preprints"
	"hearth/internal/references"
	"hearth/internal/secretbox"
	"hearth/internal/testenv"
)

// sources numbers what a call cites, as the Copilot's citation registry
// does (one number per kind and ref).
type sources struct {
	mu    sync.Mutex
	refs  []string
	links []string
}

func (s *sources) Number(_ context.Context, kind, ref, _, link, _ string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.refs {
		if r == kind+":"+ref {
			return i + 1, nil
		}
	}
	s.refs, s.links = append(s.refs, kind+":"+ref), append(s.links, link)
	return len(s.refs), nil
}

// world is the module against fake PubMed, Crossref, arXiv and Europe
// PMC servers (the recorded answers in internal/ncbi/testdata and
// internal/preprints/testdata), with References on a test database.
type world struct {
	mod      tool.Module
	refs     *references.Service
	dan, gus tool.Person
	calls    []string
	mu       sync.Mutex
}

func newWorld(t *testing.T) *world {
	t.Helper()
	pool := testenv.Postgres(t)
	ctx := context.Background()
	w := &world{}
	mk := func(name, kind string) tool.Person {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, kind, webauthn_handle) VALUES ($1, 'x', $2, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`, name, kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		p := tool.Person{ID: id, Username: name}
		p.Files.ID, p.Files.Username, p.Files.Guest = id, name, kind == "guest"
		return p
	}
	w.dan, w.gus = mk("dan", "user"), mk("gus", "guest")
	var team int64
	if err := pool.QueryRow(ctx, `INSERT INTO teams (name) VALUES ('Cardiology') RETURNING id`).Scan(&team); err != nil {
		t.Fatal(err)
	}
	for id, role := range map[int64]string{w.dan.ID: "owner", w.gus.ID: "member"} {
		if _, err := pool.Exec(ctx, `INSERT INTO team_members (team_id, user_id, role) VALUES ($1, $2, $3)`, team, id, role); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.calls = append(w.calls, r.URL.Path)
		w.mu.Unlock()
		q := r.URL.Query()
		file := ""
		switch {
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi") && q.Get("db") == "pmc":
			file = "../../../ncbi/testdata/pmc.xml"
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi"):
			file = "../../../ncbi/testdata/efetch.xml"
		case strings.HasSuffix(r.URL.Path, "/esearch.fcgi"):
			file = "../../../ncbi/testdata/esearch.json"
		case strings.HasSuffix(r.URL.Path, "/esummary.fcgi"):
			file = "../../../ncbi/testdata/esummary.json"
		case strings.HasPrefix(r.URL.Path, "/idconv"):
			if q.Get("idtype") == "pmid" {
				file = "../../../ncbi/testdata/idconv-pmid.json"
			} else {
				_, _ = rw.Write([]byte(`{"status":"ok","records":[{"requested-id":"` + q.Get("ids") + `","status":"error"}]}`))
				return
			}
		case strings.Contains(r.URL.Path, "/works/10.1056"):
			file = "../../../ncbi/testdata/crossref-csl.json"
		case strings.HasPrefix(r.URL.Path, "/arxiv"):
			file = "../../../preprints/testdata/arxiv.xml"
		case strings.HasPrefix(r.URL.Path, "/epmc"):
			file = "../../../preprints/testdata/europepmc.json"
		}
		if file == "" {
			http.NotFound(rw, r)
			return
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Error(err)
		}
		_, _ = rw.Write(b)
	}))
	t.Cleanup(srv.Close)
	lit, err := ncbi.New(ncbi.Config{Tool: "hearth-test", EutilsURL: srv.URL + "/eutils", IDConvURL: srv.URL + "/idconv/", CrossrefURL: srv.URL,
		DataCiteURL: srv.URL, OpenAlexURL: srv.URL, OpenLibraryURL: srv.URL, AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	w.refs = references.New(pool, nil, lit, nil, box, "https://hearth.example")
	pp := preprints.New(preprints.Config{ArxivURL: srv.URL + "/arxiv", EuropePMCURL: srv.URL + "/epmc", AllowPrivate: true})
	w.mod = Module(Deps{NCBI: lit, Preprints: pp, References: w.refs})
	if _, err := tool.NewRegistry(w.mod); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) tool(name string) *tool.Tool {
	for _, t := range w.mod.Tools {
		if t.Name == name {
			return t
		}
	}
	panic(name)
}

// run calls a read tool as p.
func (w *world) run(t *testing.T, p tool.Person, name string, args tool.Args, src *sources) (tool.Result, error) {
	t.Helper()
	return w.tool(name).Run(context.Background(), &tool.Call{Person: p, Args: args, Sources: src})
}

// TestLiteratureReads: PubMed's search numbers each paper with its
// PubMed link; a paper's abstract and its open full text are read;
// arXiv and preprint searches and a lookup by DOI, PMID or arXiv number
// each give numbered papers; a search again keeps the numbers.
func TestLiteratureReads(t *testing.T) {
	w := newWorld(t)
	src := &sources{}
	res, err := w.run(t, w.dan, "pubmed_search", tool.Args{"query": "asthma children inhaled"}, src)
	if err != nil || !strings.Contains(res.Text, "5104 papers match") || !strings.Contains(res.Text, "[1] Inhaled corticosteroids in children") ||
		src.links[0] != "https://pubmed.ncbi.nlm.nih.gov/31194879/" || res.Note != "3 found" {
		t.Fatalf("pubmed_search: %v\n%s", err, res.Text)
	}
	res, err = w.run(t, w.dan, "pubmed_read", tool.Args{"pmid": "31194879"}, src)
	if err != nil || !strings.HasPrefix(res.Text, "[1] ") || !strings.Contains(res.Text, "Abstract:") || res.Note != "abstract" {
		t.Fatalf("pubmed_read: %v\n%.600s", err, res.Text)
	}
	res, err = w.run(t, w.dan, "arxiv_search", tool.Args{"query": "rag"}, src)
	if err != nil || !strings.Contains(res.Text, "SAMPLE-ARXIV-ABSTRACT") || !strings.Contains(src.links[len(src.links)-1], "arxiv.org/abs/2401.01234v2") {
		t.Fatalf("arxiv_search: %v\n%s", err, res.Text)
	}
	res, err = w.run(t, w.dan, "preprint_search", tool.Args{"query": "rheumatic"}, src)
	if err != nil || !strings.Contains(res.Text, "medRxiv") || !strings.Contains(res.Text, "SAMPLE-PREPRINT-ABSTRACT") {
		t.Fatalf("preprint_search: %v\n%s", err, res.Text)
	}
	before := len(src.refs)
	res, err = w.run(t, w.dan, "paper_lookup", tool.Args{"id": "arXiv:2401.01234v2"}, src)
	if err != nil || len(src.refs) != before || !strings.Contains(res.Text, "Retrieval-Augmented") {
		t.Fatalf("lookup arXiv (numbered again?): %v %d %d\n%s", err, before, len(src.refs), res.Text)
	}
	res, err = w.run(t, w.dan, "paper_lookup", tool.Args{"id": "PMID: 31194879"}, src)
	if err != nil || !strings.HasPrefix(res.Text, "[1] ") {
		t.Fatalf("lookup PMID: %v\n%s", err, res.Text)
	}
	res, err = w.run(t, w.dan, "paper_lookup", tool.Args{"id": "https://doi.org/10.1056/NEJMoa2034577"}, src)
	if err != nil || !strings.Contains(res.Text, "DOI 10.1056") {
		t.Fatalf("lookup DOI: %v\n%s", err, res.Text)
	}
	if _, err := w.run(t, w.dan, "paper_lookup", tool.Args{"id": "not an id"}, src); err == nil {
		t.Fatal("a non-id was looked up")
	}
}

// TestSaveReferences: the proposal changes nothing; the confirmed run
// adds the papers to the person's library (PubMed's full record, arXiv's
// as an article), a second save adds nothing twice, and a guest who may
// only read the team's library is refused at the proposal.
func TestSaveReferences(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	save := w.tool("save_references")
	count := func(p tool.Person) int64 {
		libs, err := w.refs.Libraries(ctx, references.Actor{ID: p.ID, Username: p.Username, Guest: p.Files.Guest})
		if err != nil {
			t.Fatal(err)
		}
		return libs[0].Items
	}
	c := &tool.Call{Person: w.dan, Args: tool.Args{"ids": []any{"31194879", "arXiv:2401.01234v2"}}, Sources: &sources{}}
	prop, err := save.Propose(ctx, c)
	if err != nil || prop.Summary != "Save 2 papers to My library" || prop.Fields[1].Value != "31194879\n2401.01234v2" {
		t.Fatalf("proposal %+v %v", prop, err)
	}
	if n := count(w.dan); n != 0 {
		t.Fatalf("%d saved before the yes", n)
	}
	res, err := save.Run(ctx, c)
	if err != nil || res.Text != "Done: 2 added to My library, 0 already there." {
		t.Fatalf("save: %+v %v", res, err)
	}
	if n := count(w.dan); n != 2 {
		t.Fatalf("%d in the library", n)
	}
	res, err = save.Run(ctx, &tool.Call{Person: w.dan, Args: tool.Args{"ids": []any{"31194879"}}, Sources: &sources{}})
	if err != nil || !strings.Contains(res.Text, "0 added to My library, 1 already there") {
		t.Fatalf("again: %+v %v", res, err)
	}
	_, err = save.Propose(ctx, &tool.Call{Person: w.gus, Args: tool.Args{"ids": []any{"31194879"}, "library": "Cardiology"}, Sources: &sources{}})
	if msg, ok := tool.Refusal(err); !ok || !strings.Contains(msg, "may not add papers to Cardiology") {
		t.Fatalf("the guest: %v", err)
	}
	if _, err := save.Propose(ctx, &tool.Call{Person: w.dan, Args: tool.Args{"ids": []any{"31194879"}, "library": "Nope"}, Sources: &sources{}}); err == nil {
		t.Fatal("a library that does not exist")
	}
}

// TestSearchReferences: the person's own records are found by their
// words and numbered with their References page; a second person's
// library is not searched; an empty query is refused.
func TestSearchReferences(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	save := w.tool("save_references")
	if _, err := save.Run(ctx, &tool.Call{Person: w.dan, Args: tool.Args{"ids": []any{"31194879"}}, Sources: &sources{}}); err != nil {
		t.Fatal(err)
	}
	src := &sources{}
	res, err := w.run(t, w.dan, "search_references", tool.Args{"query": "corticosteroids"}, src)
	if err != nil || !strings.Contains(res.Text, "[1] Inhaled corticosteroids") || !strings.Contains(res.Text, "PMID 31194879") ||
		!strings.HasPrefix(src.links[0], "/references/") || !strings.Contains(src.links[0], "/r/") || res.Note != "1 found" {
		t.Fatalf("search_references: %v %v\n%s", err, src.links, res.Text)
	}
	res, err = w.run(t, w.gus, "search_references", tool.Args{"query": "corticosteroids"}, &sources{})
	if err != nil || res.Note != "nothing found" {
		t.Fatalf("another person's library was searched: %v\n%s", err, res.Text)
	}
	if _, err := w.run(t, w.dan, "search_references", tool.Args{"query": ""}, &sources{}); err == nil {
		t.Fatal("an empty query")
	}
}
