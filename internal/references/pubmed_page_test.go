package references

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/ncbi"
)

// Count all shared-cache and pacing operations, even when the shared
// cache misses. Adding a selection should need none of them.
type pageCounters struct {
	reads, writes, waits atomic.Int32
}

func (c *pageCounters) Get(context.Context, string) ([]byte, bool) {
	c.reads.Add(1)
	return nil, false
}

func (c *pageCounters) Set(context.Context, string, []byte, time.Duration) {
	c.writes.Add(1)
}

func (c *pageCounters) Wait(ctx context.Context) error {
	c.waits.Add(1)
	return ctx.Err()
}

func TestPubMedAddAfterAbstracts(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	body, err := os.ReadFile("../ncbi/testdata/efetch.xml")
	if err != nil {
		t.Fatal(err)
	}
	var requests, keys atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/efetch.fcgi" || r.URL.Query().Get("db") != "pubmed" {
			t.Errorf("unexpected lookup %s", r.URL.Path)
			http.NotFound(rw, r)
			return
		}
		requests.Add(1)
		_, _ = rw.Write(body)
	}))
	defer srv.Close()
	c := &pageCounters{}
	w.s.lit, err = ncbi.New(ncbi.Config{
		Tool: "hearth-test", EutilsURL: srv.URL, AllowPrivate: true,
		Cache: c, NCBILimiter: c,
		Keys: ncbi.KeyFunc(func(ctx context.Context, id int64) (string, error) {
			keys.Add(1)
			return w.s.PersonalKey(ctx, id)
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	collection, err := w.s.CreateCollection(ctx, w.personal, CollectionEdit{Name: "Reading"})
	if err != nil {
		t.Fatal(err)
	}
	const pmid = "31194879"
	start := time.Now()
	page, err := w.s.PubMedAbstracts(ctx, w.dan, []string{pmid, "10711858"})
	if err != nil || page[pmid] == "" {
		t.Fatalf("reading abstracts: %v, got %d abstracts", err, len(page))
	}
	t.Logf("abstracts %s", time.Since(start))
	var id int64
	for _, dest := range []int64{0, collection.ID} {
		start = time.Now()
		papers, err := w.s.AddFromPubMed(ctx, w.dan, w.personal, []string{pmid}, dest)
		t.Logf("add %s, cumulative efetch calls %d", time.Since(start), requests.Load())
		if err != nil || len(papers) != 1 || papers[0].PMID != pmid || papers[0].ID == 0 ||
			papers[0].Exists != (id != 0) || id != 0 && papers[0].ID != id {
			t.Fatalf("adding to collection %d: %+v, %v", dest, papers, err)
		}
		id = papers[0].ID
	}
	record, err := w.s.Get(ctx, w.dan, w.personal, id)
	if err != nil {
		t.Fatal(err)
	}
	if record.Check.State != checkVerified || record.Check.Source != "PubMed" ||
		record.CSL.PMID != pmid || record.CSL.Abstract != page[pmid] ||
		record.Extra["MeSH"] == "" || !slices.Contains(record.Collections, collection.ID) {
		t.Fatal("expected a full verified paper in the collection")
	}
	if _, err := w.s.AddFromPubMed(ctx, w.dan, w.teamLib, []string{pmid}, collection.ID); err == nil {
		t.Fatal("accepted a collection owned by another library")
	}
	if keys.Load() != 3 || requests.Load() != 1 || c.reads.Load() != 1 || c.writes.Load() != 1 || c.waits.Load() != 1 {
		t.Fatalf("personal key lookups %d, efetch %d, shared cache reads %d, writes %d, limiter waits %d",
			keys.Load(), requests.Load(), c.reads.Load(), c.writes.Load(), c.waits.Load())
	}
}
