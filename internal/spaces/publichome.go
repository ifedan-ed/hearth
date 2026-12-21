package spaces

import (
	"context"
	"encoding/json"
	"io"
	"path"
	"slices"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/tables"
)

// The live blocks of a published space's pages (its home above all):
// news cards, a list's rows and a library's latest files, and the
// libraries' folders and files behind them, for a visitor with no
// account. Each answer is read as the link's maker with a reader's
// rights and only what the space's own permissions cover: never a list
// or library with permissions of its own, a row with its own, a list
// whose people see only their own rows, or a file a reader would not see
// (never approved under content approval). News, files and tables show
// only where the link's manager included them (include.go), and the
// files only of the one folder chosen.

// PubNews is a news card: a news post the link shows.
type PubNews struct {
	Page   PubPage
	Teaser string
	// Picture is the post's first picture block ("" for none), served by
	// the link's own picture address of that page.
	Picture string
}

// PublicNews is a link's news posts as cards, newest first, at most
// limit: the posts its navigation lists, nothing from other spaces.
func (s *Service) PublicNews(ctx context.Context, p *Publication, limit int) ([]PubNews, error) {
	if limit <= 0 || limit > 50 {
		limit = 4
	}
	out := []PubNews{}
	ids := []int64{}
	for _, x := range p.Pages {
		if x.Kind == "news" && len(out) < limit {
			out = append(out, PubNews{Page: x})
			ids = append(ids, x.ID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := store.New(s.pool).PublishedContents(ctx, store.PublishedContentsParams{Ids: ids, SpaceID: p.spaceID})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		i := slices.IndexFunc(out, func(n PubNews) bool { return n.Page.ID == r.ID })
		var c Content
		if i < 0 || json.Unmarshal(r.PubContent, &c) != nil {
			continue
		}
		for _, b := range c.Blocks {
			// The card's picture is served only as the post's own picture
			// block (PublicPicture checks it again), so the same rule
			// decides both.
			if b.Kind == "image" && out[i].Picture == "" && p.shownBlock(b) && b.Path != "" {
				out[i].Picture = b.ID
			}
			if b.Kind == "text" && out[i].Teaser == "" {
				out[i].Teaser = teaser(b.Text, 200)
			}
		}
	}
	return out, nil
}

// PubRow is a row of a list block: its title and the date it is about
// (nil: none).
type PubRow struct {
	Title string
	Date  *time.Time
	// Timed: Date has a time of day worth showing.
	Timed bool
}

// PubList is a list block's rows, as a link shows them.
type PubList struct {
	Title string
	Rows  []PubRow
}

// PublicList is the rows of a list block of a shown page, for a link that
// shows lists: the block's view and number of rows, with a reader's rights
// and only rows under the list's own permissions.
func (s *Service) PublicList(ctx context.Context, p *Publication, pageID int64, blockID string) (PubList, error) {
	b, err := s.pubBlock(ctx, p, pageID, blockID, "list")
	if err != nil {
		return PubList{}, err
	}
	limit := b.Limit
	if limit <= 0 {
		limit = 5
	}
	page, err := s.tables.Rows(ctx, p.openTable(b.ListID), tables.Query{ViewID: b.ViewID, Limit: limit})
	if err != nil {
		return PubList{}, err
	}
	out := PubList{Title: b.Title, Rows: []PubRow{}}
	if out.Title == "" {
		out.Title = page.Table.Title
	}
	// The date a row is about (an event's start, a task's due date): the
	// list's first date column, as the space's own list block.
	dated, timed := "", false
	for _, c := range page.Columns {
		if c.Kind == "date" || c.Kind == "datetime" {
			dated, timed = c.Key, c.Kind == "datetime"
			break
		}
	}
	for _, r := range page.Rows {
		row := PubRow{Title: titleOf(r.Data, "")}
		if v, ok := r.Data[dated].(string); ok && v != "" {
			if t, ok := parseWhen(v); ok {
				row.Date, row.Timed = &t, timed
			}
		}
		if row.Title == "" {
			continue
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// openTable opens a shown table for a visitor: the space's own
// permissions only, read by its people alike. The visitor is nobody,
// reading: rows with permissions of their own are left out (RowLevel
// answers none), and under content approval only approved rows or
// approved values show.
func (p *Publication) openTable(id int64) tables.Open {
	return func(ctx context.Context, q *store.Queries) (store.TblTable, tables.Access, error) {
		t, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: id, SpaceID: &p.spaceID})
		if err != nil || !p.ListShown(t.ID) || !publicTable(t) || p.access.at(nil) < acl.Read {
			return t, tables.Access{}, fault.NotFound
		}
		return t, tables.Access{Level: acl.Read, RowLevel: func(int64) acl.Level { return acl.None }}, nil
	}
}

// parseWhen reads a date or a date and time as the rows engine keeps
// them.
func parseWhen(v string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// pubBlock is a block of a kind on a page the link shows, if the link
// shows it (Publication.shownBlock).
func (s *Service) pubBlock(ctx context.Context, p *Publication, pageID int64, blockID, kind string) (Block, error) {
	c, err := s.PublicationContent(ctx, p, pageID)
	if err != nil {
		return Block{}, err
	}
	i := slices.IndexFunc(c.Blocks, func(b Block) bool { return b.ID == blockID && b.Kind == kind })
	if i < 0 {
		return Block{}, fault.NotFound
	}
	return c.Blocks[i], nil
}

// chooseIncluded settles what a space's link includes, as its manager
// chose and as the space is now: a table that has since got permissions
// of its own or left the home, a library that has, or a folder no longer
// there is left out, never shown.
func (s *Service) chooseIncluded(ctx context.Context, q *store.Queries, p *Publication, space store.Space, in Include) error {
	p.News = in.News
	parts, err := s.linkParts(ctx, q, space)
	if err != nil {
		return err
	}
	for _, id := range in.Lists {
		if i := slices.IndexFunc(parts.Lists, func(l LinkPart) bool { return l.ID == id }); i >= 0 {
			p.Lists = append(p.Lists, parts.Lists[i])
		}
	}
	if in.Files == nil || !p.images {
		return nil
	}
	i := slices.IndexFunc(parts.Libraries, func(l LinkPart) bool { return l.ID == in.Files.LibraryID })
	if i < 0 {
		return nil
	}
	f := &PubFolder{LibraryID: in.Files.LibraryID, Path: cleanFolder(in.Files.Path), Title: parts.Libraries[i].Title}
	if f.Path != "/" {
		f.Title = path.Base(f.Path)
	}
	p.Folder = f
	return nil
}

// publicLibrary opens the shared folder's library as the link's maker
// with a reader's rights, whatever the maker's own, for a path in the
// folder.
func (s *Service) publicLibrary(ctx context.Context, q *store.Queries, p *Publication, libID int64, at string) (opened, error) {
	f := p.Shared(libID)
	if f == nil || !within(f.Path, at) {
		return opened{}, fault.NotFound
	}
	o, err := s.openLibrary(ctx, q, p.maker, p.spaceID, libID, acl.Read)
	if err != nil || o.lib.ScopeID != nil {
		return opened{}, fault.NotFound
	}
	o.lv = acl.Read
	if o.fu, err = s.files.StorageUser(ctx, p.maker.files(), o.lib.StorageKey, files.PermRead); err != nil {
		return opened{}, err
	}
	return o, nil
}

// PublicFolder is a folder in the shared folder as a reader sees it,
// through a view (0: the library's default), at most limit items (0: all).
func (s *Service) PublicFolder(ctx context.Context, p *Publication, libID int64, at string, viewID int64, limit int) (Folder, error) {
	at = cleanFolder(at)
	q := store.New(s.pool)
	o, err := s.publicLibrary(ctx, q, p, libID, at)
	if err != nil {
		return Folder{}, err
	}
	f, err := s.folder(ctx, q, o, at, viewID, limit, 0)
	if err != nil {
		return Folder{}, notFoundFile(err)
	}
	return f, nil
}

// PublicLibraryBlock is a library block on a shown page of the shared
// folder's library: its folder where that is in the shared folder, else
// the shared folder itself (a home's "Latest files" shows what is
// shared).
func (s *Service) PublicLibraryBlock(ctx context.Context, p *Publication, pageID int64, blockID string) (Folder, error) {
	b, err := s.pubBlock(ctx, p, pageID, blockID, "library")
	if err != nil {
		return Folder{}, err
	}
	f := p.Shared(b.LibraryID)
	if f == nil {
		return Folder{}, fault.NotFound
	}
	at := cleanFolder(b.Path)
	if !within(f.Path, at) {
		at = f.Path
	}
	limit := b.Limit
	if limit <= 0 {
		limit = 5
	}
	return s.PublicFolder(ctx, p, b.LibraryID, at, b.ViewID, limit)
}

// PublicDownload opens a file in the shared folder to read, as a reader
// would get it (the last approved version under content approval).
func (s *Service) PublicDownload(ctx context.Context, p *Publication, libID int64, at string) (io.ReadCloser, files.Node, error) {
	at = cleanFolder(at)
	q := store.New(s.pool)
	o, err := s.publicLibrary(ctx, q, p, libID, at)
	if err != nil {
		return nil, files.Node{}, err
	}
	r, n, err := s.download(ctx, q, o, at, 0, "")
	if err != nil {
		return nil, files.Node{}, notFoundFile(err)
	}
	if n.IsDir {
		r.Close()
		return nil, files.Node{}, fault.NotFound
	}
	return r, n, nil
}

// notFoundFile turns a path that is not there, or not a file or folder as
// asked, into the link's not found: a visitor learns nothing more.
func notFoundFile(err error) error {
	if f, ok := fault.As(err); ok && f.Status >= 500 {
		return err
	}
	return fault.NotFound
}
