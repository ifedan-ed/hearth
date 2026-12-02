package references

import (
	"context"
	"strconv"
	"strings"

	"hearth/internal/csl"
)

// dupKeys are what makes two records the same paper: the same DOI, the
// same PMID, or the same title (folded) with the same year and first
// author. The title alone is not enough: "Asthma" or "Editorial" is the
// title of many papers.
type dupKeys struct {
	DOI, PMID string
	Title     string
	Year      int
	Author    string
}

// minTitleKey: folded titles shorter than this never match by title.
const minTitleKey = 12

func keysOf(it csl.Item) dupKeys {
	d := derive(it, nil, nil)
	k := dupKeys{DOI: deref(d.DOI), PMID: deref(d.PMID), Title: d.TitleKey, Author: d.FirstAuthor}
	if d.Year != nil {
		k.Year = int(*d.Year)
	}
	return k
}

// titleSig is the key a title match is made on.
func (k dupKeys) titleSig() string {
	if len(k.Title) < minTitleKey {
		return ""
	}
	return k.Title + "|" + strconv.Itoa(k.Year) + "|" + k.Author
}

// dupIndex finds which record of a library a new one duplicates.
type dupIndex struct {
	byDOI, byPMID, byTitle map[string]int64
}

func newDupIndex() *dupIndex {
	return &dupIndex{byDOI: map[string]int64{}, byPMID: map[string]int64{}, byTitle: map[string]int64{}}
}

// dupIndexOf reads every record of the library into the index.
func (s *Service) dupIndexOf(ctx context.Context, lib int64) (*dupIndex, error) {
	rows, err := s.q.RefDuplicateKeys(ctx, lib)
	if err != nil {
		return nil, err
	}
	x := newDupIndex()
	for _, r := range rows {
		k := dupKeys{DOI: deref(r.Doi), PMID: deref(r.Pmid), Title: r.TitleKey, Author: r.FirstAuthor}
		if r.Year != nil {
			k.Year = int(*r.Year)
		}
		x.add(r.ID, k)
	}
	return x, nil
}

func (x *dupIndex) add(id int64, k dupKeys) {
	if k.DOI != "" {
		x.byDOI[k.DOI] = id
	}
	if k.PMID != "" {
		x.byPMID[k.PMID] = id
	}
	if t := k.titleSig(); t != "" {
		x.byTitle[t] = id
	}
}

// find is the id of a record k duplicates, or 0.
func (x *dupIndex) find(k dupKeys) int64 {
	if id := x.byDOI[k.DOI]; k.DOI != "" && id != 0 {
		return id
	}
	if id := x.byPMID[k.PMID]; k.PMID != "" && id != 0 {
		return id
	}
	if sig := k.titleSig(); sig != "" {
		return x.byTitle[sig]
	}
	return 0
}

// DuplicateGroup is a set of records of one library that are the same
// paper, oldest first, with the reason they were grouped.
type DuplicateGroup struct {
	IDs    []int64 `json:"ids"`
	Reason string  `json:"reason" enum:"doi,pmid,title"`
}

// Duplicates lists a library's duplicate groups.
func (s *Service) Duplicates(ctx context.Context, g Grant) ([]DuplicateGroup, error) {
	rows, err := s.q.RefDuplicateKeys(ctx, g.Library)
	if err != nil {
		return nil, err
	}
	// Union-find over the three keys, so A=B by DOI and B=C by title make
	// one group.
	parent := map[int64]int64{}
	reason := map[int64]string{}
	var find func(int64) int64
	find = func(a int64) int64 {
		for parent[a] != a {
			parent[a] = parent[parent[a]]
			a = parent[a]
		}
		return a
	}
	union := func(a, b int64, why string) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		if rb < ra {
			ra, rb = rb, ra
		}
		parent[rb] = ra
		if reason[ra] == "" {
			reason[ra] = why
		}
	}
	first := map[string]int64{}
	for _, r := range rows {
		parent[r.ID] = r.ID
	}
	for _, r := range rows {
		k := dupKeys{DOI: deref(r.Doi), PMID: deref(r.Pmid), Title: r.TitleKey, Author: r.FirstAuthor}
		if r.Year != nil {
			k.Year = int(*r.Year)
		}
		for _, kv := range [][2]string{{"doi", k.DOI}, {"pmid", k.PMID}, {"title", k.titleSig()}} {
			if kv[1] == "" {
				continue
			}
			key := kv[0] + ":" + strings.ToLower(kv[1])
			if other, ok := first[key]; ok {
				union(other, r.ID, kv[0])
			} else {
				first[key] = r.ID
			}
		}
	}
	groups := map[int64][]int64{}
	var roots []int64
	for _, r := range rows {
		root := find(r.ID)
		if _, ok := groups[root]; !ok {
			roots = append(roots, root)
		}
		groups[root] = append(groups[root], r.ID)
	}
	out := []DuplicateGroup{}
	for _, root := range roots {
		if ids := groups[root]; len(ids) > 1 {
			out = append(out, DuplicateGroup{IDs: ids, Reason: reason[root]})
		}
	}
	return out, nil
}
