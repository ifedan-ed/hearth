package references

import (
	"context"
	"strings"

	"hearth/internal/db/store"
)

// PageQuery is one page requested by a document's citation picker.
// A collection always includes its descendants. It takes precedence
// over Unfiled, just as on the library screen.
type PageQuery struct {
	Collection    int64
	Unfiled       bool
	Words         string
	Quick         bool
	Limit, Offset int32
}

// Page is a slice of the current list and its exact size before slicing.
// A page past the end still reports the current size.
type Page struct {
	Total int64     `json:"total"`
	Items []PageRow `json:"items"`
}

// PageRow is what a document's citation picker draws. Details and the
// full citation are read by id only when a record is opened or cited.
type PageRow struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Authors   string `json:"authors"`
	Year      int    `json:"year"`
	Container string `json:"container"`
	DOI       string `json:"doi"`
	PMID      string `json:"pmid"`
}

// Page takes the same newest-first order and search rules as List,
// without fetching tags, file and note flags, or the rest of the list.
func (s *Service) Page(ctx context.Context, g Grant, p PageQuery) (Page, error) {
	words := strings.TrimSpace(p.Words)
	if p.Limit == 0 {
		p.Limit = 50
	}
	limit, off := min(100, max(1, p.Limit)), max(0, p.Offset)
	if p.Collection != 0 {
		colls, err := s.scope(ctx, g, []int64{p.Collection}, true)
		if err != nil {
			return Page{}, err
		}
		if len(colls) == 0 {
			return Page{Items: []PageRow{}}, nil
		}
		if words == "" {
			return pageOf(s.q.RefPageIn(ctx, store.RefPageInParams{LibraryID: g.Library, Collections: colls, Max: limit, Off: off}))
		}
		return pageOf(s.q.RefPageSearchIn(ctx, store.RefPageSearchInParams{LibraryID: g.Library, Collections: colls, Query: words, Quick: p.Quick, Max: limit, Off: off}))
	}
	if p.Unfiled {
		if words == "" {
			return pageOf(s.q.RefPageUnfiled(ctx, store.RefPageUnfiledParams{LibraryID: g.Library, Max: limit, Off: off}))
		}
		return pageOf(s.q.RefPageSearchUnfiled(ctx, store.RefPageSearchUnfiledParams{LibraryID: g.Library, Query: words, Quick: p.Quick, Max: limit, Off: off}))
	}
	if words == "" {
		return pageOf(s.q.RefPage(ctx, store.RefPageParams{LibraryID: g.Library, Max: limit, Off: off}))
	}
	return pageOf(s.q.RefPageSearch(ctx, store.RefPageSearchParams{LibraryID: g.Library, Query: words, Quick: p.Quick, Max: limit, Off: off}))
}

// Each page statement projects the same columns. A count with no
// matching page has one row with a zero id, never a record.
type pageRow interface {
	store.RefPageRow | store.RefPageInRow | store.RefPageUnfiledRow |
		store.RefPageSearchRow | store.RefPageSearchInRow | store.RefPageSearchUnfiledRow
}

func pageOf[T pageRow](rows []T, err error) (Page, error) {
	if err != nil {
		return Page{}, err
	}
	out := Page{Items: make([]PageRow, 0, len(rows))}
	for _, raw := range rows {
		r := store.RefPageRow(raw)
		out.Total = r.Total
		if r.ID != 0 {
			out.Items = append(out.Items, PageRow{ID: r.ID, Title: r.Title, Authors: r.Authors, Year: int(r.Year), Container: r.Container, DOI: r.Doi, PMID: r.Pmid})
		}
	}
	return out, nil
}
