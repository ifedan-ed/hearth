// Package pimsrc is the content index's source for calendar events,
// tasks and contacts (internal/index, Source; docs/plans/one-index.md,
// step b): everything in people's calendars and address books, read
// through internal/pim and nothing else. Subscriptions (a published
// calendar fetched from elsewhere) are not indexed: they are not the
// person's content.
//
// How it hears of changes: pim's Hook, which runs after every committed
// change whatever door it came through (CalDAV, CardDAV, the web, an
// import, scheduling). The hook only notes the object in memory; a
// moment later the notes become index jobs (one burst of changes, one
// queueing). What a lost note missed is found by the sweep: every change
// raises its collection's sync token, and a collection whose token is
// past the index's cursor for it (index_feeds, "pim:<id>") is compared
// with its documents in one statement.
//
// How it answers for a person: their areas are the collections pim says
// they read now (pim.Service.Readable: their own and those shared with
// them), and every hit is checked against the same answer, read fresh,
// before it is shown; an event marked private or confidential is shown
// to its calendar's owner only.
package pimsrc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/index"
	"hearth/internal/jobs"
	"hearth/internal/pim"
)

// Kinds of document this source has.
const (
	KindEvent   = "event"
	KindTask    = "task"
	KindContact = "contact"
)

// kinds is all of them (a forgotten object is forgotten under each).
var kinds = []string{KindEvent, KindTask, KindContact}

// kindSweep is the job that finds collections changed without a note.
const kindSweep = "index.pim-sweep"

// sweepEvery is how often it runs: a lost note is late by minutes.
const sweepEvery = 5 * time.Minute

// debounce is how long changes are gathered before they are queued: an
// import of a thousand contacts is a few queueings, not a thousand.
const debounce = 2 * time.Second

// Scope is a collection's scope in the index (its tenant in the vector
// store): everything in it is read by the same people.
func Scope(collection int64) string { return "pim:" + strconv.FormatInt(collection, 10) }

// kindOf is the document kind of a stored component ("" for what is not
// indexed: journals, free-busy).
func kindOf(component string) string {
	switch component {
	case pim.CompEvent:
		return KindEvent
	case pim.CompTodo:
		return KindTask
	case pim.CompCard:
		return KindContact
	}
	return ""
}

// Source is the calendar, tasks and contacts source.
type Source struct {
	q    *store.Queries
	pim  *pim.Service
	jobs *jobs.Runner
	log  *slog.Logger
	x    *index.Service

	mu sync.Mutex
	// changed are objects to index (by id, with their kind), gone those
	// to forget; an object is in one of them at most (its last note).
	changed map[int64]string
	gone    map[int64]bool
	timer   *time.Timer
}

// New is the source.
func New(pool *pgxpool.Pool, p *pim.Service, runner *jobs.Runner, log *slog.Logger) *Source {
	return &Source{q: store.New(pool), pim: p, jobs: runner, log: log, changed: map[int64]string{}, gone: map[int64]bool{}}
}

// Kinds implements index.Source.
func (s *Source) Kinds() []string { return kinds }

// Register implements index.Source: the hook and the sweep.
func (s *Source) Register(x *index.Service) {
	s.x = x
	s.jobs.Register(jobs.Kind{Name: kindSweep, Every: sweepEvery, Timeout: 10 * time.Minute, Handler: s.sweep})
	s.pim.AddHook(s)
}

// Changed implements pim.Hook. It runs in the writer's own request, so
// it only touches memory.
func (s *Source) Changed(_ context.Context, c pim.Change) {
	if c.Collection.Kind == pim.KindSubscription {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case c.New != nil:
		// Moving a copy over another copy of the same UID keeps the
		// source row but removes the previous row at this destination.
		if c.Old != nil && c.Old.ID != c.New.ID {
			delete(s.changed, c.Old.ID)
			s.gone[c.Old.ID] = true
		}
		delete(s.gone, c.New.ID)
		if k := kindOf(c.New.Component); k != "" {
			s.changed[c.New.ID] = k
		} else {
			s.gone[c.New.ID] = true // it became something the index does not hold
		}
	case c.Old != nil && c.Origin != "move":
		// (A move tells of the object twice, leaving and arriving, under
		// one id: the arrival is the change, and indexing it moves its
		// document.)
		delete(s.changed, c.Old.ID)
		s.gone[c.Old.ID] = true
	default:
		return
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(debounce, s.flush)
	}
}

// flush queues what the last moments changed. A queueing that fails is
// logged and lost; the sweep finds it.
func (s *Source) flush() {
	s.mu.Lock()
	changed, gone := s.changed, s.gone
	s.changed, s.gone, s.timer = map[int64]string{}, map[int64]bool{}, nil
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if len(gone) > 0 {
		refs := make([]string, 0, len(gone))
		for id := range gone {
			refs = append(refs, ref(id))
		}
		if err := s.x.Forget(ctx, kinds, refs); err != nil {
			s.log.WarnContext(ctx, "index: deleted calendar and contact entries not forgotten", "entries", len(refs), "err", err)
		}
	}
	if len(changed) > 0 {
		refs := make([]index.Ref, 0, len(changed))
		for id, k := range changed {
			refs = append(refs, index.Ref{Kind: k, Ref: ref(id)})
		}
		if err := s.x.Queue(ctx, refs, index.Now); err != nil {
			s.log.WarnContext(ctx, "index: calendar and contact changes not queued", "entries", len(refs), "err", err)
		}
	}
}

// Flush queues the noted changes now (tests; a server stopping loses
// nothing by not calling it, as the sweep finds them).
func (s *Source) Flush() {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	s.flush()
}

func ref(id int64) string { return strconv.FormatInt(id, 10) }

// sweep compares every collection changed since the index last looked.
// Most are collections whose changes the hook already queued: their
// compare is one statement that finds nothing.
func (s *Source) sweep(ctx context.Context, _ json.RawMessage) error {
	rows, err := s.q.IndexPimLagging(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := s.compare(ctx, r.ID, r.SyncToken, index.Now, false); err != nil {
			return err
		}
	}
	return nil
}

// Sweep runs the sweep now (tests).
func (s *Source) Sweep(ctx context.Context) error { return s.sweep(ctx, nil) }

// compare brings one collection's documents in line with its objects:
// objects with no document or a changed one are queued (all of them
// when all is set), documents whose object left are forgotten; then the
// index's cursor for the collection is set to token, the collection's
// sync token as read before the compare (a change since then raises it
// again, and the next sweep compares again).
func (s *Source) compare(ctx context.Context, collection, token int64, prio int, all bool) error {
	scope := Scope(collection)
	if err := s.q.StartIndexFeed(ctx, scope); err != nil {
		return err
	}
	rows, err := s.q.IndexPimStale(ctx, store.IndexPimStaleParams{CollectionID: collection, Scope: scope})
	if err != nil {
		return err
	}
	var gone []string
	var stale []index.Ref
	for _, r := range rows {
		switch {
		case r.Gone:
			gone = append(gone, r.Ref)
		case !all:
			stale = append(stale, index.Ref{Kind: kindOf(r.Component), Ref: r.Ref})
		}
	}
	if all {
		metas, err := s.q.ListObjectMeta(ctx, collection)
		if err != nil {
			return err
		}
		for _, m := range metas {
			if k := kindOf(m.Component); k != "" {
				stale = append(stale, index.Ref{Kind: k, Ref: ref(m.ID)})
			}
		}
	}
	if len(gone) > 0 {
		if err := s.x.Forget(ctx, kinds, gone); err != nil {
			return err
		}
	}
	if err := s.x.Queue(ctx, stale, prio); err != nil {
		return err
	}
	return s.q.SetIndexFeed(ctx, store.SetIndexFeedParams{StorageKey: scope, Seq: token, LastID: 0, CaughtUp: true})
}

// Backfill implements index.Source: every collection compared with its
// documents (the first pass queues everything, a restart only what
// changed while the server was down); fromStart queues every object
// again.
func (s *Source) Backfill(ctx context.Context, fromStart bool) error {
	colls, err := s.pim.IndexedCollections(ctx)
	if err != nil {
		return err
	}
	for _, c := range colls {
		if err := s.compare(ctx, c.ID, c.SyncToken, index.Later, fromStart); err != nil {
			return err
		}
	}
	return nil
}

// Reconcile implements index.Source: the documents of collections that
// no longer exist are forgotten (a calendar deleted, or its owner: pim
// announces neither), and every collection is compared once more.
func (s *Source) Reconcile(ctx context.Context) error {
	scopes, err := s.q.IndexPimScopesGone(ctx)
	if err != nil {
		return err
	}
	for _, sc := range scopes {
		if err := s.x.ForgetScope(ctx, sc); err != nil {
			return err
		}
	}
	return s.Backfill(ctx, false)
}

// Load implements index.Source: the object as it is now, read as the
// server and written as text (text.go).
func (s *Source) Load(ctx context.Context, _, r string) (index.Loaded, error) {
	id, err := strconv.ParseInt(r, 10, 64)
	if err != nil {
		return index.Loaded{}, index.ErrGone
	}
	o, err := s.pim.ObjectByID(ctx, id)
	if errors.Is(err, pim.ErrNotFound) {
		return index.Loaded{}, index.ErrGone
	}
	if err != nil {
		return index.Loaded{}, err
	}
	_, coll, err := s.pim.Owner(ctx, o.CollectionID)
	if errors.Is(err, pim.ErrNotFound) {
		return index.Loaded{}, index.ErrGone
	}
	if err != nil {
		return index.Loaded{}, err
	}
	kind := kindOf(o.Component)
	if kind == "" || coll.Kind == pim.KindSubscription {
		return index.Loaded{}, index.ErrGone
	}
	d, err := describe(o, coll)
	if err != nil {
		// Stored text Hearth's own reader cannot read: not indexed, and
		// said so in the admin's list.
		return index.Loaded{Doc: index.Doc{Kind: kind, Ref: r, Scope: Scope(coll.ID), Title: o.Title, Path: coll.Name + "/" + o.Title,
			Mime: mimeOf(kind), Date: o.Modified, Etag: o.ETag}, Skip: "could not be read: " + err.Error()}, nil
	}
	return index.Loaded{
		Doc: index.Doc{Kind: kind, Ref: r, Scope: Scope(coll.ID), Title: d.title, Path: coll.Name + "/" + d.title, Mime: mimeOf(kind),
			People: d.people, Date: d.date, Size: int64(len(d.text)), Etag: o.ETag},
		Text: &d.text,
	}, nil
}

// mimeOf is the type a kind is stored as.
func mimeOf(kind string) string {
	if kind == KindContact {
		return "text/vcard"
	}
	return "text/calendar"
}

// Areas implements index.Source: the collections the person reads now,
// each a whole scope.
func (s *Source) Areas(ctx context.Context, v index.Viewer) ([]index.Area, error) {
	rs, err := s.pim.Readable(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	out := make([]index.Area, len(rs))
	for i, r := range rs {
		out[i] = index.Area{Scope: Scope(r.ID)}
	}
	return out, nil
}

// nowhere is a scope no document has.
const nowhere = "pim:none"

// Within implements index.Source: folders are Files' own, so a search
// narrowed to one finds no event, task or contact.
func (s *Source) Within(context.Context, index.Viewer, string) (index.Area, error) {
	return index.Area{Scope: nowhere}, nil
}

// Check implements index.Source: the hits whose collection the person
// reads now (asked again, not taken from the search's filter), as they
// see them. An event marked private or confidential is its calendar
// owner's alone: everyone else who reads the calendar sees only that
// the time is taken, so its words are not theirs to find.
func (s *Source) Check(ctx context.Context, v index.Viewer, docs []index.Candidate) (map[int64]index.Shown, error) {
	ids := make([]int64, 0, len(docs))
	doc := map[int64]int64{}
	for _, d := range docs {
		id, err := strconv.ParseInt(d.Ref, 10, 64)
		if err != nil {
			continue
		}
		ids = append(ids, id)
		doc[id] = d.ID
	}
	out := map[int64]index.Shown{}
	if len(ids) == 0 {
		return out, nil
	}
	rs, err := s.pim.Readable(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	readable := make(map[int64]pim.Readable, len(rs))
	for _, r := range rs {
		readable[r.ID] = r
	}
	briefs, err := s.pim.Briefs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, b := range briefs {
		r, ok := readable[b.CollectionID]
		kind := kindOf(b.Component)
		if !ok || kind == "" || (b.Private && r.OwnerID != v.ID) {
			continue
		}
		title := b.Title
		if title == "" {
			title = untitled
		}
		sh := index.Shown{Title: title, Path: "/" + r.Name + "/" + title, Date: b.Modified, Mime: mimeOf(kind)}
		coll, uri := strconv.FormatInt(b.CollectionID, 10), url.PathEscape(b.URI)
		switch kind {
		case KindEvent:
			// Calendar has no address for one event: its day opens.
			day := b.Modified.In(r.Zone).Format("2006-01-02")
			if b.Start != nil {
				day, sh.Date = b.Start.Day(r.Zone), b.Start.At
			}
			sh.Link, sh.Cite = "/calendar/day/"+day, coll+"/"+b.URI+"/"
		case KindTask:
			sh.Link, sh.Cite = "/tasks/t/"+coll+"/"+uri, coll+"/"+b.URI
		case KindContact:
			sh.Link, sh.Cite = "/contacts/c/"+coll+"/"+uri, coll+"/"+b.URI
		}
		out[doc[b.ID]] = sh
	}
	return out, nil
}
