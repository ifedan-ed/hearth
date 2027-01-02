package references

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/csl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/ncbi"
	"hearth/internal/searchpage"
)

// Found is a record found by a search across the person's libraries,
// with its citation data so it can be cited straight from the result.
type Found struct {
	ID      int64  `json:"id"`
	Library int64  `json:"library"`
	Key     string `json:"key"`
	// URI names the record in documents' citations.
	URI       string   `json:"uri"`
	Title     string   `json:"title"`
	Authors   string   `json:"authors"`
	Year      int      `json:"year,omitempty"`
	Container string   `json:"container,omitempty"`
	DOI       string   `json:"doi,omitempty"`
	PMID      string   `json:"pmid,omitempty"`
	CSL       csl.Item `json:"csl"`
}

// readable is every library the person can read (no library is made
// here: a search must not write).
func (s *Service) readable(ctx context.Context, a Actor) ([]int64, error) {
	rows, err := s.q.RefReadableLibraries(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		if rights(r.Role, a.Guest) >= NeedRead {
			ids = append(ids, r.ID)
		}
	}
	return ids, nil
}

// Search finds records matching words in all the person's libraries,
// best first (the header's search and the editor's): the first page of
// SearchPage.
func (s *Service) Search(ctx context.Context, a Actor, words string, limit int) ([]Found, error) {
	out, _, _, err := s.SearchPage(ctx, a, words, false, limit, 0)
	return out, err
}

// SearchPage is one page of a search from place at in its order (the
// libraries the person reads narrow the statement itself), where the next
// page starts and whether there is one. quick looks for the words in
// titles, creators and years only (ListQuery.Quick).
func (s *Service) SearchPage(ctx context.Context, a Actor, words string, quick bool, limit, at int) ([]Found, int, bool, error) {
	words = strings.TrimSpace(words)
	if words == "" {
		return []Found{}, 0, false, nil
	}
	libs, err := s.readable(ctx, a)
	if err != nil {
		return nil, 0, false, err
	}
	rows, next, more, err := searchpage.Page(at, limit, func(off, n int) ([]store.RefSearchRow, error) {
		return s.q.RefSearch(ctx, store.RefSearchParams{Libraries: libs, Query: words, Quick: quick, Off: int32(off), Max: int32(n)})
	}, nil)
	if err != nil {
		return nil, 0, false, err
	}
	out := make([]Found, 0, len(rows))
	for _, r := range rows {
		f := Found{ID: r.ID, Library: r.LibraryID, Key: r.Key, URI: s.URI(r.Uid, r.Key), Title: r.Title, Authors: r.Authors, Container: r.Container,
			DOI: deref(r.Doi), PMID: deref(r.Pmid)}
		if r.Year != nil {
			f.Year = int(*r.Year)
		}
		if err := json.Unmarshal(r.Csl, &f.CSL); err != nil {
			return nil, 0, false, err
		}
		out = append(out, f)
	}
	return out, next, more, nil
}

// Paper is a PubMed search result, and the person's records of it.
type Paper struct {
	ncbi.Summary
	// Records: the ids of the person's records of this paper (by PMID),
	// in any of their libraries; empty when it is in none.
	Records   []int64 `json:"records"`
	Libraries []int64 `json:"libraries,omitempty" doc:"The readable library of each record, in the same order as records."`
}

// PubMedResults is a page of a PubMed search.
type PubMedResults struct {
	Total       int     `json:"total"`
	Papers      []Paper `json:"papers"`
	Translation string  `json:"translation,omitempty"`
	// Suggestion: PubMed's spelling of the terms when the search found
	// fewer than spellBelow papers ("Did you mean ..."); "" otherwise.
	Suggestion string `json:"suggestion,omitempty"`
}

// spellBelow: a first page with fewer papers than this asks ESpell for a
// better spelling. Skip field-tagged queries. ESpell interprets field
// names as ordinary words, producing a suggestion that loses the query.
const spellBelow = 5

// PubMed searches PubMed (one esearch and one esummary request, both
// cached) and marks the papers already in the person's libraries.
func (s *Service) PubMed(ctx context.Context, a Actor, q ncbi.Query) (PubMedResults, error) {
	lit, err := s.literature(ctx, a)
	if err != nil {
		return PubMedResults{}, err
	}
	hits, err := lit.Search(ctx, q)
	if err != nil {
		return PubMedResults{}, err
	}
	var suggestion string
	if hits.Total < spellBelow && q.Offset == 0 && !strings.ContainsAny(q.Terms, "[]") {
		// A suggestion is a help, not the answer: a failed spelling
		// request leaves the results as they are.
		if suggestion, err = lit.Spell(ctx, q.Terms); err != nil {
			slog.WarnContext(ctx, "pubmed spelling", "err", err)
			suggestion = ""
		}
	}
	sums, err := lit.Summaries(ctx, hits.PMIDs)
	if err != nil {
		return PubMedResults{}, err
	}
	out := PubMedResults{Total: hits.Total, Translation: hits.Translation, Suggestion: suggestion, Papers: make([]Paper, len(sums))}
	libs, err := s.readable(ctx, a)
	if err != nil {
		return PubMedResults{}, err
	}
	have, err := s.q.RefItemsByPMIDs(ctx, store.RefItemsByPMIDsParams{Libraries: libs, Pmids: hits.PMIDs})
	if err != nil {
		return PubMedResults{}, err
	}
	type saved struct{ records, libraries []int64 }
	byPMID := map[string]saved{}
	for _, h := range have {
		pmid := deref(h.Pmid)
		m := byPMID[pmid]
		m.records = append(m.records, h.ID)
		m.libraries = append(m.libraries, h.LibraryID)
		byPMID[pmid] = m
	}
	for i, sm := range sums {
		m := byPMID[sm.PMID]
		out.Papers[i] = Paper{Summary: sm, Records: m.records, Libraries: m.libraries}
		if out.Papers[i].Records == nil {
			out.Papers[i].Records = []int64{}
		}
	}
	return out, nil
}

// Citable is a record as a citation carries it: its id, its URI and its
// CSL record.
type Citable struct {
	ID  int64    `json:"id"`
	URI string   `json:"uri"`
	CSL csl.Item `json:"csl"`
}

// maxResolve bounds one Resolve: a long paper cites a few hundred works.
const maxResolve = 1000

// Resolve finds records the person can read, by id or by the item URIs
// documents carry (Hearth's own: <origin>/references/items/<library>/<key>;
// other URIs, a Zotero library's, are left out). The answer is keyed by
// what was asked: the id as text, or the URI.
func (s *Service) Resolve(ctx context.Context, a Actor, ids []int64, uris []string) (map[string]Citable, error) {
	out := map[string]Citable{}
	if len(ids)+len(uris) == 0 {
		return out, nil
	}
	if len(ids)+len(uris) > maxResolve {
		return nil, fault.Invalid("references_too_many", "Ask for at most 1,000 records at a time")
	}
	prefix := s.origin + "/references/items/"
	byRef := map[string]string{}
	for _, u := range uris {
		if rest, ok := strings.CutPrefix(u, prefix); ok && strings.Count(rest, "/") == 1 {
			byRef[rest] = u
		}
	}
	libs, err := s.readable(ctx, a)
	if err != nil {
		return nil, err
	}
	if ids == nil {
		ids = []int64{}
	}
	// URIs of records merged into others: their kept record, also while the
	// merged copy is still in the trash.
	refs := slices.AppendSeq([]string{}, maps.Keys(byRef))
	if len(refs) > 0 {
		rows, err := s.q.RefItemsByAlias(ctx, store.RefItemsByAliasParams{Libraries: libs, Refs: refs})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			c := Citable{ID: r.ID, URI: s.URI(r.Uid, r.Key)}
			if err := json.Unmarshal(r.Csl, &c.CSL); err != nil {
				return nil, err
			}
			out[byRef[r.Uid+"/"+r.Alias]] = c
			delete(byRef, r.Uid+"/"+r.Alias)
		}
		refs = slices.AppendSeq([]string{}, maps.Keys(byRef))
	}
	rows, err := s.q.RefItemsForCiting(ctx, store.RefItemsForCitingParams{Libraries: libs, Ids: ids, Refs: refs})
	if err != nil {
		return nil, err
	}
	asked := map[int64]bool{}
	for _, id := range ids {
		asked[id] = true
	}
	for _, r := range rows {
		c := Citable{ID: r.ID, URI: s.URI(r.Uid, r.Key)}
		if err := json.Unmarshal(r.Csl, &c.CSL); err != nil {
			return nil, err
		}
		if asked[r.ID] {
			out[strconv.FormatInt(r.ID, 10)] = c
		}
		if u, ok := byRef[r.Uid+"/"+r.Key]; ok {
			out[u] = c
		}
	}
	return out, nil
}

// maxAbstracts bounds one PubMedAbstracts: a page of results.
const maxAbstracts = 100

// PubMedAbstracts reads the abstracts of a page of PubMed results (one
// efetch, cached a week like every record), keyed by PMID; a paper with
// no abstract is left out. The results are shown first and this is asked
// after, so a search never waits for it.
func (s *Service) PubMedAbstracts(ctx context.Context, a Actor, pmids []string) (map[string]string, error) {
	if len(pmids) > maxAbstracts {
		return nil, fault.Invalid("references_too_many", "Ask for at most 100 abstracts at a time")
	}
	lit, err := s.literature(ctx, a)
	if err != nil {
		return nil, err
	}
	recs, err := lit.RecordsForAbstracts(ctx, pmids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(recs))
	for _, r := range recs {
		if r.Abstract != "" {
			out[r.PMID] = r.Abstract
		}
	}
	return out, nil
}
