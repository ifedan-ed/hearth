package ncbi

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// PubMed's shared cache keys include the whole list of PMIDs. Adding one
// paper would fetch it again even if we just read its full record for
// the abstracts. Keep recent pages on this Service, scoped to the same
// person and origin. Each call still gets its own client from Service.For.
//
// At most 8 MiB of serialized public records and 3,200 short PMID keys.
// The pages contain no search text, API keys, library data or permissions.
const (
	pageLifetime = 5 * time.Minute
	pageBytes    = 256 << 10
	pageRecords  = 100
)

type pubMedPages struct {
	mu    sync.Mutex
	slots [32]pubMedPage
	next  int
}

type pubMedPage struct {
	personID int64
	until    time.Time
	byID     map[string][]byte // immutable after publication
}

// RecordsForAbstracts remembers only records returned by a successful
// efetch. A search that never requests abstracts does no extra work.
func (c *Client) RecordsForAbstracts(ctx context.Context, pmids []string) ([]Record, error) {
	records, err := c.Records(ctx, pmids)
	if err == nil && c.cache != nil && c.personID > 0 && ctx.Err() == nil {
		c.pages.remember(c.personID, records, time.Now())
	}
	return records, err
}

func (p *pubMedPages) remember(personID int64, records []Record, now time.Time) {
	if len(records) == 0 || len(records) > pageRecords {
		return
	}
	byID := make(map[string][]byte, len(records))
	left := pageBytes
	for _, r := range records {
		id, ok := ParsePMID(r.PMID)
		if !ok || id != r.PMID || id != r.CSL.PMID || r.CSL.Title == "" || len(r.Abstract) > left {
			return
		}
		b, err := json.Marshal(r)
		if err != nil || len(b) > left {
			return
		}
		left -= len(b)
		byID[id] = b
	}
	p.mu.Lock()
	p.slots[p.next] = pubMedPage{personID: personID, until: now.Add(pageLifetime), byID: byID}
	p.next = (p.next + 1) % len(p.slots)
	p.mu.Unlock()
}

// RecordsForAdd uses fresh copies in selection order. A miss anywhere
// takes the normal batched path for the entire selection, preserving
// the shared cache, request pacing and handling of missing papers.
func (c *Client) RecordsForAdd(ctx context.Context, pmids []string) ([]Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.cache != nil && c.personID > 0 && len(pmids) <= pageRecords {
		ids := cleanPMIDs(pmids)
		if found := c.pages.find(c.personID, ids, time.Now()); found != nil {
			out := make([]Record, len(ids))
			for i, id := range ids {
				if err := json.Unmarshal(found[i], &out[i]); err != nil || out[i].PMID != id || out[i].CSL.PMID != id {
					return c.Records(ctx, pmids)
				}
			}
			return out, nil
		}
	}
	return c.Records(ctx, pmids)
}

// A selection can span pages. Use the newest copy of each paper and
// keep the cost of decoding the whole selection within one page's bound.
func (p *pubMedPages) find(personID int64, ids []string, now time.Time) [][]byte {
	if len(ids) == 0 {
		return nil
	}
	found := make([][]byte, len(ids))
	missing, left := len(ids), pageBytes
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := p.next + len(p.slots) - 1; i >= p.next; i-- {
		page := &p.slots[i%len(p.slots)]
		if page.byID == nil {
			continue
		}
		if !now.Before(page.until) {
			*page = pubMedPage{}
			continue
		}
		if page.personID != personID {
			continue
		}
		for j, id := range ids {
			if found[j] == nil && page.byID[id] != nil {
				found[j] = page.byID[id]
				left -= len(found[j])
				if left < 0 {
					return nil
				}
				missing--
			}
		}
		if missing == 0 {
			return found
		}
	}
	return nil
}
