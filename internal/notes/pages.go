package notes

import (
	"bytes"
	"context"
	"errors"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/lookback"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/order"
)

// NotePageInfo is a page as a section's list shows it.
type NotePageInfo struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Snippet string    `json:"snippet"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	// Order is the page's place among its siblings (a key compared as
	// text; empty: none yet, after those with one).
	Order string `json:"order,omitempty"`
	// Level is how deep the page sits under other pages of the section
	// (0: at the section's top; 1: a subpage; ...), and Parent the page
	// it sits under.
	Level  int    `json:"level"`
	Parent string `json:"parent,omitempty"`
	// Placed: filed here from another section (its file lives there).
	Placed bool `json:"placed"`
	// Day is the page's day, in a diary's list by days (diary.go).
	Day string `json:"day,omitempty" doc:"The day of a diary's page, as 2026-12-23"`
}

// NotePageRef names a page and where it is, for backlinks and search.
type NotePageRef struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Notebook string `json:"notebook"`
	Section  string `json:"section"`
	Snippet  string `json:"snippet,omitempty"`
}

// NotePage is one page, opened.
type NotePage struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	FileID   int64     `json:"fileId"`
	Path     string    `json:"path" doc:"The page's file in the person's Files"`
	Notebook NoteRef   `json:"notebook"`
	Section  NoteRef   `json:"section"`
	CanEdit  bool      `json:"canEdit"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	ETag     string    `json:"etag"`
	// Doc is the page as the editor's document (ProseMirror JSON).
	Doc *doc.Node `json:"doc"`
	// YState is the co-editing state (Yjs) as of YSeq; absent until the
	// page is first opened by someone who may edit it.
	YState     []byte        `json:"ystate,omitempty"`
	YSeq       int64         `json:"yseq"`
	Backlinks  []NotePageRef `json:"backlinks"`
	Placements []NoteRef     `json:"placements" doc:"Other sections this page is filed in"`
	Tags       []string      `json:"tags" doc:"The tags in the page's own list (its file's tags:); those written in its text as #tag are in doc"`
}

// listed is one page file found under a section, before ordering.
type listed struct {
	node files.Node
	// rel is its path under the section, without ".md" ("Asthma/Acute
	// attack" for a subpage).
	rel string
}

// sectionFiles walks a section's folder and its subpage folders for page
// files. Subpages live in a folder named as their page, beside it
// (Asthma.md and Asthma/); a folder with no page of its name is a group.
func (s *Service) sectionFiles(ctx context.Context, u files.User, dir, rel string, depth int, out *[]listed) error {
	if depth > 16 {
		return nil // deeper than anyone nests pages; a loop of links would end here
	}
	_, children, err := s.files.List(ctx, u, dir)
	if err != nil {
		return err
	}
	for _, c := range children {
		if strings.HasPrefix(c.Name, ".") || c.Name == resourceDir {
			continue
		}
		r := c.Name
		if rel != "" {
			r = rel + "/" + c.Name
		}
		switch {
		case c.IsDir:
			if err := s.sectionFiles(ctx, u, c.Path, r, depth+1, out); err != nil {
				return err
			}
		case strings.HasSuffix(strings.ToLower(c.Name), ".md"):
			*out = append(*out, listed{node: c, rel: strings.TrimSuffix(r, path.Ext(r))})
		}
	}
	return nil
}

// Pages lists a section's pages in reading order: its own files (and
// subpages under their pages, reindexing any that changed), then pages
// filed here from elsewhere.
func (s *Service) Pages(ctx context.Context, u files.User, sectionID int64) ([]NotePageInfo, error) {
	sec, secEntry, err := s.visibleDir(ctx, u, sectionID, "section")
	if err != nil {
		return nil, err
	}
	var found []listed
	if err := s.sectionFiles(ctx, u, sec.Path, "", 0, &found); err != nil {
		return nil, err
	}
	rows, byID, err := s.rowsOf(ctx, u, found)
	if err != nil {
		return nil, err
	}
	out := s.inTreeOrder(rows, byID)
	placed, err := s.placedIn(ctx, u, secEntry, sectionID, byID)
	if err != nil {
		return nil, err
	}
	return append(out, placed...), nil
}

// rowsOf are the index's rows of these page files, any file that changed
// since it was indexed read again first, and the files by their ids.
func (s *Service) rowsOf(ctx context.Context, u files.User, found []listed) ([]store.NotePagesByFilesRow, map[int64]listed, error) {
	byID := map[int64]listed{}
	ids := make([]int64, 0, len(found))
	for _, f := range found {
		byID[f.node.ID] = f
		ids = append(ids, f.node.ID)
	}
	q := s.q()
	rows, err := q.NotePagesByFiles(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	known := map[int64]store.NotePagesByFilesRow{}
	for _, r := range rows {
		known[r.FileID] = r
	}
	stale := false
	for _, id := range ids {
		r, ok := known[id]
		n := byID[id].node
		if ok && r.Etag == n.ETag && r.Title == titleOf(n.Name) {
			continue
		}
		// Read again after this whether it worked or not: the observer
		// may have indexed it meanwhile (TestIndexRace).
		stale = true
		if _, err := s.indexNode(ctx, u, n); err != nil {
			s.log.WarnContext(ctx, "notes: page not indexed", "path", n.Path, "err", err)
		}
	}
	if stale {
		if rows, err = q.NotePagesByFiles(ctx, ids); err != nil {
			return nil, nil, err
		}
	}
	return rows, byID, nil
}

// inTreeOrder orders a section's pages: siblings by their order keys
// (pages without one after, by their place before syntax v2, then by
// when they were made), each page followed by its subpages.
func (s *Service) inTreeOrder(rows []store.NotePagesByFilesRow, byID map[int64]listed) []NotePageInfo {
	type node struct {
		row  store.NotePagesByFilesRow
		rel  string
		kids []*node
	}
	all := map[string]*node{}
	var nodes []*node
	for _, r := range rows {
		n := &node{row: r, rel: byID[r.FileID].rel}
		all[n.rel] = n
		nodes = append(nodes, n)
	}
	var top []*node
	for _, n := range nodes {
		// Under the page of the nearest folder above with a page of its
		// name; a folder without one (a group) does not nest.
		parent := path.Dir(n.rel)
		for parent != "." && all[parent] == nil {
			parent = path.Dir(parent)
		}
		if p := all[parent]; p != nil && parent != "." {
			p.kids = append(p.kids, n)
		} else {
			top = append(top, n)
		}
	}
	less := func(a, b *node) bool {
		x := orderedItem{key: a.row.OrderKey, position: a.row.Position}
		y := orderedItem{key: b.row.OrderKey, position: b.row.Position}
		if x.key != y.key || x.position != y.position || (x.key == "") != (y.key == "") {
			return lessOrdered(x, y)
		}
		if !a.row.CreatedAt.Equal(b.row.CreatedAt) {
			return a.row.CreatedAt.Before(b.row.CreatedAt)
		}
		return strings.ToLower(a.rel) < strings.ToLower(b.rel)
	}
	out := make([]NotePageInfo, 0, len(rows))
	var walk func(ns []*node, level int, parent string)
	walk = func(ns []*node, level int, parent string) {
		sort.SliceStable(ns, func(i, j int) bool { return less(ns[i], ns[j]) })
		for _, n := range ns {
			r := n.row
			out = append(out, NotePageInfo{ID: r.ID, Title: r.Title, Snippet: r.Snippet, Created: r.CreatedAt, Updated: r.UpdatedAt,
				Order: r.OrderKey, Level: level, Parent: parent})
			walk(n.kids, level+1, r.ID)
		}
	}
	walk(top, 0, "")
	return out
}

// placedIn are the pages filed in a section from elsewhere: by their
// also-in, and (until the migration writes those) by the placements of
// before syntax v2. Only pages u can see.
func (s *Service) placedIn(ctx context.Context, u files.User, sec store.NoteEntryRow, sectionID int64, own map[int64]listed) ([]NotePageInfo, error) {
	q := s.q()
	var fids []int64
	if place, ok := placeName(sec.Path); ok {
		rows, err := q.NotePagesAlsoIn(ctx, store.NotePagesAlsoInParams{StorageKey: sec.StorageKey, Place: place})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			fids = append(fids, r.FileID)
		}
	}
	legacy, err := q.NotePlacementsInSection(ctx, sectionID)
	if err != nil {
		return nil, err
	}
	for _, p := range legacy {
		fids = append(fids, p.FileID)
	}
	if len(fids) == 0 {
		return nil, nil
	}
	vis, err := s.files.ByIDs(ctx, u, fids)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, v := range vis {
		seen[v.ID] = true
	}
	prow, err := q.NotePagesByFiles(ctx, fids)
	if err != nil {
		return nil, err
	}
	var out []NotePageInfo
	for _, r := range prow {
		if seen[r.FileID] && own[r.FileID].node.ID == 0 {
			out = append(out, NotePageInfo{ID: r.ID, Title: r.Title, Snippet: r.Snippet, Created: r.CreatedAt, Updated: r.UpdatedAt, Placed: true})
			seen[r.FileID] = false
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return strings.ToLower(out[a].Title) < strings.ToLower(out[b].Title) })
	return out, nil
}

// placeName is a section's name in an also-in list, "Notebook/Section",
// from its storage path ("Notebooks/Notebook/Section").
func placeName(p string) (string, bool) {
	parts := strings.Split(p, "/")
	if len(parts) != 3 || parts[0] != Root {
		return "", false
	}
	return parts[1] + "/" + parts[2], true
}

// pageAt finds a page u can see: its index row and its file in u's tree.
func (s *Service) pageAt(ctx context.Context, u files.User, id string) (store.NotePageRow, files.Node, error) {
	row, err := s.q().NotePage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, files.Node{}, ErrNotFound
	}
	if err != nil {
		return row, files.Node{}, err
	}
	if _, ok := storagePlace(row.StorageKey, row.Path); !ok {
		return row, files.Node{}, ErrNotFound
	}
	ns, err := s.files.ByIDs(ctx, u, []int64{row.FileID})
	if err != nil {
		return row, files.Node{}, err
	}
	if len(ns) == 0 {
		return row, files.Node{}, ErrNotFound
	}
	return row, ns[0], nil
}

// canEdit: one may change the page's file.
func canEdit(n files.Node) bool { return n.Perm.Has(files.PermUpdate) }

// readFile reads a page file parsed, from the cache when this content was
// read before.
func (s *Service) readFile(ctx context.Context, u files.User, n files.Node) (*doc.File, files.Node, error) {
	if f := s.cache.get(n.ID, n.ETag); f != nil {
		return f, n, nil
	}
	content, n, err := s.readPage(ctx, u, n.Path)
	if err != nil {
		return nil, n, err
	}
	f := doc.Read(content)
	s.cache.put(n.ID, n.ETag, f)
	return f, n, nil
}

// Page opens a page: its document, where it is, its backlinks and the
// co-editing state.
func (s *Service) Page(ctx context.Context, u files.User, id string) (NotePage, error) {
	row, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return NotePage{}, err
	}
	f, n, err := s.readFile(ctx, u, n)
	if err != nil {
		return NotePage{}, err
	}
	d := f.Doc
	if n.ETag != row.Etag || titleOf(n.Name) != row.Title {
		e, err := s.fileEntry(ctx, n)
		if err != nil {
			return NotePage{}, err
		}
		ix, err := s.indexDoc(ctx, e, f.Meta, d, nil)
		switch {
		case lookback.Refused(err):
			// A copy keeps the index of that night; the page is the file's.
		case err != nil:
			return NotePage{}, err
		default:
			if ix.changed {
				s.reindexed(ctx, ix.id)
			}
			if ix.id != id {
				return NotePage{}, ErrNotFound
			}
			if row, err = s.q().NotePage(ctx, id); err != nil {
				return NotePage{}, err
			}
		}
	}
	p := NotePage{ID: id, Title: row.Title, FileID: n.ID, Path: n.Path, CanEdit: canEdit(n), Created: row.CreatedAt, Updated: row.UpdatedAt,
		ETag: n.ETag, Doc: d, Backlinks: []NotePageRef{}, Placements: []NoteRef{}, Tags: listTags(f.Meta)}
	p.Section, p.Notebook = s.whereIs(ctx, n.Path, row)
	y, err := s.q().NoteYState(ctx, id)
	if err != nil {
		return NotePage{}, err
	}
	p.YState, p.YSeq = y.Ystate, y.Yseq
	if p.Backlinks, err = s.backlinks(ctx, u, id); err != nil {
		return NotePage{}, err
	}
	if p.Placements, err = s.placements(ctx, u, row); err != nil {
		return NotePage{}, err
	}
	return p, nil
}

// whereIs names a page's section and notebook: the first two folders of
// its storage path under /Notebooks (a subpage's section is its page's),
// with their folders' ids.
func (s *Service) whereIs(ctx context.Context, userPath string, row store.NotePageRow) (NoteRef, NoteRef) {
	var sec, nb NoteRef
	if pl, ok := storagePlace(row.StorageKey, row.Path); ok {
		sec.Name, nb.Name = pl.section, pl.notebook
	}
	// The section's folder: up from the file as many levels as it is deep.
	id := row.ParentID
	parts := strings.Split(row.Path, "/")
	for i := len(parts) - 2; i > 2 && id != nil; i-- {
		e, err := s.q().NoteEntry(ctx, *id)
		if err != nil {
			id = nil
			break
		}
		id = e.ParentID
	}
	if id != nil {
		sec.ID = *id
		if e, err := s.q().NoteEntry(ctx, *id); err == nil && e.ParentID != nil {
			nb.ID = *e.ParentID
		}
	}
	_ = userPath
	return sec, nb
}

// refs describes pages u can see, by their file ids, in the given order.
func (s *Service) refs(ctx context.Context, u files.User, fileIDs []int64, byFile map[int64]NotePageRef) ([]NotePageRef, error) {
	vis, err := s.files.ByIDs(ctx, u, fileIDs)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(vis))
	for _, v := range vis {
		ids = append(ids, v.ID)
	}
	rows, err := s.q().EntriesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	// (A subpage's section is its page's, as in whereIs.)
	at := map[int64]place{}
	for _, e := range rows {
		at[e.ID], _ = storagePlace(e.StorageKey, e.Path)
	}
	out := []NotePageRef{}
	for _, f := range fileIDs {
		pl, ok := at[f]
		if !ok {
			continue
		}
		r := byFile[f]
		r.Section, r.Notebook = pl.section, pl.notebook
		out = append(out, r)
	}
	return out, nil
}

func (s *Service) backlinks(ctx context.Context, u files.User, id string) ([]NotePageRef, error) {
	rows, err := s.q().NoteBacklinks(ctx, &id)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	by := map[int64]NotePageRef{}
	for _, r := range rows {
		if r.ID == id {
			continue
		}
		ids = append(ids, r.FileID)
		by[r.FileID] = NotePageRef{ID: r.ID, Title: r.Title}
	}
	return s.refs(ctx, u, ids, by)
}

// placements are the other sections a page is filed in: its also-in,
// and the placements kept from before syntax v2.
func (s *Service) placements(ctx context.Context, u files.User, row store.NotePageRow) ([]NoteRef, error) {
	out := []NoteRef{}
	seen := map[int64]bool{}
	var secIDs []int64
	for _, place := range row.AlsoIn {
		e, err := s.q().NoteEntryByPath(ctx, store.NoteEntryByPathParams{StorageKey: row.StorageKey, Path: Root + "/" + place})
		if err == nil && kindOf(e.StorageKey, e.Path, e.IsDir) == "section" {
			secIDs = append(secIDs, e.ID)
		}
	}
	legacy, err := s.q().NotePlacementsOfPage(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	secIDs = append(secIDs, legacy...)
	vis, err := s.files.ByIDs(ctx, u, secIDs)
	if err != nil {
		return nil, err
	}
	for _, v := range vis {
		if !seen[v.ID] {
			seen[v.ID] = true
			out = append(out, NoteRef{ID: v.ID, Name: path.Base(path.Dir(v.Path)) + " / " + v.Name})
		}
	}
	return out, nil
}

// NewNotePage is a page to make.
type NewNotePage struct {
	Title string    `json:"title" maxLength:"200"`
	Doc   *doc.Node `json:"doc,omitempty" doc:"The first content; empty for a blank page"`
	// Key makes a request sent again land once (Idempotency-Key): the page
	// is the one this person's request with the same key made. Empty: a
	// page each time.
	Key string `json:"-"`
}

// askedSpace is the namespace of the ids of pages made under a key.
var askedSpace = uuid.MustParse("6e6f7465-6b65-4000-8000-686561727468")

// CreatePage makes a page in a section, last among its pages.
func (s *Service) CreatePage(ctx context.Context, u files.User, sectionID int64, in NewNotePage) (NotePage, error) {
	sec, _, err := s.visibleDir(ctx, u, sectionID, "section")
	if err != nil {
		return NotePage{}, err
	}
	meta := doc.Meta{}
	// In a section whose pages have order keys, the new page goes last;
	// in one without, the order of making already puts it there.
	if list, err := s.Pages(ctx, u, sectionID); err == nil {
		last := ""
		for _, p := range list {
			if p.Level == 0 && !p.Placed && p.Order > last {
				last = p.Order
			}
		}
		if last != "" {
			meta.Order = order.Between(last, "")
		}
	}
	if in.Key != "" {
		// The key is in the page's id, so the page itself says that it was
		// made. Asked after the listing above, which indexes a file left
		// unindexed.
		meta.ID = uuid.NewSHA1(askedSpace, []byte(strconv.FormatInt(u.ID, 10)+":"+in.Key)).String()
		if p, err := s.Page(ctx, u, meta.ID); !errors.Is(err, ErrNotFound) {
			return p, err
		}
	}
	id, n, err := s.writeNewPage(ctx, u, sec.Path, in.Title, meta, in.Doc, time.Time{})
	if err != nil {
		return NotePage{}, err
	}
	if in.Key != "" && id != meta.ID {
		// The same request, answered at the same time, was first.
		if p, err := s.Page(ctx, u, meta.ID); err == nil {
			return p, s.files.Delete(ctx, u, n.Path, nil)
		}
	}
	return s.Page(ctx, u, id)
}

// writeNewPage writes a new page file in a section folder (a free name
// from the title) and indexes it; it answers the page's id and its file.
// mtime is the file's time (zero: now); importers keep the original's.
func (s *Service) writeNewPage(ctx context.Context, u files.User, dir, title string, meta doc.Meta, d *doc.Node, mtime time.Time) (string, files.Node, error) {
	for tries := 0; ; tries++ {
		_, children, err := s.files.List(ctx, u, dir)
		if err != nil {
			return "", files.Node{}, err
		}
		taken := map[string]bool{}
		for _, c := range children {
			taken[strings.ToLower(c.Name)] = true
		}
		id, n, err := s.writePageAt(ctx, u, freePath(dir, pageFileName(title), func(n string) bool { return taken[n] }), meta, d, mtime)
		// Another page took the name since the listing: the next free one.
		if errors.Is(err, files.ErrPrecondition) && tries < 10 {
			continue
		}
		return id, n, err
	}
}

// writePageAt writes a new page file at p and indexes it; a file already
// there is refused (files.ErrPrecondition).
func (s *Service) writePageAt(ctx context.Context, u files.User, p string, meta doc.Meta, d *doc.Node, mtime time.Time) (string, files.Node, error) {
	if d == nil {
		d = doc.Empty()
	}
	if meta.ID == "" {
		meta.ID = uuid.NewString()
	}
	if meta.Created.IsZero() {
		meta.Created = time.Now().UTC().Truncate(time.Second)
	}
	content := doc.Render(meta, d)
	if len(content) > maxPage {
		return "", files.Node{}, ErrTooLarge // Notes could not open it again
	}
	n, _, err := s.files.Write(context.WithValue(ctx, savingKey{}, meta.ID), u, p, bytes.NewReader(content), int64(len(content)), files.WriteOptions{IfNoneMatch: "*", MTime: mtime})
	if err != nil {
		return "", files.Node{}, err
	}
	e, err := s.fileEntry(ctx, n)
	if err != nil {
		return "", files.Node{}, err
	}
	uid := u.ID
	ix, err := s.indexDoc(ctx, e, meta, d, &uid)
	if err != nil {
		return "", files.Node{}, err
	}
	return ix.id, n, nil
}

// NoteSave is an editor's save: the document, and the co-editing state it
// came from (folded into the stored state, so new editors start there).
type NoteSave struct {
	Doc *doc.Node `json:"doc" required:"true"`
	// YState and YSeq: the editor's whole state, including every update
	// up to YSeq. Empty for an editor without co-editing.
	YState []byte `json:"ystate,omitempty" maxLength:"16777216"`
	YSeq   int64  `json:"yseq,omitempty"`
}

// NoteSaved is the page after a save.
type NoteSaved struct {
	ETag    string    `json:"etag"`
	Updated time.Time `json:"updated"`
	// Written: the file changed (false when the document was the same).
	Written bool `json:"written"`
}

// SavePage writes the page's file from the editor's document, keeping
// every byte the editor did not change (doc.File.Save; docs/notes-v2.md,
// B3). A file changed outside since Notes last read it is not
// overwritten: the page is reindexed from the file and the editor told
// to reload (ErrChanged). The write is conditional on the version read,
// and Files keeps the content it replaces as a version (P5).
func (s *Service) SavePage(ctx context.Context, u files.User, id string, in NoteSave) (NoteSaved, error) {
	row, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return NoteSaved{}, err
	}
	if !canEdit(n) {
		return NoteSaved{}, ErrReadOnly
	}
	f, n, err := s.readFile(ctx, u, n)
	if err != nil {
		return NoteSaved{}, err
	}
	if n.ETag != row.Etag {
		if e, err := s.fileEntry(ctx, n); err == nil {
			if ix, err := s.indexDoc(ctx, e, f.Meta, f.Doc, nil); err == nil && ix.changed {
				s.reindexed(ctx, ix.id)
			}
		}
		return NoteSaved{}, ErrChanged
	}
	if len(in.YState) > 0 {
		// An editor's state from before an outside change: the change
		// dropped the stored state (reindexed), and the editor was told
		// to load the page again. Its document does not hold the outside
		// change, so it may not overwrite it (P5), and neither when
		// another editor has started a new state since. A state behind
		// the stored one is either that or a save overtaken by a newer.
		y, err := s.q().NoteYState(ctx, id)
		if err != nil {
			return NoteSaved{}, err
		}
		if y.Ystate == nil || in.YSeq < y.Yseq {
			return NoteSaved{}, ErrChanged
		}
	}
	out, err := s.write(ctx, u, id, n, f, in.Doc, doc.MetaChange{})
	if err != nil {
		return NoteSaved{}, err
	}
	if len(in.YState) > 0 {
		q := s.q()
		if _, err := q.FoldNoteYState(ctx, store.FoldNoteYStateParams{ID: id, Ystate: in.YState, Seq: in.YSeq}); err != nil {
			return NoteSaved{}, err
		}
		if err := q.DropNoteUpdates(ctx, store.DropNoteUpdatesParams{PageID: id, Seq: in.YSeq}); err != nil {
			return NoteSaved{}, err
		}
	}
	if out.Written && len(in.YState) == 0 {
		// Written without the co-editing state (a program's save): the
		// stored state no longer says what the file does, and the next
		// editor would open the text from before and save it back.
		s.reindexed(ctx, id)
	}
	if out.Written {
		s.tellViewers(ctx, id, "notes.saved", map[string]any{"page": id, "etag": out.ETag})
	}
	return out, nil
}

// write saves d (and the front matter change) into the page file read as
// f, conditional on its etag, and indexes what it wrote. The page's id
// and creation time go into the front matter with the first real change
// (a page from another tool may have neither). Links in the old note:
// form are written by name in the blocks that are written anew.
func (s *Service) write(ctx context.Context, u files.User, id string, n files.Node, f *doc.File, d *doc.Node, mc doc.MetaChange) (NoteSaved, error) {
	e, err := s.fileEntry(ctx, n)
	if err != nil {
		return NoteSaved{}, err
	}
	rw := s.linkWriter(ctx, u, e)
	saved := f.Save(d, doc.SaveOptions{Meta: mc, Rewrite: rw})
	if saved.Changed && (f.Meta.ID != id || !f.Meta.HasCreated()) {
		// The first real change of a page another tool made: its id and
		// creation time go in with it (never on their own: an opening
		// writes nothing, P1). A time of creation the file has stays as it
		// is written there.
		if f.Meta.ID != id {
			mc.ID = &id
		}
		if !f.Meta.HasCreated() {
			c := n.MTime.UTC().Truncate(time.Second)
			mc.Created = &c
		}
		saved = f.Save(d, doc.SaveOptions{Meta: mc, Rewrite: rw})
	}
	if saved.Refused != nil {
		// The file keeps its bytes; the person is told, and the editor
		// keeps the change unsaved.
		s.log.WarnContext(ctx, "notes: a save was refused, the file is unchanged", "page", id)
		return NoteSaved{}, ErrNotExact
	}
	if !saved.Changed {
		return NoteSaved{ETag: n.ETag, Updated: n.MTime}, nil
	}
	if len(saved.Bytes) > maxPage {
		return NoteSaved{}, ErrTooLarge // Notes could not open it again
	}
	wn, _, err := s.files.Write(context.WithValue(ctx, savingKey{}, id), u, n.Path, bytes.NewReader(saved.Bytes), int64(len(saved.Bytes)), files.WriteOptions{IfMatch: n.ETag})
	if errors.Is(err, files.ErrPrecondition) {
		return NoteSaved{}, ErrChanged
	}
	if err != nil {
		return NoteSaved{}, err
	}
	meta := f.Meta
	if mc.ID != nil {
		meta.ID = *mc.ID
	}
	if mc.Created != nil {
		meta.Created = *mc.Created
	}
	if mc.Order != nil {
		meta.Order = *mc.Order
	}
	if mc.AlsoIn != nil {
		meta.AlsoIn = *mc.AlsoIn
	}
	if mc.Tags != nil {
		meta.Tags = *mc.Tags
	}
	uid := u.ID
	e.etag, e.mtime, e.saved = wn.ETag, wn.MTime, true
	if _, err := s.indexDoc(ctx, e, meta, saved.Doc, &uid); err != nil {
		return NoteSaved{}, err
	}
	if saved.File != nil {
		// The next save starts from this one's own map: no reading again.
		s.cache.put(wn.ID, wn.ETag, saved.File)
	}
	return NoteSaved{ETag: wn.ETag, Updated: time.Now(), Written: true}, nil
}

// setMeta changes only a page's front matter (its order, its also-in):
// the body's bytes stay as they are.
func (s *Service) setMeta(ctx context.Context, u files.User, id string, mc doc.MetaChange) error {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	if !canEdit(n) {
		return ErrReadOnly
	}
	f, n, err := s.readFile(ctx, u, n)
	if err != nil {
		return err
	}
	_, err = s.write(ctx, u, id, n, f, f.Doc, mc)
	return err
}

// NotePageChange renames a page, moves it to another section or changes its
// place in the list.
type NotePageChange struct {
	Title     string `json:"title,omitempty" maxLength:"200"`
	SectionID int64  `json:"sectionId,omitempty"`
	// After puts the page just after its sibling with this id; "" puts
	// it first.
	After *string `json:"after,omitempty" doc:"Put the page after the page with this id; empty puts it first"`
	// AddTag and RemoveTag change the page's own list of tags by one, so
	// two people at once keep both changes and a tag another tool wrote
	// stays as it is.
	AddTag    string `json:"addTag,omitempty" maxLength:"100" doc:"Put a tag in the page's own list (its file's tags:)"`
	RemoveTag string `json:"removeTag,omitempty" maxLength:"100" doc:"Take a tag out of the page's own list"`
}

// ChangePage applies a NotePageChange.
func (s *Service) ChangePage(ctx context.Context, u files.User, id string, in NotePageChange) (NotePage, error) {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return NotePage{}, err
	}
	if in.SectionID != 0 {
		if n, err = s.movePage(ctx, u, n, in.SectionID); err != nil {
			return NotePage{}, err
		}
	}
	if in.Title != "" && in.Title != titleOf(n.Name) {
		to, err := s.freeFor(ctx, u, n, path.Dir(n.Path), pageFileName(in.Title))
		if err != nil {
			return NotePage{}, err
		}
		if to != n.Path {
			if n, err = s.moveWithSubpages(ctx, u, n, to); err != nil {
				return NotePage{}, err
			}
		}
	}
	if in.AddTag != "" || in.RemoveTag != "" {
		if err := s.changeTags(ctx, u, id, in.AddTag, in.RemoveTag); err != nil {
			return NotePage{}, err
		}
	}
	if in.After != nil {
		if err := s.movePageAfter(ctx, u, id, *in.After); err != nil {
			return NotePage{}, err
		}
	}
	return s.Page(ctx, u, id)
}

// movePageAfter gives a page the order key that puts it just after a
// sibling (after "": first). When its siblings have no keys yet, they all
// get theirs first, in the order shown, so every move after that is one
// file's change.
func (s *Service) movePageAfter(ctx context.Context, u files.User, id, after string) error {
	row, _, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	sec, _ := s.whereIs(ctx, "", row)
	list, err := s.Pages(ctx, u, sec.ID)
	if err != nil {
		return err
	}
	parent := ""
	for _, p := range list {
		if p.ID == id {
			parent = p.Parent
		}
	}
	var sib []NotePageInfo
	for _, p := range list {
		if p.ID != id && p.Parent == parent && !p.Placed {
			sib = append(sib, p)
		}
	}
	at := 0
	if after != "" {
		at = -1
		for i, p := range sib {
			if p.ID == after {
				at = i + 1
			}
		}
		if at < 0 {
			return ErrNotFound
		}
	}
	items := make([]orderedItem, len(sib))
	for i, p := range sib {
		items[i] = orderedItem{key: p.Order}
	}
	key, missing := placeKeys(items, at)
	if missing {
		keys := spreadKeys(len(sib))
		for i, p := range sib {
			k := keys[i]
			if p.Order == k {
				continue
			}
			if err := s.setMeta(ctx, u, p.ID, doc.MetaChange{Order: &k}); err != nil {
				return err
			}
			items[i].key = k
		}
		key, _ = placeKeys(items, at)
	}
	return s.setMeta(ctx, u, id, doc.MetaChange{Order: &key})
}

// placeKeys is the key for a place among siblings in order (at: how many
// come before it); missing when a sibling it must sort among has none.
func placeKeys(sib []orderedItem, at int) (string, bool) {
	for _, x := range sib {
		if x.key == "" {
			return "", true
		}
	}
	a, b := "", ""
	if at > 0 {
		a = sib[at-1].key
	}
	if at < len(sib) {
		b = sib[at].key
	}
	return order.Between(a, b), false
}

// spreadKeys are n order keys evenly apart.
func spreadKeys(n int) []string { return order.Spread(n) }

// movePage moves a page's file to another section. The files it shows are
// beside its folder ("../_resources/"): another notebook's there, and a
// section's own for a subpage. Where that is another folder they are
// copied to it (other pages may still use the originals). Its subpages go
// with it.
func (s *Service) movePage(ctx context.Context, u files.User, n files.Node, sectionID int64) (files.Node, error) {
	sec, _, err := s.visibleDir(ctx, u, sectionID, "section")
	if err != nil {
		return n, err
	}
	fromDir := path.Dir(n.Path)
	if sec.Path == fromDir {
		return n, nil
	}
	to, err := s.freeFor(ctx, u, n, sec.Path, n.Name)
	if err != nil {
		return n, err
	}
	if err := s.takePageResources(ctx, u, n, sec.Path); err != nil {
		return n, err
	}
	return s.moveWithSubpages(ctx, u, n, to)
}

// subpagesPath is where the folder of a page's subpages is: beside it,
// with its name.
func subpagesPath(page string) string { return strings.TrimSuffix(page, path.Ext(page)) }

// freeFor is a free path for page n in dir, as name or with a number; for a
// page with subpages one that is free for their folder too.
func (s *Service) freeFor(ctx context.Context, u files.User, n files.Node, dir, name string) (string, error) {
	_, children, err := s.files.List(ctx, u, dir)
	if err != nil {
		return "", err
	}
	kids, err := s.files.Stat(ctx, u, subpagesPath(n.Path))
	if err != nil && !errors.Is(err, files.ErrNotFound) {
		return "", err
	}
	taken := map[string]bool{}
	for _, c := range children {
		switch {
		case c.ID == n.ID || kids.IsDir && c.ID == kids.ID:
		case c.IsDir && kids.IsDir:
			taken[strings.ToLower(c.Name+path.Ext(name))] = true
		default:
			taken[strings.ToLower(c.Name)] = true
		}
	}
	return freePath(dir, name, func(x string) bool { return taken[x] }), nil
}

// moveWithSubpages moves a page's file to another name or folder, and the
// folder of its subpages with it, the folder first (docs/notes-v2.md,
// "Subpages").
func (s *Service) moveWithSubpages(ctx context.Context, u files.User, n files.Node, to string) (files.Node, error) {
	kids, err := s.files.Stat(ctx, u, subpagesPath(n.Path))
	if err != nil && !errors.Is(err, files.ErrNotFound) {
		return n, err
	}
	if !kids.IsDir {
		moved, _, err := s.files.Move(ctx, u, n.Path, to, false, nil)
		return moved, err
	}
	pages, was, err := s.linksBefore(ctx, u, kids.Path)
	if err != nil {
		return n, err
	}
	// The folder holds the files that deeper subpages show; those of the
	// first level are beside it.
	for _, p := range pages {
		if path.Dir(p.node.Path) == kids.Path {
			if err := s.takePageResources(ctx, u, p.node, subpagesPath(to)); err != nil {
				return n, err
			}
		}
	}
	if _, _, err := s.files.Move(ctx, u, kids.Path, subpagesPath(to), false, nil); err != nil {
		return n, err
	}
	// From here on both go, or neither.
	ctx = context.WithoutCancel(ctx)
	moved, _, err := s.files.Move(ctx, u, n.Path, to, false, nil)
	if err != nil {
		if _, _, back := s.files.Move(ctx, u, subpagesPath(to), kids.Path, false, nil); back != nil {
			s.log.ErrorContext(ctx, "notes: subpages moved without their page", "path", to, "err", back)
		}
		return n, err
	}
	s.relink(ctx, u, was)
	return moved, nil
}

// takePageResources copies the files a page shows to where its addresses
// for them lead from another folder, when that is another place.
func (s *Service) takePageResources(ctx context.Context, u files.User, n files.Node, toDir string) error {
	fromDir := path.Dir(n.Path)
	if path.Dir(fromDir) == path.Dir(toDir) {
		return nil
	}
	content, _, err := s.readPage(ctx, u, n.Path)
	if err != nil {
		return err
	}
	_, d := doc.Parse(content)
	return s.copyResources(ctx, u, doc.Resources(d), fromDir, path.Dir(toDir))
}

// copyResources copies a page's files (relative to the page's folder)
// into the _resources of another folder, a notebook or for subpages a
// section, keeping their names.
func (s *Service) copyResources(ctx context.Context, u files.User, srcs []string, pageDir, toNotebook string) error {
	if len(srcs) == 0 {
		return nil
	}
	if _, err := s.files.Mkdir(ctx, u, toNotebook+"/"+resourceDir); err != nil && !errors.Is(err, files.ErrExists) {
		return err
	}
	for _, src := range srcs {
		from := path.Join(pageDir, src)
		if !strings.HasPrefix(src, "../"+resourceDir+"/") {
			continue
		}
		to := toNotebook + "/" + resourceDir + "/" + path.Base(from)
		if _, _, err := s.files.Copy(ctx, u, from, to, false, nil); err != nil && !errors.Is(err, files.ErrExists) && !errors.Is(err, files.ErrNotFound) {
			return err
		}
	}
	return nil
}

// DeletePage sends a page's file to the trash.
func (s *Service) DeletePage(ctx context.Context, u files.User, id string) error {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	return s.files.Delete(ctx, u, n.Path, nil)
}

// PageByFile finds the page of a file u sees (Files opens .md pages in
// Notes).
func (s *Service) PageByFile(ctx context.Context, u files.User, fileID int64) (string, error) {
	ns, err := s.files.ByIDs(ctx, u, []int64{fileID})
	if err != nil {
		return "", err
	}
	if len(ns) == 0 {
		return "", ErrNotFound
	}
	e, err := s.q().NoteEntry(ctx, fileID)
	if err != nil {
		return "", ErrNotFound
	}
	if _, ok := storagePlace(e.StorageKey, e.Path); !ok {
		return "", ErrNotFound
	}
	ix, err := s.indexNode(ctx, u, ns[0])
	if lookback.Refused(err) {
		// A copy keeps the index of that night.
		p, err := s.q().NotePageByFile(ctx, fileID)
		if err != nil {
			return "", ErrNotFound
		}
		return p.ID, nil
	}
	if err != nil {
		return "", err
	}
	return ix.id, nil
}

// File placements: a page filed in other sections too (TriliumNext's
// clone), written in its front matter's also-in.

// ErrPlaceElsewhere: also-in names sections of the page's own notebooks.
var ErrPlaceElsewhere = fault.Invalid("place_elsewhere", "A page can be filed only in sections of its owner's notebooks")

// Place files a page in another section too.
func (s *Service) Place(ctx context.Context, u files.User, id string, sectionID int64) error {
	row, _, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	sec, e, err := s.visibleDir(ctx, u, sectionID, "section")
	if err != nil {
		return err
	}
	if !sec.Perm.Has(files.PermCreate) {
		return files.ErrForbidden
	}
	if row.ParentID != nil && *row.ParentID == sectionID {
		return nil
	}
	place, ok := placeName(e.Path)
	if !ok || e.StorageKey != row.StorageKey {
		return ErrPlaceElsewhere
	}
	places, err := s.allPlaces(ctx, row)
	if err != nil {
		return err
	}
	for _, p := range places {
		if p == place {
			return s.foldLegacyPlacements(ctx, u, row, places)
		}
	}
	return s.foldLegacyPlacements(ctx, u, row, append(places, place))
}

// Unplace takes a page out of a section it was filed in.
func (s *Service) Unplace(ctx context.Context, u files.User, id string, sectionID int64) error {
	row, _, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	sec, e, err := s.visibleDir(ctx, u, sectionID, "section")
	if err != nil {
		return err
	}
	if !sec.Perm.Has(files.PermCreate) {
		return files.ErrForbidden
	}
	place, _ := placeName(e.Path)
	places, err := s.allPlaces(ctx, row)
	if err != nil {
		return err
	}
	keep := []string{}
	for _, p := range places {
		if p != place {
			keep = append(keep, p)
		}
	}
	if len(keep) == len(places) {
		return ErrNotFound
	}
	return s.foldLegacyPlacements(ctx, u, row, keep)
}

// allPlaces is a page's also-in with the placements kept from before
// syntax v2 added (as "Notebook/Section").
func (s *Service) allPlaces(ctx context.Context, row store.NotePageRow) ([]string, error) {
	out := append([]string{}, row.AlsoIn...)
	legacy, err := s.q().NotePlacementsOfPage(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	var add []string
	for _, id := range legacy {
		e, err := s.q().NoteEntry(ctx, id)
		if err != nil || e.StorageKey != row.StorageKey {
			continue
		}
		if p, ok := placeName(e.Path); ok && !contains(out, p) && !contains(add, p) {
			add = append(add, p)
		}
	}
	// The file's own first, as it has them; the database's after, by name,
	// so a run stopped and run again writes the same list.
	sort.Strings(add)
	return append(out, add...), nil
}

// foldLegacyPlacements writes a page's placements into its also-in and
// drops the ones the database kept: from then on the file says them all.
func (s *Service) foldLegacyPlacements(ctx context.Context, u files.User, row store.NotePageRow, places []string) error {
	if err := s.setMeta(ctx, u, row.ID, doc.MetaChange{AlsoIn: &places}); err != nil {
		return err
	}
	return s.q().DeleteNotePlacementsOfPage(ctx, row.ID)
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
