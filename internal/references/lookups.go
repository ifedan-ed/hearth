package references

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
	"hearth/internal/preprints"
)

// runLookups asks once about each identifier in this batch. The caller
// judges each row separately and consumes the results in input order.
// PMIDs go to PubMed together elsewhere. A title search (no identifier)
// belongs to just one row.
func runLookups(ctx context.Context, ids []ident, ask func(id ident, rows []int) bool) {
	if len(ids) == 1 {
		if ctx.Err() == nil && ids[0].kind != "PMID" {
			ask(ids[0], []int{0})
		}
		return
	}
	type lookup struct {
		id   ident
		rows []int
	}
	var jobs []lookup
	seen := make(map[ident]int)
	for i, id := range ids {
		if id.kind == "PMID" {
			continue
		}
		if id.kind != "" {
			if j, ok := seen[id]; ok {
				jobs[j].rows = append(jobs[j].rows, i)
				continue
			}
			seen[id] = len(jobs)
		}
		jobs = append(jobs, lookup{id, []int{i}})
	}

	// Keep at most four requests in flight. Open Library and arXiv
	// each get one worker so their long waits cannot tie up all four.
	// The clients still take every slot from the source's own limiter.
	var books, preprints, other []lookup
	for _, j := range jobs {
		switch j.id.kind {
		case "ISBN":
			books = append(books, j)
		case "arXiv":
			preprints = append(preprints, j)
		default:
			other = append(other, j)
		}
	}
	var wg sync.WaitGroup
	start := func(queue []lookup, workers int) {
		var next atomic.Int64
		for range min(workers, len(queue)) {
			wg.Go(func() {
				for ctx.Err() == nil {
					i := int(next.Add(1)) - 1
					if i >= len(queue) || !ask(queue[i].id, queue[i].rows) {
						return
					}
				}
			})
		}
	}
	workers := 4
	for _, queue := range [][]lookup{books, preprints} {
		if len(queue) > 0 {
			start(queue, 1)
			workers--
		}
	}
	start(other, workers)
	wg.Wait()
}

// official asks an identifier's registry. A DOI absent at Crossref goes
// to DataCite, as in searches. A failed request never changes the source.
func official(ctx context.Context, lit *ncbi.Client, arxiv Arxiv, id ident) (csl.Item, string, error) {
	switch id.kind {
	case "DOI":
		return lit.ResolveDOI(ctx, id.value)
	case "arXiv":
		p, err := arxiv.ArxivPaper(ctx, id.value)
		if errors.Is(err, preprints.ErrNotFound) {
			err = ncbi.ErrNotFound
		}
		if err != nil {
			return csl.Item{}, "arXiv", err
		}
		return p.CSL(), "arXiv", nil
	case "ISBN":
		it, err := lit.ISBN(ctx, id.value)
		return it, "Open Library", err
	}
	return csl.Item{}, "", ncbi.ErrNotFound
}
