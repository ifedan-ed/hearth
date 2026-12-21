package references

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/ncbi"
)

type retryCache map[string][]byte

func (c retryCache) Get(_ context.Context, key string) ([]byte, bool) {
	b, ok := c[key]
	return b, ok
}

func (c retryCache) Set(_ context.Context, key string, b []byte, _ time.Duration) {
	c[key] = b
}

func TestPubMedAbstractsRetryOnePaper(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	const body = `<PubmedArticleSet><PubmedArticle><MedlineCitation>
		<PMID>123</PMID><Article><ArticleTitle>Recovered paper</ArticleTitle>
		<Abstract><AbstractText>Recovered abstract</AbstractText></Abstract></Article>
	</MedlineCitation></PubmedArticle></PubmedArticleSet>`
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/efetch.fcgi" || r.URL.Query().Get("id") != "123" {
			t.Error("wanted a single-paper fetch")
			http.NotFound(rw, r)
			return
		}
		if requests.Add(1) == 1 {
			_, _ = rw.Write([]byte("<PubmedArticleSet><PubmedArticle>"))
			return
		}
		_, _ = rw.Write([]byte(body))
	}))
	defer srv.Close()
	cache := retryCache{}
	lit, err := ncbi.New(ncbi.Config{Tool: "hearth-test", EutilsURL: srv.URL, AllowPrivate: true, Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	w.s.lit = lit
	ids := []string{"123"}
	if _, err := w.s.PubMedAbstracts(ctx, w.dan, ids); err == nil || len(cache) != 0 {
		t.Fatalf("malformed page: %v, %d cache entries", err, len(cache))
	}
	for range 2 {
		page, err := w.s.PubMedAbstracts(ctx, w.dan, ids)
		if err != nil || page["123"] != "Recovered abstract" {
			t.Fatalf("retry: %v, %d abstracts", err, len(page))
		}
	}
	papers, err := w.s.AddFromPubMed(ctx, w.dan, w.personal, ids, 0)
	if err != nil || len(papers) != 1 || papers[0].PMID != "123" || papers[0].Exists {
		t.Fatalf("saving recovered paper: %+v, %v", papers, err)
	}
	if requests.Load() != 2 || len(cache) != 1 {
		t.Fatalf("expected one retry and one cache entry, got %d fetches and %d entries", requests.Load(), len(cache))
	}
}
