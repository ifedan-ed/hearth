package ncbi

import (
	"context"
	"errors"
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

// An answer that cannot be read is kept by none of the lookups, so the
// next question is asked anew and answered; "not open" and "not there"
// are answers, asked once.
func TestUnreadableAnswersNotKept(t *testing.T) {
	ctx := context.Background()
	_, full := newFake(t)
	_, reg := newRegistries(t, "key")
	for name, x := range map[string]struct {
		c    *Client
		want error
		ask  func(*Client) error
	}{
		"full text": {full, nil, func(c *Client) error { _, err := c.FullText(ctx, "PMC3531190"); return err }},
		"closed":    {full, ErrNotOpen, func(c *Client) error { _, err := c.FullText(ctx, "PMC6564081"); return err }},
		"summaries": {full, nil, func(c *Client) error { _, err := c.Summaries(ctx, []string{"31194879"}); return err }},
		"search":    {full, nil, func(c *Client) error { _, err := c.Search(ctx, Query{Terms: "asthma"}); return err }},
		"ids":       {full, nil, func(c *Client) error { _, err := c.Convert(ctx, []IDs{{PMID: "23193287"}}); return err }},
		"crossref":  {reg, nil, func(c *Client) error { _, err := c.DOI(ctx, "10.1056/nejmoa2034577"); return err }},
		"datacite":  {reg, nil, func(c *Client) error { _, err := c.DataCiteDOI(ctx, "10.83197/11742"); return err }},
		"isbn":      {reg, nil, func(c *Client) error { _, err := c.ISBN(ctx, "9780262033848"); return err }},
		"no isbn":   {reg, ErrNotFound, func(c *Client) error { _, err := c.ISBN(ctx, "9780306406157"); return err }},
		"openalex":  {reg, nil, func(c *Client) error { _, err := c.WorksByTitle(ctx, "BNT162b2"); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			m := &memCache{}
			x.c.cache = m
			if err := x.ask(x.c); !errors.Is(err, x.want) || len(m.keys) != 1 {
				t.Fatalf("a good answer: %v, kept %d times", err, len(m.keys))
			}
			key := m.keys[0]
			// A foreign page kept by an earlier version is asked for again,
			// once.
			m.m[key] = []byte("<html><body>Unavailable</body></html>")
			for range 2 {
				if err := x.ask(x.c); !errors.Is(err, x.want) {
					t.Fatalf("after a foreign page: %v", err)
				}
			}
			if len(m.keys) != 2 {
				t.Errorf("kept %d times, want the page replaced once", len(m.keys))
			}
		})
	}
}

// A foreign page that comes fresh is an error, and is not kept.
func TestForeignPageNotKept(t *testing.T) {
	f, c := newFake(t)
	m := &memCache{}
	c.cache = m
	f.hook = func(w http.ResponseWriter, _ *http.Request) bool {
		_, _ = w.Write([]byte("<html><body>Unavailable</body></html>"))
		return true
	}
	if _, err := c.FullText(context.Background(), "PMC3531190"); err == nil || errors.Is(err, ErrNotFound) || len(m.keys) != 0 {
		t.Fatalf("%v, kept %d times", err, len(m.keys))
	}
}
