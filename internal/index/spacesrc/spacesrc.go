// Package spacesrc is the content index's source for Spaces and Tables
// (internal/index, Source; docs/plans/one-index.md, step c): the
// published pages of every space (pages, news and wiki pages), read
// through internal/spaces, and the rows of every table (a space's lists
// and people's own tables), read through internal/tables, and nothing
// else. A space's libraries are files and belong to the files source.
//
// What is indexed is what a reader sees: a page's published title and
// text, a row's approved values. A draft, a page never published and a
// row that waits for its first approval have no document, so a search
// cannot show a reader words only editors may see.
//
// How it hears of changes: Spaces' hook (spaces.Hook) after every commit
// that changes what readers can find; on the write's own path it only
// takes a note in memory, and two seconds later the notes become
// index.Queue and index.Forget calls. What a note cannot say or a restart
// lost (a team's space, made inside the team's transaction; a space deleted
// with its team) is found by comparing the published pages with the
// index's documents: one statement, run every few minutes, at a backfill
// and at the index's reconcile. A page's document carries its published
// major version as its etag, which changes exactly when its published
// text can.
//
// How it answers for a person: their areas are the spaces that grant them
// anything, and every hit is judged by spaces.PagesShown, the rule every
// page read follows (a page's own permissions, published or not), before
// any of its text is read.
//
// Rows (rows.go) hear through Tables' hook the same way. Their
// comparison with the index reads every row, so it runs only at a
// backfill, at the index's reconcile (every six hours) and when a table's
// columns change or a table goes, not in the ten-minute sweep.
package spacesrc

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/index"
	"hearth/internal/jobs"
	"hearth/internal/spaces"
	"hearth/internal/tables"
)

// KindPage is a published space page (a page, a news post or a wiki
// page).
const KindPage = "page"

// kindSweep is the job that finds what the hook did not say.
const kindSweep = "index.spaces-sweep"

// sweepEvery is how often the sweep runs: it is one statement over the
// pages, and bounds how long a page the hook missed stays unfound.
const sweepEvery = 10 * time.Minute

// debounce is how long changes are gathered before they are queued: a
// space made from a template, or a run of saves of a wiki page, is one
// queueing.
const debounce = 2 * time.Second

// atOnce is how many changed documents one flush queues to be indexed
// at once; the rest of a bulk write goes to the backlog.
const atOnce = 100

// stalePage is how many pages one statement of the catching up reads.
const stalePage = 1000

// Source is the Spaces source.
type Source struct {
	q      *store.Queries
	spaces *spaces.Service
	tables *tables.Service
	jobs   *jobs.Runner
	log    *slog.Logger
	x      *index.Service

	// What the hook noted since the last flush.
	mu    sync.Mutex
	notes notes
	timer *time.Timer
}

// notes are the changes heard and not yet queued.
type notes struct {
	// changed and gone are documents, by kind and ref; a changed
	// document's value says it is wanted at once (false: it came in a
	// bulk write, for the backlog).
	changed, gone map[index.Ref]bool
	// goneSpaces are deleted spaces.
	goneSpaces map[int64]bool
	// sweep: something changed that names no page (a space made).
	sweep bool
	// rowsStale and rowsGone: a table's columns changed (its rows' text
	// with them), a table was deleted.
	rowsStale, rowsGone bool
}

func newNotes() notes {
	return notes{changed: map[index.Ref]bool{}, gone: map[index.Ref]bool{}, goneSpaces: map[int64]bool{}}
}

// New is the Spaces source.
func New(pool *pgxpool.Pool, st *spaces.Service, tb *tables.Service, runner *jobs.Runner, log *slog.Logger) *Source {
	return &Source{q: store.New(pool), spaces: st, tables: tb, jobs: runner, log: log, notes: newNotes()}
}

// Kinds implements index.Source.
func (s *Source) Kinds() []string { return []string{KindPage, KindRow} }

var _ index.OwnRefs = (*Source)(nil)

// OwnRefs implements index.OwnRefs: pages and rows are of two tables.
func (s *Source) OwnRefs() {}

// Register implements index.Source: Spaces' and Tables' hooks and the
// sweep.
func (s *Source) Register(x *index.Service) {
	s.x = x
	s.jobs.Register(jobs.Kind{Name: kindSweep, Every: sweepEvery, Timeout: 10 * time.Minute, Handler: s.sweep})
	s.spaces.AddHook(s)
	s.tables.AddHook(s)
}

// Scope is a space's scope in the index: every page of the space is a
// document of it.
// The key keeps the word "site" from before sharing step S5: it is stored
// in index_docs and as a tenant of the vector store, as storage keys are.
func Scope(spaceID int64) string { return "site:" + strconv.FormatInt(spaceID, 10) }

// ref is an id as a document's ref.
func ref(id int64) string { return strconv.FormatInt(id, 10) }

// Changed implements spaces.Hook. It runs on the path of the write itself,
// so it only touches memory.
func (s *Source) Changed(_ context.Context, c spaces.Change) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case c.PageID == 0 && c.Gone:
		s.notes.goneSpaces[c.SpaceID] = true
	case c.PageID == 0:
		s.notes.sweep = true
	case c.Gone:
		r := index.Ref{Kind: KindPage, Ref: ref(c.PageID)}
		delete(s.notes.changed, r)
		s.notes.gone[r] = true
	default:
		r := index.Ref{Kind: KindPage, Ref: ref(c.PageID)}
		delete(s.notes.gone, r)
		s.notes.changed[r] = true
	}
	s.arm()
}

// arm makes sure a flush is due. Called with the lock held.
func (s *Source) arm() {
	if s.timer == nil {
		s.timer = time.AfterFunc(debounce, s.flush)
	}
}

// flush queues what the last moments changed. A step that fails is
// logged and left to the sweep, which finds the same pages by comparing.
func (s *Source) flush() {
	s.mu.Lock()
	n := s.notes
	s.notes, s.timer = newNotes(), nil
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fail := func(what string, err error) {
		if err != nil {
			s.log.WarnContext(ctx, "index: a space's change not queued; the sweep will find it", "what", what, "err", err)
		}
	}
	for space := range n.goneSpaces {
		fail("space deleted", s.x.ForgetScope(ctx, Scope(space)))
	}
	// Forgotten kind by kind: a page and a row may bear the same number.
	gone := map[string][]string{}
	for r := range n.gone {
		gone[r.Kind] = append(gone[r.Kind], r.Ref)
	}
	for kind, refs := range gone {
		fail(kind+"s deleted", s.x.Forget(ctx, []string{kind}, refs))
	}
	if len(n.changed) > 0 {
		now, later := split(n.changed)
		fail("pages published, rows written", s.x.Queue(ctx, now, index.Now))
		fail("rows written in bulk", s.x.Queue(ctx, later, index.Later))
	}
	if n.sweep {
		fail("space made", s.catchUpPages(ctx, false, index.Now))
	}
	if n.rowsStale {
		fail("columns changed", s.queueStaleRows(ctx, false, index.Now))
	}
	if n.rowsGone {
		fail("table deleted", s.forgetGoneRows(ctx))
	}
}

// split divides what changed into what is indexed at once and what goes
// to the backlog. What a person just wrote is findable at once; a bulk
// write (one of more than a hundred rows: a table pasted or imported)
// goes at the backlog's pace, and so does all past the first hundred of
// one flush, so a 50 000-row table never holds up everyone else's saves
// in the index lane (as mail's first pass). Pages come first, then rows
// by id.
func split(changed map[index.Ref]bool) (now, later []index.Ref) {
	refs := make([]index.Ref, 0, len(changed))
	for r, atNow := range changed {
		if atNow {
			refs = append(refs, r)
		} else {
			later = append(later, r)
		}
	}
	slices.SortFunc(refs, byKindAndID)
	n := min(len(refs), atOnce)
	later = append(later, refs[n:]...)
	// The backlog's rows in id order too: two flushes (or a flush and the
	// catching up) that queue the same rows then lock their jobs in the
	// same order and never deadlock.
	slices.SortFunc(later, byKindAndID)
	return refs[:n], later
}

// byKindAndID orders pages before rows, then by id.
func byKindAndID(a, b index.Ref) int {
	if (a.Kind == KindPage) != (b.Kind == KindPage) {
		if a.Kind == KindPage {
			return -1
		}
		return 1
	}
	x, _ := strconv.ParseInt(a.Ref, 10, 64)
	y, _ := strconv.ParseInt(b.Ref, 10, 64)
	return cmp.Compare(x, y)
}

// sweep is the timed job: what the pages' hook did not say.
func (s *Source) sweep(ctx context.Context, _ json.RawMessage) error {
	if !s.x.Enabled(ctx) {
		return nil
	}
	return s.catchUpPages(ctx, false, index.Later)
}

// catchUpPages brings the index's documents in line with the published
// pages: those the index does not hold as they are now are queued (every
// one of them when every is set), and documents whose page is gone are
// forgotten.
func (s *Source) catchUpPages(ctx context.Context, every bool, prio int) error {
	if err := s.queueStalePages(ctx, every, prio); err != nil {
		return err
	}
	gone, err := s.q.IndexGonePages(ctx)
	if err != nil || len(gone) == 0 {
		return err
	}
	return s.x.Forget(ctx, []string{KindPage}, gone)
}

// catchUp is catchUpPages and the same for rows.
func (s *Source) catchUp(ctx context.Context, every bool, prio int) error {
	if err := s.catchUpPages(ctx, every, prio); err != nil {
		return err
	}
	if err := s.queueStaleRows(ctx, every, prio); err != nil {
		return err
	}
	return s.forgetGoneRows(ctx)
}

// Backfill implements index.Source: every published page and readable
// row not indexed as it is now, or all of them from the start.
func (s *Source) Backfill(ctx context.Context, fromStart bool) error {
	return s.catchUp(ctx, fromStart, index.Later)
}

// Reconcile implements index.Source: the same comparison the sweep makes.
func (s *Source) Reconcile(ctx context.Context) error {
	return s.catchUp(ctx, false, index.Later)
}

// Load implements index.Source.
func (s *Source) Load(ctx context.Context, kind, ref string) (index.Loaded, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	switch {
	case err != nil:
		return index.Loaded{}, index.ErrGone
	case kind == KindRow:
		return s.loadRow(ctx, id)
	}
	return s.loadPage(ctx, id)
}

// actor is the person searching as Spaces knows them.
func actor(v index.Viewer) spaces.Actor {
	return spaces.Actor{ID: v.ID, Name: v.Files.Username, Guest: v.Files.Guest}
}

// Areas implements index.Source: the spaces that grant the person
// anything, each as a whole scope (its pages and its lists' rows), and
// the tables of their own they reach. A space reached only through one
// page's, list's or row's own permissions is among them, so that thing is
// found; what the person may not read there is dropped by Check, before
// any of its text is read.
func (s *Source) Areas(ctx context.Context, v index.Viewer) ([]index.Area, error) {
	ids, err := s.spaces.ReachableSpaces(ctx, actor(v))
	if err != nil {
		return nil, err
	}
	own, err := s.tables.ReadableTables(ctx, tables.Actor(actor(v)))
	if err != nil {
		return nil, err
	}
	out := make([]index.Area, 0, len(ids)+len(own))
	for _, id := range ids {
		out = append(out, index.Area{Scope: Scope(id)})
	}
	for _, id := range own {
		out = append(out, index.Area{Scope: TableScope(id)})
	}
	return out, nil
}

// nowhere is a scope no document is in.
const nowhere = "site:none"

// Within implements index.Source: a folder is a place in Files, and no
// space page lies in one.
func (s *Source) Within(context.Context, index.Viewer, string) (index.Area, error) {
	return index.Area{Scope: nowhere}, nil
}

// Check implements index.Source.
func (s *Source) Check(ctx context.Context, v index.Viewer, docs []index.Candidate) (map[int64]index.Shown, error) {
	out := map[int64]index.Shown{}
	if err := s.checkPages(ctx, v, docs, out); err != nil {
		return nil, err
	}
	return out, s.checkRows(ctx, v, docs, out)
}
