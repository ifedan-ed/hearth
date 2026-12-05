package spacesrc

import (
	"context"
	"errors"
	"strconv"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/index"
	"hearth/internal/tables"
)

// Table rows: the kind "row". A row of a space's list is a document of its
// space's scope (beside the space's pages); a row of a person's own table
// is a document of the table's scope.

// KindRow is a row of a table (a space's list item, or a row of a
// person's table).
const KindRow = "row"

// TableScopes begins the scope of every table that belongs to no space
// (a person's own tables): what a search leaves out to leave them all
// out (index.Query.Without).
const TableScopes = "table:"

// TableScope is the scope of a table that belongs to no space.
func TableScope(tableID int64) string { return TableScopes + strconv.FormatInt(tableID, 10) }

// RowsChanged implements tables.Hook. It runs on the path of the write
// itself, so it only touches memory.
func (s *Source) RowsChanged(_ context.Context, c tables.Change) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case len(c.Rows) == 0 && c.Gone:
		s.notes.rowsGone = true
	case len(c.Rows) == 0:
		s.notes.rowsStale = true
	}
	// A write of more than a hundred rows is a bulk one: its rows go to
	// the backlog (split).
	atNow := len(c.Rows) <= atOnce
	for _, id := range c.Rows {
		r := index.Ref{Kind: KindRow, Ref: ref(id)}
		if c.Gone {
			delete(s.notes.changed, r)
			s.notes.gone[r] = true
		} else {
			delete(s.notes.gone, r)
			s.notes.changed[r] = s.notes.changed[r] || atNow
		}
	}
	s.arm()
}

// rowScope is where a row's document lives.
func rowScope(r tables.IndexedRow) string {
	if r.SpaceID != 0 {
		return Scope(r.SpaceID)
	}
	return TableScope(r.TableID)
}

// rowPath is where a row is, then its title: its space and list, or its
// table.
func rowPath(r tables.IndexedRow) string {
	p := segment(r.TableTitle) + "/" + segment(r.Title)
	if r.SpaceID != 0 {
		p = segment(r.SpaceTitle) + "/" + p
	}
	return p
}

// loadRow is a row as its readers see it now, for indexing; a row gone,
// or with nothing a reader may see yet, has no document.
func (s *Source) loadRow(ctx context.Context, id int64) (index.Loaded, error) {
	r, err := s.tables.IndexedRow(ctx, id)
	if errors.Is(err, fault.NotFound) {
		return index.Loaded{}, index.ErrGone
	}
	if err != nil {
		return index.Loaded{}, err
	}
	return index.Loaded{
		Doc: index.Doc{Kind: KindRow, Ref: ref(r.ID), Scope: rowScope(r), Title: r.Title, Path: rowPath(r),
			Mime: "text/plain", Date: r.ModifiedAt, Size: int64(len(r.Text)), Etag: r.Etag},
		Text: &r.Text,
	}, nil
}

// checkRows adds to out the candidate rows the person may read now, as
// they see them. tables.RowsShown is the judge: the level on the row,
// "own rows only" and content approval, through the table's home (Spaces
// for a space's list).
func (s *Source) checkRows(ctx context.Context, v index.Viewer, docs []index.Candidate, out map[int64]index.Shown) error {
	var ids []int64
	byRow := map[int64]int64{}
	for _, d := range docs {
		id, err := strconv.ParseInt(d.Ref, 10, 64)
		if err != nil || d.Kind != KindRow {
			continue
		}
		ids = append(ids, id)
		byRow[id] = d.ID
	}
	rows, err := s.tables.RowsShown(ctx, tables.Actor(actor(v)), ids)
	if err != nil {
		return err
	}
	for _, r := range rows {
		// Cited as Spaces' own tools cite a list item: by its link.
		out[byRow[r.ID]] = index.Shown{Title: r.Title, Path: "/" + rowPath(r), Link: r.Link(), Date: r.ModifiedAt,
			Mime: "text/plain", Cite: r.Link()}
	}
	return nil
}

// queueStaleRows queues the readable rows the index does not hold as
// they are now (all of them when every is set), in pages by id. Asked
// for at once (a table's columns changed), only the first hundred are:
// the rest of a large table goes to the backlog, as a bulk write does.
func (s *Source) queueStaleRows(ctx context.Context, every bool, prio int) error {
	var after int64
	queued := 0
	for {
		ids, err := s.q.IndexStaleRows(ctx, store.IndexStaleRowsParams{After: after, Every: every, Lim: stalePage})
		if err != nil {
			return err
		}
		refs := make([]index.Ref, len(ids))
		for i, id := range ids {
			refs[i] = index.Ref{Kind: KindRow, Ref: ref(id)}
			after = id
		}
		if prio == index.Now && queued+len(refs) > atOnce {
			n := max(atOnce-queued, 0)
			if err := s.x.Queue(ctx, refs[:n], index.Now); err != nil {
				return err
			}
			if err := s.x.Queue(ctx, refs[n:], index.Later); err != nil {
				return err
			}
		} else if err := s.x.Queue(ctx, refs, prio); err != nil {
			return err
		}
		queued += len(refs)
		if len(ids) < stalePage {
			return nil
		}
	}
}

// forgetGoneRows forgets the documents of rows that no longer exist (a
// table deleted, by its owner or with their account or its space).
func (s *Source) forgetGoneRows(ctx context.Context) error {
	gone, err := s.q.IndexGoneRows(ctx)
	if err != nil || len(gone) == 0 {
		return err
	}
	return s.x.Forget(ctx, []string{KindRow}, gone)
}
