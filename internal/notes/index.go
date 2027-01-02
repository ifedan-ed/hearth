package notes

import (
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/importer"
	"hearth/internal/notes/order"
)

// The index (docs/notes-v2.md, B1): what Notes keeps beside the files so
// lists, links and search are quick. It holds nothing the files do not:
// every row here is made from a page file (or a notebook's settings
// file) by indexDoc and indexNotebook, the only writers, and `hearth
// notes reindex` makes the same rows again from the files alone (P8,
// TestReindexEqualsIndex). Two things are kept that a file cannot say:
// the co-editing state (live, dropped once written), and a link's target
// id after the target is renamed, until the link's text says the new name
// (B2, "Links").
//
// Indexing one file runs in one transaction under a lock on the file, so
// the observer (a write through any door) and a listing that finds the
// file changed cannot interleave: they once did, and a page written while
// its section was listed was left out (TestIndexRace).

// maxPage bounds a page file Notes reads (a page with pasted text runs to
// kilobytes; pictures are files of their own).
const maxPage = importer.MaxPage

// savingKey marks a context in which Notes itself is writing a page, so
// the observer does not take Notes' own write for a change from outside.
type savingKey struct{}

// pageSpace is the namespace of the ids given to pages without one in
// their front matter: made from the file's id, so the same file gets the
// same id when the index is built again.
var pageSpace = uuid.MustParse("6e6f7465-7361-4000-8000-686561727468")

// indexed is what indexing a page file found.
type indexed struct {
	id   string
	meta doc.Meta
	doc  *doc.Node
	// changed: the file differed from what the index held (reindexed).
	changed bool
}

// readPage reads a page file as u.
func (s *Service) readPage(ctx context.Context, u files.User, p string) ([]byte, files.Node, error) {
	r, n, err := s.files.Read(ctx, u, p, 0, -1)
	if err != nil {
		return nil, n, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxPage+1))
	if err != nil {
		return nil, n, err
	}
	if len(b) > maxPage {
		return nil, n, ErrTooLarge
	}
	return b, n, nil
}

// entryOf is what indexing needs to know about a page's file.
type entryOf struct {
	id         int64
	name, etag string
	mtime      time.Time
	// key and path: where it is (the storage, the path inside it), for
	// resolving its links by name.
	key, path string
	// saved: Notes wrote it in place (a save): its name and place are as
	// they were, so no link elsewhere resolves differently.
	saved bool
}

// fileEntry is the entry of a file Notes has a node of.
func (s *Service) fileEntry(ctx context.Context, n files.Node) (entryOf, error) {
	e, err := s.q().NoteEntry(ctx, n.ID)
	if err != nil {
		return entryOf{}, err
	}
	return entryOf{id: n.ID, name: n.Name, etag: n.ETag, mtime: n.MTime, key: e.StorageKey, path: e.Path}, nil
}

// indexFile brings the index of one page file up to date with its
// content. The page's id comes from its front matter; a file without one
// keeps the id it had, or gets one made from its file's id (written into
// the file at its next save). A copy of a page (same id, another file)
// gets its own id.
func (s *Service) indexFile(ctx context.Context, e entryOf, content []byte, by *int64) (indexed, error) {
	meta, d := doc.Parse(content)
	return s.indexDoc(ctx, e, meta, d, by)
}

// indexDoc is indexFile with the file already read (a save has the
// document it wrote).
func (s *Service) indexDoc(ctx context.Context, e entryOf, meta doc.Meta, d *doc.Node, by *int64) (indexed, error) {
	out := indexed{meta: meta, doc: d}
	renamed, unresolved := false, 0
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockNoteFile(ctx, store.LockNoteFileParams{FileID: e.id, PageID: meta.ID}); err != nil {
			return err
		}
		prev, err := q.NotePageByFile(ctx, e.id)
		had := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id := meta.ID
		if id != "" {
			if other, err := q.NotePage(ctx, id); err == nil && other.FileID != e.id {
				// Two files claim one id: the one indexed first keeps it.
				id = ""
			}
		}
		if id == "" {
			if had {
				id = prev.ID
			} else {
				id = uuid.NewSHA1(pageSpace, []byte("file:"+strconv.FormatInt(e.id, 10))).String()
			}
		}
		out.id = id
		out.changed = !had || prev.Etag != e.etag
		created := meta.Created
		if created.IsZero() {
			created = e.mtime
		}
		key := ""
		if order.Valid(meta.Order) {
			key = meta.Order
		}
		alsoIn := meta.AlsoIn
		if alsoIn == nil {
			alsoIn = []string{}
		}
		if err := q.DeleteNotePageByFile(ctx, store.DeleteNotePageByFileParams{FileID: e.id, Keep: id}); err != nil {
			return err
		}
		if err := q.UpsertNotePage(ctx, store.UpsertNotePageParams{ID: id, FileID: e.id, Title: titleOf(e.name), Body: doc.PlainText(d),
			Etag: e.etag, OrderKey: key, AlsoIn: alsoIn, CreatedAt: created, UpdatedBy: by}); err != nil {
			return err
		}
		if unresolved, err = s.setLinks(ctx, q, id, e, d); err != nil {
			return err
		}
		if err := setTagsAnchors(ctx, q, id, d, meta); err != nil {
			return err
		}
		if had && e.saved && prev.Title == titleOf(e.name) {
			return nil
		}
		// A new name or place here: links elsewhere that it may now answer.
		renamed = true
		return s.resolveTo(ctx, q, titleOf(e.name))
	})
	if err != nil {
		return out, err
	}
	// Two pages indexed at once (a sync client writing a folder, a
	// reindex's workers) each resolve against what the other had not
	// committed yet: once committed, each looks again, so whichever
	// commits second finds the first (TestReindexEqualsIndex).
	q := s.q()
	if unresolved > 0 {
		if err := s.resolveOwn(ctx, q, out.id, e); err != nil {
			return out, err
		}
	}
	if renamed {
		err = s.resolveTo(ctx, q, titleOf(e.name))
	}
	return out, err
}

// setLinks writes a page's links, each resolved to the page it names.
// A link by name that no longer resolves but did, to a page that still
// exists, keeps that page: its target was renamed and the link's text
// is not rewritten yet. (The links held before are read only then.)
func (s *Service) setLinks(ctx context.Context, q *store.Queries, id string, e entryOf, d *doc.Node) (int, error) {
	links := doc.PageLinks(d)
	p := store.SetNoteLinksParams{FromID: id, Seqs: []int32{}, Targets: []string{}, Anchors: []string{}, Embeds: []bool{}, ToIds: []string{}}
	var was map[string]string
	unresolved := 0
	for i, l := range links {
		// The old form names its page by id: kept as written, whether or
		// not that page is indexed yet (a reindex reads them in any order).
		to := l.ID
		if l.Target != "" {
			to = s.resolve(ctx, q, e.key, e.path, l.Target)
			if to == "" {
				if was == nil {
					was = map[string]string{}
					before, err := q.NoteLinksFrom(ctx, id)
					if err != nil {
						return 0, err
					}
					for _, b := range before {
						if b.ToID != "" {
							was[b.Target+"#"+b.Anchor] = b.ToID
						}
					}
				}
				if old, ok := was[l.Target+"#"+l.Anchor]; ok {
					if _, err := q.NotePage(ctx, old); err == nil {
						to = old
					}
				}
			}
		}
		if to == "" && l.Target != "" {
			unresolved++
		}
		p.Seqs = append(p.Seqs, int32(i+1))
		p.Targets = append(p.Targets, l.Target)
		p.Anchors = append(p.Anchors, l.Anchor)
		p.Embeds = append(p.Embeds, l.Embed)
		p.ToIds = append(p.ToIds, to)
	}
	return unresolved, q.SetNoteLinks(ctx, p)
}

// resolveOwn resolves again a page's links by name that did not resolve.
func (s *Service) resolveOwn(ctx context.Context, q *store.Queries, id string, e entryOf) error {
	links, err := q.NoteLinksFrom(ctx, id)
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.ToID != "" || l.Target == "" {
			continue
		}
		if to := s.resolve(ctx, q, e.key, e.path, l.Target); to != "" {
			if err := q.SetNoteLinkTarget(ctx, store.SetNoteLinkTargetParams{FromID: id, Seq: l.Seq, ToID: to}); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolve finds the page a [[target]] names, from a page at path in the
// storage key, first match wins (docs/notes-v2.md, B2): the path from the
// notebook's folder; the only page of that name in the notebook; the path
// from /Notebooks; the only page of that name in the owner's notebooks.
// "" when none does.
func (s *Service) resolve(ctx context.Context, q *store.Queries, key, from, target string) string {
	target = strings.Trim(strings.TrimSpace(target), "/")
	if target == "" {
		return ""
	}
	notebook := notebookOf(from)
	byPath := func(p string) string {
		id, err := q.NotePageByPath(ctx, store.NotePageByPathParams{StorageKey: key, Path: p + ".md"})
		if err != nil {
			return ""
		}
		return id
	}
	if notebook != "" {
		if id := byPath(notebook + "/" + target); id != "" {
			return id
		}
	}
	name := target
	if i := strings.LastIndexByte(target, '/'); i >= 0 {
		name = target[i+1:]
	}
	only := func(prefix string) string {
		rows, err := q.NotePagesByTitle(ctx, store.NotePagesByTitleParams{Title: name, Keys: []string{key}})
		if err != nil {
			return ""
		}
		found := ""
		for _, r := range rows {
			if !strings.HasPrefix(r.Path, prefix) {
				continue
			}
			if found != "" {
				return "" // more than one: not unique
			}
			found = r.ID
		}
		return found
	}
	if !strings.Contains(target, "/") && notebook != "" {
		if id := only(notebook + "/"); id != "" {
			return id
		}
	}
	if id := byPath(Root + "/" + target); id != "" {
		return id
	}
	if !strings.Contains(target, "/") {
		return only(Root + "/")
	}
	return ""
}

// notebookOf is a page's notebook folder from its storage path
// ("Notebooks/Work" for "Notebooks/Work/Meetings/Standup.md").
func notebookOf(p string) string {
	parts := strings.SplitN(p, "/", 3)
	if len(parts) < 3 || parts[0] != Root {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// resolveTo resolves again the links by name that a page of this title
// may now answer (a page made, renamed, moved in).
func (s *Service) resolveTo(ctx context.Context, q *store.Queries, title string) error {
	rows, err := q.NoteLinksToResolve(ctx, strings.ToLower(title))
	if err != nil {
		return err
	}
	for _, r := range rows {
		from, err := q.NotePage(ctx, r.FromID)
		if err != nil {
			continue
		}
		to := s.resolve(ctx, q, from.StorageKey, from.Path, r.Target)
		if to == "" {
			continue
		}
		if err := q.SetNoteLinkTarget(ctx, store.SetNoteLinkTargetParams{FromID: r.FromID, Seq: r.Seq, ToID: to}); err != nil {
			return err
		}
	}
	return nil
}

// setTagsAnchors writes a page's tags (its text's and its front
// matter's) and its anchors (headings and block ids).
func setTagsAnchors(ctx context.Context, q *store.Queries, id string, d *doc.Node, meta doc.Meta) error {
	tags := append([]string{}, listTags(meta)...)
	for _, t := range doc.Tags(d) {
		if !slices.ContainsFunc(tags, func(x string) bool { return strings.EqualFold(x, t) }) {
			tags = append(tags, t)
		}
	}
	p := store.SetNoteTagsAnchorsParams{PageID: id, Tags: tags, Seqs: []int32{}, Keys: []string{}, Levels: []int32{}}
	for i, a := range doc.Anchors(d) {
		p.Seqs = append(p.Seqs, int32(i+1))
		p.Keys = append(p.Keys, a.Key)
		p.Levels = append(p.Levels, int32(a.Level))
	}
	return q.SetNoteTagsAnchors(ctx, p)
}

// reindexed handles a file changed outside the editor: the co-editing
// state starts again from the file, and open editors reload.
func (s *Service) reindexed(ctx context.Context, id string) {
	q := s.q()
	if err := q.ResetNoteYState(ctx, id); err != nil {
		s.log.ErrorContext(ctx, "notes: reset failed", "page", id, "err", err)
		return
	}
	if err := q.ClearNoteUpdates(ctx, id); err != nil {
		s.log.ErrorContext(ctx, "notes: clearing updates failed", "page", id, "err", err)
	}
	s.tellViewers(ctx, id, "notes.reset", map[string]string{"page": id})
}

// indexNode reindexes a page file u sees.
func (s *Service) indexNode(ctx context.Context, u files.User, n files.Node) (indexed, error) {
	content, n, err := s.readPage(ctx, u, n.Path)
	if err != nil {
		return indexed{}, err
	}
	e, err := s.fileEntry(ctx, n)
	if err != nil {
		return indexed{}, err
	}
	ix, err := s.indexFile(ctx, e, content, nil)
	if err != nil {
		return ix, err
	}
	if ix.changed {
		s.reindexed(ctx, ix.id)
	}
	return ix, nil
}

// observer keeps the index current when page files change through any
// door: the web app's Files, WebDAV, the sync clients, a public link.
type observer struct{ s *Service }

// Changed reindexes a page whose file was written, moved, copied or
// restored, and a notebook's settings file; a deletion or a move drops
// the rows of files that are no longer pages.
func (o observer) Changed(ctx context.Context, u files.User, key, inner, action string, e *store.FsEntry) {
	s := o.s
	if (action == "deleted" || action == "moved") && strings.HasPrefix(key, "home:") {
		// Pages that left /Notebooks (to the trash, elsewhere in Files),
		// a folder of them at once: their rows go, as a reindex would.
		if err := s.q().DropNotePagesGone(ctx, key); err != nil {
			s.log.ErrorContext(ctx, "notes: index not tidied after a move", "key", key, "err", err)
		}
	}
	if e == nil || e.IsDir || ctx.Value(savingKey{}) != nil {
		return
	}
	switch action {
	case "created", "changed", "moved", "copied", "restored", "restored_version":
	default:
		return
	}
	if isSettings(key, inner) {
		if err := s.indexNotebookFile(ctx, u, key, inner); err != nil {
			s.log.WarnContext(ctx, "notes: notebook settings not read", "key", key, "path", inner, "err", err)
		}
		return
	}
	if _, ok := storagePlace(key, inner); !ok {
		return
	}
	if prev, err := s.q().NotePageByFile(ctx, e.ID); err == nil && prev.Etag == e.Etag && prev.Title == titleOf(e.Name) {
		return
	}
	scoped, err := s.files.StorageUser(ctx, u, key, files.PermRead)
	if err != nil {
		s.log.WarnContext(ctx, "notes: cannot read changed page", "key", key, "err", err)
		return
	}
	content, n, err := s.readPage(ctx, scoped, "/"+inner)
	if err != nil {
		s.log.WarnContext(ctx, "notes: cannot read changed page", "key", key, "path", inner, "err", err)
		return
	}
	uid := u.ID
	ix, err := s.indexFile(ctx, entryOf{id: e.ID, name: n.Name, etag: n.ETag, mtime: n.MTime, key: key, path: inner}, content, &uid)
	if err != nil {
		s.log.ErrorContext(ctx, "notes: indexing failed", "key", key, "path", inner, "err", err)
		return
	}
	if ix.changed && !strings.EqualFold(action, "moved") {
		s.reindexed(ctx, ix.id)
	}
}
