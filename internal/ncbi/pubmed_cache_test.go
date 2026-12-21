package ncbi

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestPubMedCacheRetry(t *testing.T) {
	for name, broken := range map[string]string{
		"truncated":      "<PubmedArticleSet><PubmedArticle>",
		"wrong document": "<html><body>Unavailable</body></html>",
		"failed":         "<PubmedArticleSet><ERROR>Unavailable</ERROR></PubmedArticleSet>",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f, c := newFake(t)
			m := &memCache{}
			c.cache = m
			var attempts atomic.Int32
			f.hook = func(w http.ResponseWriter, _ *http.Request) bool {
				if attempts.Add(1) > 1 {
					return false
				}
				_, _ = w.Write([]byte(broken))
				return true
			}
			const id = "31194879"
			if _, err := c.Records(ctx, []string{id}); err == nil || len(m.keys) != 0 || attempts.Load() != 1 {
				t.Fatalf("bad reply: error %v, %d writes, %d requests", err, len(m.keys), attempts.Load())
			}
			for range 2 {
				r, err := c.Record(ctx, id)
				if err != nil || r.PMID != id || r.Abstract == "" {
					t.Fatalf("retry: %v", err)
				}
			}
			if len(m.keys) != 1 || attempts.Load() != 2 {
				t.Fatalf("wanted only the successful answer cached: %d writes, %d requests", len(m.keys), attempts.Load())
			}
		})
	}
}

func TestPubMedCacheRepairsOldEntry(t *testing.T) {
	f, c := newFake(t)
	m := &memCache{}
	c.cache = m
	for i := range 3 {
		r, err := c.Record(context.Background(), "31194879")
		if err != nil || r.Abstract == "" {
			t.Fatalf("lookup %d: %v", i, err)
		}
		if i == 0 {
			// A broken 200 reply kept by a previous version.
			m.m[m.keys[0]] = []byte("<html>Unavailable</html>")
		}
	}
	if len(m.keys) != 2 || len(f.requests()) != 2 {
		t.Fatalf("wanted one repair: %d writes, %d requests", len(m.keys), len(f.requests()))
	}
}

func TestPubMedCacheEmptySet(t *testing.T) {
	f, c := newFake(t)
	c.cache = &memCache{}
	f.hook = func(w http.ResponseWriter, _ *http.Request) bool {
		_, _ = w.Write([]byte("<PubmedArticleSet/>"))
		return true
	}
	for range 2 {
		got, err := c.Records(context.Background(), []string{"1"})
		if err != nil || len(got) != 0 {
			t.Fatalf("empty answer: %d papers, %v", len(got), err)
		}
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("%d requests, wanted one", n)
	}
}
