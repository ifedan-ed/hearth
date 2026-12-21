package ncbi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func pageClient(t *testing.T, f *fake, id int64) *Client {
	t.Helper()
	c, err := f.svc.For(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPubMedPageCopies(t *testing.T) {
	ctx := context.Background()
	f, _ := newFake(t)
	f.svc.cache = &memCache{}
	f.keys = map[int64]string{7: "personal-test"}
	const a, b = "31194879", "10711858"
	page, err := pageClient(t, f, 7).RecordsForAbstracts(ctx, []string{a, b})
	if err != nil || len(page) != 2 {
		t.Fatalf("got %d papers: %v", len(page), err)
	}
	expected, err := json.Marshal([]Record{page[1], page[0]})
	if err != nil {
		t.Fatal(err)
	}
	change := func(r Record) {
		r.CSL.Author[0].Family = "Edited"
		r.CSL.Issued.DateParts[0][0] = 2010
		r.MeSH[0] = "Edited"
	}
	change(page[0])
	add := pageClient(t, f, 7)
	for range 2 {
		got, err := add.RecordsForAdd(ctx, []string{"PMID: " + b, a, "bad", a})
		if err != nil || len(got) != 2 {
			t.Fatalf("got %d papers: %v", len(got), err)
		}
		actual, err := json.Marshal(got)
		if err != nil || !bytes.Equal(actual, expected) {
			t.Fatalf("changed or reordered public records: %v", err)
		}
		change(got[1])
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := add.RecordsForAdd(canceled, []string{a}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled add: %v", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("%d requests, want one", n)
	}
}

func TestPubMedPageScope(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []string{"another person", "another origin", "anonymous", "cache disabled"} {
		t.Run(scope, func(t *testing.T) {
			f, _ := newFake(t)
			id := int64(7)
			if scope == "anonymous" {
				id = 0
			}
			if scope != "cache disabled" {
				f.svc.cache = &memCache{}
			}
			if _, err := pageClient(t, f, id).RecordsForAbstracts(ctx, []string{"31194879", "10711858"}); err != nil {
				t.Fatal(err)
			}
			switch scope {
			case "another person":
				id++
			case "another origin":
				other, _ := newFake(t)
				other.svc.cache = f.svc.cache
				f = other
			}
			before := len(f.requests())
			got, err := pageClient(t, f, id).RecordsForAdd(ctx, []string{"31194879"})
			if err != nil || len(got) != 1 || len(f.requests()) != before+1 {
				t.Fatalf("wanted independent add, got %d records and %d requests: %v", len(got), len(f.requests())-before, err)
			}
		})
	}
}

func TestPubMedPageMissIsOneBatch(t *testing.T) {
	ctx := context.Background()
	f, _ := newFake(t)
	f.svc.cache = &memCache{}
	c := pageClient(t, f, 7)
	const a, b = "31194879", "10711858"
	if got, err := c.RecordsForAbstracts(ctx, []string{a}); err != nil || len(got) != 1 {
		t.Fatalf("abstracts: %d papers, %v", len(got), err)
	}
	got, err := c.RecordsForAdd(ctx, []string{b, a, "8", b})
	if err != nil || len(got) != 2 || got[0].PMID != b || got[1].PMID != a {
		t.Fatalf("expected both known papers in order, got %d, %v", len(got), err)
	}
	requests := f.requests()
	if len(requests) != 2 {
		t.Fatalf("%d requests, want two", len(requests))
	}
	u, err := url.Parse(requests[1])
	if err != nil || u.Query().Get("id") != b+","+a+",8" {
		t.Fatal("expected one complete, deduplicated batch")
	}
}

func TestPubMedPageSelectionAcrossPages(t *testing.T) {
	ctx := context.Background()
	f, _ := newFake(t)
	f.svc.cache = &memCache{}
	c := pageClient(t, f, 7)
	const a, b = "31194879", "10711858"
	for _, id := range []string{a, b} {
		if _, err := c.RecordsForAbstracts(ctx, []string{id}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.RecordsForAdd(ctx, []string{b, a})
	if err != nil || len(got) != 2 || got[0].PMID != b || got[1].PMID != a || len(f.requests()) != 2 {
		t.Fatalf("got %d papers, %d requests: %v", len(got), len(f.requests()), err)
	}
}

func TestPubMedPageNoFailureStored(t *testing.T) {
	f, _ := newFake(t)
	f.svc.cache = &memCache{}
	c := pageClient(t, f, 7)
	ctx := context.Background()
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.Contains(r.URL.Query().Get("id"), ",") {
			_, _ = w.Write([]byte("<malformed>"))
			return true
		}
		return false
	}
	if _, err := c.RecordsForAbstracts(ctx, []string{"31194879", "10711858"}); err == nil {
		t.Fatal("expected the malformed answer to fail")
	}
	got, err := c.RecordsForAdd(ctx, []string{"31194879"})
	if err != nil || len(got) != 1 || len(f.requests()) != 2 {
		t.Fatalf("normal add after failed page: %d papers, %v", len(got), err)
	}
}

func TestPubMedPageBounds(t *testing.T) {
	var p pubMedPages
	now := time.Now()
	ids := []string{"1"}
	r := Record{PMID: ids[0]}
	r.CSL.PMID, r.CSL.Title = r.PMID, "First"
	p.remember(1, []Record{r}, now)
	if p.find(1, ids, now) == nil || p.find(1, ids, now.Add(pageLifetime)) != nil {
		t.Fatal("wrong lifetime")
	}
	for i := range len(p.slots) + 1 {
		p.remember(int64(i+1), []Record{r}, now)
	}
	if p.find(1, ids, now) != nil || p.find(2, ids, now) == nil {
		t.Fatal("only the oldest page should be evicted")
	}
	r.Abstract = strings.Repeat("a", pageBytes)
	p.remember(1, []Record{r}, now)
	if p.find(1, ids, now) != nil {
		t.Fatal("oversized page retained")
	}
	r.Abstract, r.CSL.PMID = "", "2"
	p.remember(1, []Record{r}, now)
	if p.find(1, ids, now) != nil {
		t.Fatal("mismatched paper retained")
	}
}

func TestPubMedPageConcurrentReaders(t *testing.T) {
	f, _ := newFake(t)
	f.svc.cache = &memCache{}
	c := pageClient(t, f, 7)
	ctx := context.Background()
	papers, err := c.RecordsForAbstracts(ctx, []string{"31194879", "10711858"})
	if err != nil || len(papers) != 2 {
		t.Fatalf("page: %d papers, %v", len(papers), err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 10 {
				c.pages.remember(7, papers, time.Now())
				got, err := c.RecordsForAdd(ctx, []string{"31194879"})
				if err != nil || len(got) != 1 || got[0].CSL.Author[0].Family != "Axelsson" {
					t.Errorf("shared paper changed: %v", err)
					return
				}
				got[0].CSL.Author[0].Family = "Edited"
			}
		})
	}
	wg.Wait()
	if n := len(f.requests()); n != 1 {
		t.Fatalf("%d requests, want one", n)
	}
}
