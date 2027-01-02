// Package filesrc is the content index's source for files and Notes
// pages (internal/index, Source): everything in people's homes, team
// folders and spaces' libraries that has text, read through internal/files
// and nothing else.
//
// How it hears of changes: the file system's change feed
// (files.Service.AddFeedHook; every change of fs_entries takes its
// storage's next number in the same transaction). A storage that changed
// gets an "index.feed" job, which reads what changed after the index's
// cursor for it (index_feeds), queues those files, and handles what left
// (moved, to the trash, deleted). So an unchanged file is never read
// again, a burst of changes is one job, and a server that was down
// catches up from its cursor; a sweep every few minutes finds a storage
// whose nudge was lost.
//
// How it answers for a person: their areas are files' mount table
// (files.Service.Areas), and every hit is checked through
// files.Service.ByIDs, the read path every listing uses.
package filesrc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/index"
	"hearth/internal/jobs"
)

// Kinds of document this source has.
const (
	KindFile = "file"
	// KindNote is a Notes page: a Markdown file under /Notebooks.
	KindNote = "note"
)

// Job kinds: kindFeed reads one storage's changes; kindSweep finds
// storages whose nudge was lost.
const (
	kindFeed  = "index.feed"
	kindSweep = "index.sweep"
)

// feedPage is how many changed entries one feed job reads before it
// queues itself again: small enough that a job is quick, large enough
// that a backfill of a big home is a few hundred jobs.
const feedPage = 500

// recentFor: an entry changed this recently is a person's change (indexed
// at once); older ones are the backlog.
const recentFor = 10 * time.Minute

// debounce is how long changes are gathered before their storage's feed
// job is queued: a folder of a hundred uploads is one job, not a hundred.
const debounce = 2 * time.Second

// Source is the files source.
type Source struct {
	pool  *pgxpool.Pool
	q     *store.Queries
	files *files.Service
	jobs  *jobs.Runner
	log   *slog.Logger
	x     *index.Service

	mu    sync.Mutex
	dirty map[string]bool // storages changed, not yet queued
	timer *time.Timer
}

// New is the files source.
func New(pool *pgxpool.Pool, fs *files.Service, runner *jobs.Runner, log *slog.Logger) *Source {
	return &Source{pool: pool, q: store.New(pool), files: fs, jobs: runner, log: log,
		dirty: map[string]bool{}}
}

// Kinds implements index.Source.
func (s *Source) Kinds() []string { return []string{KindFile, KindNote} }

// feedJob is an index.feed job's payload.
type feedJob struct {
	Key string `json:"key"`
}

// Register implements index.Source: the feed hook and the feed and
// sweep jobs.
func (s *Source) Register(x *index.Service) {
	s.x = x
	s.jobs.Register(jobs.Kind{Name: kindFeed, Lane: index.Lane, Forget: true, Timeout: 30 * time.Minute, Handler: s.runFeed})
	s.jobs.Register(jobs.Kind{Name: kindSweep, Every: sweepEvery, Handler: s.sweep})
	s.files.AddFeedHook(func(key string, _ int64) {
		if indexed(key) {
			s.note(func() { s.dirty[key] = true })
		}
	})
}

// indexed says whether a storage's files are indexed: homes, team
// folders, spaces' libraries; not external storages, other servers'
// shares or the trash.
func indexed(key string) bool {
	return strings.HasPrefix(key, "home:") || strings.HasPrefix(key, "tf:") || strings.HasPrefix(key, "lib:")
}

// note records a change and makes sure a flush is due. It runs on the
// path of the change itself, so it only touches memory.
func (s *Source) note(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
	if s.timer == nil {
		s.timer = time.AfterFunc(debounce, s.flush)
	}
}

// flush queues what the last moments changed. A queueing that fails is
// logged and lost: the next change of that storage queues it again, and
// the reconcile finds what is left over.
func (s *Source) flush() {
	s.mu.Lock()
	dirty := s.dirty
	s.dirty, s.timer = map[string]bool{}, nil
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if len(dirty) > 0 {
		items := make([]jobs.Batch, 0, len(dirty))
		for key := range dirty {
			items = append(items, jobs.Batch{Key: key, Payload: feedJob{Key: key}})
		}
		if err := s.jobs.EnqueueMany(ctx, kindFeed, index.Now, items); err != nil {
			s.log.WarnContext(ctx, "index: changes not queued", "storages", len(items), "err", err)
		}
	}
}

// runFeed reads one storage's changes after the cursor and queues them,
// page by page until it has read everything (a job cannot queue itself
// again while it runs: the job queue merges a job with its own key into
// the running one).
func (s *Source) runFeed(ctx context.Context, raw json.RawMessage) error {
	var j feedJob
	if err := json.Unmarshal(raw, &j); err != nil || j.Key == "" {
		return jobs.Permanent(errors.New("index.feed: no storage"))
	}
	if err := s.q.StartIndexFeed(ctx, j.Key); err != nil {
		return err
	}
	for {
		more, err := s.feedPage(ctx, j.Key)
		if err != nil || !more {
			return err
		}
	}
}

// feedPage reads one page of a storage's changes; more says another page
// is waiting.
func (s *Source) feedPage(ctx context.Context, key string) (more bool, err error) {
	cur, err := s.q.IndexFeed(ctx, key)
	if err != nil {
		return false, err
	}
	// What a person changed in the last minutes is theirs to wait for;
	// the rest (the first pass over a storage, a restart's catching up)
	// is the backlog. By the entry's own time, not the storage's pass: a
	// new account's first uploads are a person's, not a backlog.
	recent := time.Now().Add(-recentFor)
	prioOf := func(at time.Time) int {
		if at.After(recent) {
			return index.Now
		}
		return index.Later
	}
	// Read before the page: every change up to it is in the page's reach.
	head, err := s.q.GetHead(ctx, key)
	if err != nil && !db.NotFound(err) {
		return false, err
	}
	rows, err := s.q.IndexFeedEntries(ctx, store.IndexFeedEntriesParams{StorageKey: key, Seq: cur.Seq, LastID: cur.LastID, Lim: feedPage})
	if err != nil {
		return false, err
	}
	seq, last := cur.Seq, cur.LastID
	refs := map[int][]index.Ref{}
	for _, r := range rows {
		seq, last = r.ChangeSeq, r.ID
		if !r.IsDir {
			p := prioOf(r.UpdatedAt)
			refs[p] = append(refs[p], index.Ref{Kind: KindFile, Ref: strconv.FormatInt(r.ID, 10)})
			continue
		}
		// A folder put here by a move or a restore: what is under it
		// has a new place (or is back). It may have changed again since
		// (its encryption turned on), and has only its latest number: that
		// change stands for the move too, which this storage's cursor may
		// have passed unseen. An end-to-end folder changes with every file
		// in it, and nothing under it is ever indexed.
		if r.PlacedSeq > 0 && (r.PlacedSeq == r.ChangeSeq || !s.files.InEndToEnd(ctx, key, r.Path)) {
			if err := s.queueUnder(ctx, key, r.ID, prioOf(r.UpdatedAt)); err != nil {
				return false, err
			}
		}
	}
	for p, list := range refs {
		if err := s.x.Queue(ctx, list, p); err != nil {
			return false, err
		}
	}
	more = len(rows) == feedPage
	if !more && head.Seq > seq {
		// The last changes left no entry here: something was trashed,
		// deleted or moved away.
		seq, last = head.Seq, 0
	}
	if seq > cur.Seq {
		if err := s.departed(ctx, key, max(cur.Seq, 0), seq); err != nil {
			return false, err
		}
	}
	return more, s.q.SetIndexFeed(ctx, store.SetIndexFeedParams{StorageKey: key, Seq: seq, LastID: last, CaughtUp: !more})
}

// sweepEvery is how often storages with unread changes are looked for.
const sweepEvery = 5 * time.Minute

// sweep queues the feed of every storage with changes the index has not
// read: a nudge lost (an instance stopped between a change and its
// flush, or a change that landed while its storage's job was finishing)
// is late by minutes at most, never forever.
func (s *Source) sweep(ctx context.Context, _ json.RawMessage) error {
	keys, err := s.q.IndexFeedsLagging(ctx)
	if err != nil || len(keys) == 0 {
		return err
	}
	items := make([]jobs.Batch, len(keys))
	for i, k := range keys {
		items[i] = jobs.Batch{Key: k, Payload: feedJob{Key: k}}
	}
	return s.jobs.EnqueueMany(ctx, kindFeed, index.Now, items)
}

// departed handles the entries that left a storage between two numbers:
// one that no longer exists, or now sits in the trash or a storage the
// index does not hold, is forgotten with everything under it; one that
// moved to another indexed place is that place's change.
func (s *Source) departed(ctx context.Context, key string, after, upto int64) error {
	gone, err := s.q.IndexFeedGone(ctx, store.IndexFeedGoneParams{StorageKey: key, After: after, Upto: upto})
	if err != nil {
		return err
	}
	for _, g := range gone {
		e, err := s.q.GetEntryByID(ctx, g.EntryID)
		if err != nil && !db.NotFound(err) {
			return err
		}
		if err == nil && indexed(e.StorageKey) {
			continue
		}
		if err := s.x.ForgetUnder(ctx, g.EntryID); err != nil {
			return err
		}
		if err := s.x.Forget(ctx, s.Kinds(), []string{strconv.FormatInt(g.EntryID, 10)}); err != nil {
			return err
		}
	}
	return nil
}

// queueUnder queues every file under a folder, in pages.
func (s *Source) queueUnder(ctx context.Context, key string, dir int64, prio int) error {
	e, err := s.q.GetEntryByID(ctx, dir)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	prefix := e.Path + "/"
	if e.Path == "" {
		prefix = ""
	}
	var after int64
	for {
		ids, err := s.q.IndexFilesUnder(ctx, store.IndexFilesUnderParams{StorageKey: key, Prefix: prefix, After: after, Lim: 2000})
		if err != nil {
			return err
		}
		refs := make([]index.Ref, len(ids))
		for i, id := range ids {
			refs[i] = index.Ref{Kind: KindFile, Ref: strconv.FormatInt(id, 10)}
		}
		if err := s.x.Queue(ctx, refs, prio); err != nil {
			return err
		}
		if len(ids) < 2000 {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

// Backfill implements index.Source: every indexed storage's feed after
// its cursor; storages already read keep theirs (only what changed is
// read again) unless fromStart sets them back to the beginning.
func (s *Source) Backfill(ctx context.Context, fromStart bool) error {
	if fromStart {
		if err := s.q.RestartIndexFeeds(ctx); err != nil {
			return err
		}
	}
	keys, err := s.q.IndexStorages(ctx)
	if err != nil {
		return err
	}
	items := make([]jobs.Batch, 0, len(keys))
	for _, k := range keys {
		if err := s.q.StartIndexFeed(ctx, k); err != nil {
			return err
		}
		items = append(items, jobs.Batch{Key: k, Payload: feedJob{Key: k}})
	}
	if len(items) == 0 {
		return nil
	}
	return s.jobs.EnqueueMany(ctx, kindFeed, index.Later, items)
}

// Reconcile implements index.Source: documents whose file is gone or in
// the trash are forgotten; those whose file changed without a number (a
// file changed behind Hearth's back and found by a listing that did not
// number it) are queued.
func (s *Source) Reconcile(ctx context.Context) error {
	var after int64
	for {
		rows, err := s.q.IndexStaleFiles(ctx, store.IndexStaleFilesParams{After: after, Lim: 1000})
		if err != nil {
			return err
		}
		var gone []string
		var stale []index.Ref
		for _, r := range rows {
			after = r.ID
			if r.Gone {
				gone = append(gone, r.Ref)
			} else {
				stale = append(stale, index.Ref{Kind: KindFile, Ref: r.Ref})
			}
		}
		if len(gone) > 0 {
			if err := s.x.Forget(ctx, s.Kinds(), gone); err != nil {
				return err
			}
		}
		if err := s.x.Queue(ctx, stale, index.Later); err != nil {
			return err
		}
		if len(rows) < 1000 {
			return nil
		}
	}
}

// notePage is a Notes page's place in its owner's home:
// Notebooks/<notebook>/<section>/<page>.md (web/src/modules/notes.ts has
// the same rule).
var notePage = regexp.MustCompile(`(?i)^Notebooks/[^/]+/[^/]+/[^/]+\.md$`)

// Load implements index.Source: the file as it is now, read as the
// server through files.OpenEntry, the file system's reading path for
// indexers.
func (s *Source) Load(ctx context.Context, _, ref string) (index.Loaded, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return index.Loaded{}, index.ErrGone
	}
	src, e, err := s.files.OpenEntry(ctx, id)
	if e.ID != 0 && !indexed(e.StorageKey) {
		// Never a row for what the index must not hold, and nothing to
		// open: a file moved to the trash since its job was queued sits
		// in a storage ("trash:<id>") with no backend, and opening it
		// failed the job ("files: unknown storage").
		return index.Loaded{}, index.ErrGone
	}
	switch {
	case errors.Is(err, files.ErrNotFound), errors.Is(err, files.ErrIsDir):
		return index.Loaded{}, index.ErrGone
	case err != nil:
		return index.Loaded{}, err
	}
	if !indexed(e.StorageKey) || s.files.InEndToEnd(ctx, e.StorageKey, e.Path) {
		// Never a row for what the index must not hold.
		return index.Loaded{}, index.ErrGone
	}
	chain, err := s.q.EntryChain(ctx, id)
	if err != nil {
		return index.Loaded{}, err
	}
	dirs := []int64{}
	if len(chain) > 1 {
		dirs = chain[1:]
	}
	owner, ownerID, err := s.owner(ctx, e.StorageKey)
	if err != nil {
		return index.Loaded{}, err
	}
	if ownerID != 0 {
		out, err := s.q.IndexIsExcluded(ctx, store.IndexIsExcludedParams{UserID: ownerID, Chain: chain})
		if err != nil {
			return index.Loaded{}, err
		}
		if out {
			return index.Loaded{}, index.ErrGone
		}
	}
	kind := KindFile
	if strings.HasPrefix(e.StorageKey, "home:") && notePage.MatchString(e.Path) {
		kind = KindNote
	}
	var people []string
	if owner != "" {
		people = []string{strings.ToLower(owner)}
	}
	return index.Loaded{
		Doc: index.Doc{Kind: kind, Ref: ref, Scope: e.StorageKey, Dirs: dirs, Title: e.Name, Path: e.Path, Mime: e.Mime,
			People: people, Date: e.Mtime, Size: e.Size, Etag: e.Etag},
		Name:    e.Name,
		Hash:    e.ContentHash,
		Picture: strings.HasPrefix(e.Mime, "image/"),
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			return src.Open(ctx)
		},
		// PDFs are read where they are, page by page, whatever their size.
		Seek: src,
	}, nil
}

// owner is whose a storage is, for the person filter: a home's owner by
// user name (and id); nobody for team folders and libraries.
func (s *Source) owner(ctx context.Context, key string) (string, int64, error) {
	rest, ok := strings.CutPrefix(key, "home:")
	if !ok {
		return "", 0, nil
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		return "", 0, err
	}
	u, err := s.q.GetUser(ctx, id)
	return u.Username, id, err
}

// Areas implements index.Source: the person's mounts, as files sees them
// now.
func (s *Source) Areas(ctx context.Context, v index.Viewer) ([]index.Area, error) {
	as, err := s.files.Areas(ctx, v.Files)
	if err != nil {
		return nil, err
	}
	out := make([]index.Area, 0, len(as))
	for _, a := range as {
		switch {
		case a.File:
			// A single shared file is either kind.
			ref := strconv.FormatInt(a.RootID, 10)
			out = append(out, index.Area{Kind: KindFile, Ref: ref}, index.Area{Kind: KindNote, Ref: ref})
		default:
			out = append(out, index.Area{Scope: a.Key, Dir: a.RootID})
		}
	}
	return out, nil
}

// ErrNotFolder: the folder filter names something that is not a folder.
var ErrNotFolder = fault.New(400, "not_folder", "That is not a folder")

// Within implements index.Source: one of the person's folders, resolved
// in their own tree (so they may read it), as an area.
func (s *Source) Within(ctx context.Context, v index.Viewer, folder string) (index.Area, error) {
	n, err := s.files.Stat(ctx, v.Files, folder)
	if err != nil {
		return index.Area{}, err
	}
	if !n.IsDir {
		return index.Area{}, ErrNotFolder
	}
	key, inner, _, err := s.files.Where(ctx, v.Files, folder)
	if err != nil {
		return index.Area{}, err
	}
	// A folder of a storage the index does not hold (external) gives an
	// area nothing is in: no results, as there is nothing indexed there.
	if inner == "" || !indexed(key) {
		return index.Area{Scope: key}, nil
	}
	return index.Area{Scope: key, Dir: n.ID}, nil
}

// Check implements index.Source: files.ByIDs as the person (their mount
// table now), keeping only files they may open now. A Notes page opens in
// Notes, as what Notes itself finds does.
func (s *Source) Check(ctx context.Context, v index.Viewer, docs []index.Candidate) (map[int64]index.Shown, error) {
	ids := make([]int64, 0, len(docs))
	byEntry := map[int64]int64{}
	notes := []int64{}
	for _, d := range docs {
		id, err := strconv.ParseInt(d.Ref, 10, 64)
		if err != nil {
			continue
		}
		ids = append(ids, id)
		byEntry[id] = d.ID
		if d.Kind == KindNote {
			notes = append(notes, id)
		}
	}
	nodes, err := s.files.ByIDs(ctx, v.Files, ids)
	if err != nil {
		return nil, err
	}
	links := map[int64]string{}
	if len(notes) > 0 {
		pages, err := s.q.NotePagesByFiles(ctx, notes)
		if err != nil {
			return nil, err
		}
		for _, p := range pages {
			links[p.FileID] = "/notes/p/" + p.ID
		}
	}
	out := make(map[int64]index.Shown, len(nodes))
	for _, n := range nodes {
		if n.IsDir {
			continue
		}
		link := links[n.ID]
		if link == "" {
			link = files.WebLink(n.Path)
		}
		out[byEntry[n.ID]] = index.Shown{Title: n.Name, Path: n.Path, Link: link, Owner: n.Owner, Date: n.MTime,
			Size: n.Size, Mime: n.Mime, Shared: n.NotInMyFiles}
	}
	return out, nil
}

// QueueType queues every file of one type for indexing (`hearth index
// queue --type`): a kind of file the index has just learned to read (EPUB
// books) is past the feeds' cursors, so the backfill never sees the files
// already there. In the backlog (index.Later), a thousand at a time; it
// returns how many were queued.
func (s *Source) QueueType(ctx context.Context, mime string) (int, error) {
	var after int64
	total := 0
	for {
		ids, err := s.q.IndexFilesOfType(ctx, store.IndexFilesOfTypeParams{Mime: mime, After: after, Lim: 1000})
		if err != nil || len(ids) == 0 {
			return total, err
		}
		refs := make([]index.Ref, len(ids))
		for i, id := range ids {
			refs[i] = index.Ref{Kind: KindFile, Ref: strconv.FormatInt(id, 10)}
		}
		if err := s.x.Queue(ctx, refs, index.Later); err != nil {
			return total, err
		}
		total += len(ids)
		after = ids[len(ids)-1]
	}
}
