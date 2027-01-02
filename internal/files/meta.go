package files

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/plaintext"
)

// Extras is what hangs on files besides their content, read for a whole
// listing in a few queries: favourites, tags, comment counts.
type Extras struct {
	Favourite map[int64]bool
	Tags      map[int64][]Tag
	Comments  map[int64]int64
	// ShareTypes are the kinds of a file's live shares (user, group,
	// team, link, email, remote), each once: the people and globe marks
	// of listings and WebDAV's oc:share-types.
	ShareTypes map[int64][]string
}

// Tag is a tag: one for the server, seen by who made it and on the files
// that carry it.
type Tag struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Files int64  `json:"files,omitempty"`
}

// ExtrasOf reads the extras of the given files for one person.
func (s *Service) ExtrasOf(ctx context.Context, u User, ids []int64) (Extras, error) {
	q := store.New(s.pool)
	x := Extras{Favourite: map[int64]bool{}, Tags: map[int64][]Tag{}, Comments: map[int64]int64{}, ShareTypes: map[int64][]string{}}
	if len(ids) == 0 {
		return x, nil
	}
	// Favourites and share kinds come in one statement (FileMarks), so
	// the marks cost a listing nothing over the star alone.
	marks, err := q.FileMarks(ctx, store.FileMarksParams{UserID: u.ID, Ids: ids})
	if err != nil {
		return x, err
	}
	for _, m := range marks {
		if m.Mark == "favourite" {
			x.Favourite[m.FileID] = true
		} else {
			x.ShareTypes[m.FileID] = append(x.ShareTypes[m.FileID], m.Mark)
		}
	}
	tags, err := q.TagsOfFiles(ctx, store.TagsOfFilesParams{UserID: u.ID, Ids: ids})
	if err != nil {
		return x, err
	}
	for _, t := range tags {
		x.Tags[t.FileID] = append(x.Tags[t.FileID], Tag{ID: t.ID, Name: t.Name})
	}
	counts, err := q.CommentCounts(ctx, ids)
	if err != nil {
		return x, err
	}
	for _, c := range counts {
		x.Comments[c.FileID] = c.N
	}
	return x, nil
}

// SetFavourite marks or unmarks a file or folder.
func (s *Service) SetFavourite(ctx context.Context, u User, p string, on bool) (Node, error) {
	if u.Scoped() {
		// A link's visitor acts with the owner's id: the stars are the
		// owner's own, not the visitor's to set.
		return Node{}, ErrForbidden
	}
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return Node{}, err
	}
	q := store.New(s.pool)
	if on {
		err = q.AddFavourite(ctx, store.AddFavouriteParams{UserID: u.ID, FileID: n.ID})
	} else {
		err = q.RemoveFavourite(ctx, store.RemoveFavouriteParams{UserID: u.ID, FileID: n.ID})
	}
	return n, err
}

// ByIDs turns file ids back into one's own paths, leaving out what one can
// no longer see. A file of a space's library that is not in one's Files is
// found too, at its place under SpaceRoot (reach.go).
func (s *Service) ByIDs(ctx context.Context, u User, ids []int64) ([]Node, error) {
	if len(ids) == 0 {
		return []Node{}, nil
	}
	rows, err := store.New(s.pool).EntriesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out, err := s.visible(ctx, u, rows)
	if err != nil {
		return nil, err
	}
	more, err := s.reachedNodes(ctx, u, rows, out)
	return append(out, more...), err
}

// visible keeps the entries one can see, each with its path in one's tree.
func (s *Service) visible(ctx context.Context, u User, rows []store.FsEntry) ([]Node, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(rows))
	for _, e := range rows {
		if m := seenThrough(ms, e); m != nil && !u.hides(e.StorageKey, e.Path) {
			out = append(out, node(m, e))
		}
	}
	return out, s.markFindings(ctx, out)
}

// seenThrough is the first mount of ms (longest point first) that shows
// the entry, or nil when none does.
func seenThrough(ms []*mount, e store.FsEntry) *mount {
	for _, m := range ms {
		if m.key != e.StorageKey {
			continue
		}
		if m.root != "" && e.Path != m.root && !strings.HasPrefix(e.Path, m.root+"/") {
			continue
		}
		return m
	}
	return nil
}

// Favourites lists one's favourites.
func (s *Service) Favourites(ctx context.Context, u User) ([]Node, error) {
	if u.Scoped() {
		// Not the visitor's (SetFavourite).
		return []Node{}, nil
	}
	ids, err := store.New(s.pool).AllFavourites(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	return s.ByIDs(ctx, u, ids)
}

// StorageKeys are the storages a person sees anything of: Notes narrows
// its search to them before checking each hit with ByIDs.
func (s *Service) StorageKeys(ctx context.Context, u User) ([]string, error) { return s.keysOf(ctx, u) }

// keysOf are the storages one can see.
func (s *Service) keysOf(ctx context.Context, u User) ([]string, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var keys []string
	for _, m := range ms {
		if !seen[m.key] {
			seen[m.key] = true
			keys = append(keys, m.key)
		}
	}
	return keys, nil
}

// Search finds files and folders by name across everything one can see
// that Hearth has listed (external storage is searched as far as it was
// browsed): the first page of SearchPage.
func (s *Service) Search(ctx context.Context, u User, q string, limit int32) ([]Node, error) {
	out, _, err := s.SearchPage(ctx, u, q, limit, nil)
	return out, err
}

// NameCursor is where a name search goes on from: the order's key of the
// last row of the page before (an exact name, its time, its id).
type NameCursor struct {
	Similar bool      `json:"s,omitempty"`
	Exact   bool      `json:"e"`
	Mtime   time.Time `json:"m"`
	ID      int64     `json:"i"`
}

// SearchPage is one page of a search by name: up to limit entries after
// the cursor (nil: from the start), and the cursor of the next page (nil
// when this is the last). The mount table narrows the statement itself
// (SearchNamesPage: each storage only inside the roots one sees it at),
// so the cost is independent of the number of shares. Only an empty
// first page tries a second lookup for one typing mistake in a word.
func (s *Service) SearchPage(ctx context.Context, u User, q string, limit int32, after *NameCursor) ([]Node, *NameCursor, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []Node{}, nil, nil
	}
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	keys, roots := make([]string, len(ms)), make([]string, len(ms))
	for i, m := range ms {
		keys[i], roots[i] = m.key, m.root
	}
	arg := store.SearchNamesPageParams{Keys: keys, Roots: roots, Pattern: likeEscape(q), Name: q, Lim: limit + 1}
	if after != nil {
		arg.After, arg.AfterExact, arg.AfterMtime, arg.AfterID = true, after.Exact, after.Mtime, after.ID
	}
	if after != nil && after.Similar {
		return s.similarNames(ctx, u, arg)
	}
	rows, err := store.New(s.pool).SearchNamesPage(ctx, arg)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 && after == nil {
		return s.similarNames(ctx, u, arg)
	}
	// One row more than the page says whether there is a next one.
	var next *NameCursor
	if len(rows) > int(limit) {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = &NameCursor{Exact: last.Exact, Mtime: last.FsEntry.Mtime, ID: last.FsEntry.ID}
	}
	entries := make([]store.FsEntry, len(rows))
	for i, r := range rows {
		entries[i] = r.FsEntry
	}
	// visible places each row under its mount (and keeps the one rule
	// for what is seen); the statement has already left out the rest.
	out, err := s.visible(ctx, u, entries)
	return out, next, err
}

func (s *Service) similarNames(ctx context.Context, u User, arg store.SearchNamesPageParams) ([]Node, *NameCursor, error) {
	patterns := typoPatterns(arg.Name)
	if len(patterns) == 0 {
		return []Node{}, nil, nil
	}
	rows, err := store.New(s.pool).SearchSimilarNamesPage(ctx, store.SearchSimilarNamesPageParams{
		Keys: arg.Keys, Roots: arg.Roots, Name: arg.Name, Patterns: patterns, Lim: arg.Lim,
		After: arg.After, AfterMtime: arg.AfterMtime, AfterID: arg.AfterID,
	})
	if err != nil {
		return nil, nil, err
	}
	var next *NameCursor
	if len(rows) == int(arg.Lim) && len(rows) > 1 {
		rows = rows[:len(rows)-1]
		last := rows[len(rows)-1]
		next = &NameCursor{Similar: true, Mtime: last.Mtime, ID: last.ID}
	}
	out, err := s.visible(ctx, u, rows)
	return out, next, err
}

// A fallback for a single misspelt word. Every LIKE pattern has at
// least three consecutive letters for fs_entries_name_trgm, even when
// the changed letter is in the middle. The bounds also limit the work
// per keystroke. Names with punctuation are always searched literally.
func typoPatterns(q string) []string {
	word := []rune(strings.ToLower(q))
	if len(word) < 6 || len(word) > 24 {
		return nil
	}
	for _, r := range word {
		if !unicode.IsLetter(r) {
			return nil
		}
	}
	patterns := make([]string, 0, 4*len(word))
	add := func(s string) { patterns = append(patterns, "%"+s+"%") }
	for i, r := range word {
		left, right := string(word[:i]), string(word[i+1:])
		// An extra or wrong letter, a missing one, or a transposition.
		if i == 0 || r != word[i-1] {
			add(left + right)
		}
		if i > 0 && i < len(word)-1 {
			add(left + "_" + right)
		}
		if i+1 < len(word) {
			add(left + string(r) + "_" + right)
			if r != word[i+1] {
				add(left + string(word[i+1]) + string(r) + string(word[i+2:]))
			}
		}
	}
	return patterns
}

// likeEscape stops % and _ typed in a search acting as wildcards.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// NotesRoot is the folder, in each person's home storage, that holds
// their notebooks (Notes' area: internal/notes, Root). It lives here so
// Files can leave that area out of Recent without importing Notes.
const NotesRoot = "Notebooks"

// Recent lists the files changed most recently that one can see, other
// than those in Notes' area (NotesRoot of any home storage, a shared
// notebook's too): note pages and their resources are files, but Notes
// lists its own recent pages, and Home's Recent and the apps' would
// otherwise fill with them.
func (s *Service) Recent(ctx context.Context, u User, limit int32) ([]Node, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	p := store.RecentFilesParams{Keys: make([]string, len(ms)), Roots: make([]string, len(ms)), Lim: limit * 3, NotesRoot: NotesRoot}
	for i, m := range ms {
		p.Keys[i], p.Roots[i] = m.key, m.root
	}
	rows, err := store.New(s.pool).RecentFiles(ctx, p)
	if err != nil {
		return nil, err
	}
	out, err := s.visible(ctx, u, rows)
	if len(out) > int(limit) {
		out = out[:limit]
	}
	return out, err
}

// The kinds RecentOf is asked for (the database's file_kind).
const (
	KindDocument = "document"
	KindPDF      = "pdf"
	KindPicture  = "picture"
)

// Used is a file someone opened, edited or shared, and when.
type Used struct {
	ID int64
	At time.Time
}

// RecentOf lists the newest files of one kind: the ones changed last,
// among them the ones used since they changed.
func (s *Service) RecentOf(ctx context.Context, u User, kind string, used []Used, limit int32) ([]Node, error) {
	out, _, err := s.RecentPage(ctx, u, kind, "", used, 0, limit)
	return out, err
}

// RecentPage is a page of RecentOf's list: the limit files after the first
// skip, only those with words in their names when there are any, and
// whether more follow.
func (s *Service) RecentPage(ctx context.Context, u User, kind, words string, used []Used, skip, limit int32) ([]Node, bool, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, false, err
	}
	// One row more than the page says whether there is a next one.
	p := store.RecentFilesOfKindParams{Kind: kind, Pattern: likeEscape(strings.TrimSpace(words)), Skip: skip, Lim: limit + 1, NotesRoot: NotesRoot,
		Keys: make([]string, len(ms)), Roots: make([]string, len(ms)), UsedIds: make([]int64, len(used)), UsedAt: make([]time.Time, len(used))}
	for i, m := range ms {
		p.Keys[i], p.Roots[i] = m.key, m.root
	}
	for i, x := range used {
		p.UsedIds[i], p.UsedAt[i] = x.ID, x.At
	}
	rows, err := store.New(s.pool).RecentFilesOfKind(ctx, p)
	if err != nil {
		return nil, false, err
	}
	more := len(rows) > int(limit)
	out, err := s.visible(ctx, u, rows[:min(len(rows), int(limit))])
	return out, more, err
}

// ----------------------------------------------------------------- tags --

// Tags lists the tags u sees, those they made and those on files they can
// open, with how many of those files carry each. Everyone else's are not
// told of, by name or by number.
func (s *Service) Tags(ctx context.Context, u User) ([]Tag, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	keys, roots := make([]string, len(ms)), make([]string, len(ms))
	for i, m := range ms {
		keys[i], roots[i] = m.key, m.root
	}
	q := store.New(s.pool)
	// Libraries opened from their space alone (reach.go).
	if s.reach != nil && u.scope == nil {
		libs, err := q.TaggedLibraries(ctx, keys)
		if err != nil {
			return nil, err
		}
		for _, key := range libs {
			switch _, err := s.reached(ctx, u, key); {
			case err == nil:
				keys, roots = append(keys, key), append(roots, "")
			case !errors.Is(err, ErrNotFound):
				return nil, err
			}
		}
	}
	rows, err := q.VisibleTags(ctx, store.VisibleTagsParams{UserID: u.ID, Keys: keys, Roots: roots})
	if err != nil {
		return nil, err
	}
	out := make([]Tag, len(rows))
	for i, r := range rows {
		out[i] = Tag{ID: r.ID, Name: r.Name, Files: r.Files}
	}
	return out, nil
}

// MakeTag makes a tag u's own. One of that name that is there already,
// whoever's it is, becomes theirs too, and nothing says that it was.
func (s *Service) MakeTag(ctx context.Context, u User, name string) (Tag, error) {
	name, err := tagName(name)
	if err != nil {
		return Tag{}, err
	}
	t, err := store.New(s.pool).OwnTag(ctx, store.OwnTagParams{UserID: u.ID, Name: name})
	return Tag{ID: t.TagID, Name: t.Name}, err
}

func tagName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 {
		return "", fault.Invalid("tag_name", "Use 1 to 64 characters")
	}
	return name, nil
}

// SetTag puts a tag on a file or takes it off. Taking off one that is not
// on it answers ErrNotFound, unless it is u's own.
func (s *Service) SetTag(ctx context.Context, u User, p string, name string, on bool) (Tag, error) {
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return Tag{}, err
	}
	q := store.New(s.pool)
	if on {
		t, err := s.MakeTag(ctx, u, name)
		if err != nil {
			return Tag{}, err
		}
		return t, q.TagFile(ctx, store.TagFileParams{FileID: n.ID, TagID: t.ID})
	}
	if name, err = tagName(name); err != nil {
		return Tag{}, err
	}
	id, err := q.UntagFile(ctx, store.UntagFileParams{FileID: n.ID, Name: name})
	if db.NotFound(err) {
		var own store.OwnTagNamedRow
		own, err = q.OwnTagNamed(ctx, store.OwnTagNamedParams{UserID: u.ID, Name: name})
		id = own.TagID
	}
	if db.NotFound(err) {
		return Tag{}, ErrNotFound
	}
	return Tag{ID: id, Name: name}, err
}

// Tagged lists the files one can see that carry a tag; none for a tag that
// is not there or that one may not know of, alike.
func (s *Service) Tagged(ctx context.Context, u User, tagID int64) ([]Node, error) {
	ids, err := store.New(s.pool).FilesWithTag(ctx, tagID)
	if err != nil {
		return nil, err
	}
	return s.ByIDs(ctx, u, ids)
}

// ------------------------------------------------------------- comments --

// Comment is one comment on a file.
type Comment struct {
	ID         int64      `json:"id"`
	Author     string     `json:"author"`
	AuthorName string     `json:"authorName"`
	Body       string     `json:"body"`
	CreatedAt  time.Time  `json:"createdAt"`
	EditedAt   *time.Time `json:"editedAt,omitempty"`
	Mine       bool       `json:"mine"`
}

// Comments lists a file's comments, oldest first.
func (s *Service) Comments(ctx context.Context, u User, p string) ([]Comment, error) {
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return nil, err
	}
	rows, err := store.New(s.pool).ListComments(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Comment, len(rows))
	for i, r := range rows {
		out[i] = Comment{ID: r.ID, Author: r.Author, AuthorName: r.AuthorName, Body: r.Body, CreatedAt: r.CreatedAt, EditedAt: r.EditedAt,
			Mine: r.AuthorID != nil && *r.AuthorID == u.ID}
	}
	return out, nil
}

func cleanComment(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" || len([]rune(body)) > 10000 {
		return "", fault.Invalid("comment", "Write 1 to 10000 characters")
	}
	return body, nil
}

// AddComment comments on a file (anyone who can see it may). The text is
// kept as written, Markdown and all; the activity quotes it in plain
// words.
func (s *Service) AddComment(ctx context.Context, u User, p, body string) (Comment, error) {
	body, err := cleanComment(body)
	if err != nil {
		return Comment{}, err
	}
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Comment{}, err
	}
	e, err := s.ensure(ctx, l.m.key, l.m.backend, l.inner)
	if err != nil {
		return Comment{}, err
	}
	author := u.ID
	c, err := store.New(s.pool).AddComment(ctx, store.AddCommentParams{FileID: e.ID, AuthorID: &author, Body: body})
	if err != nil {
		return Comment{}, err
	}
	s.activity(ctx, u, l, "commented", &e, map[string]any{"comment": truncate(plaintext.Line(body), 200)})
	return Comment{ID: c.ID, Author: u.Username, Body: c.Body, CreatedAt: c.CreatedAt, Mine: true}, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// comment loads a comment on a file one can see, and checks it is one's own.
func (s *Service) ownComment(ctx context.Context, u User, p string, id int64) error {
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return err
	}
	c, err := store.New(s.pool).GetComment(ctx, id)
	if db.NotFound(err) || (err == nil && c.FileID != n.ID) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if c.AuthorID == nil || *c.AuthorID != u.ID {
		return ErrForbidden
	}
	return nil
}

// EditComment changes one's own comment.
func (s *Service) EditComment(ctx context.Context, u User, p string, id int64, body string) error {
	body, err := cleanComment(body)
	if err != nil {
		return err
	}
	if err := s.ownComment(ctx, u, p, id); err != nil {
		return err
	}
	return store.New(s.pool).EditComment(ctx, store.EditCommentParams{ID: id, Body: body})
}

// DeleteComment removes one's own comment.
func (s *Service) DeleteComment(ctx context.Context, u User, p string, id int64) error {
	if err := s.ownComment(ctx, u, p, id); err != nil {
		return err
	}
	return store.New(s.pool).DeleteComment(ctx, id)
}
