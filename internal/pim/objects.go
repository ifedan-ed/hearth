package pim

// Resources in a collection: reading, storing (with the checks CalDAV and
// CardDAV require), deleting, and what changed since a sync token.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Objects lists a collection's resources.
func (s *Service) Objects(ctx context.Context, u User, coll Collection) ([]Object, error) {
	if coll.Access < AccessRead {
		return nil, ErrNotFound
	}
	rows, err := s.q.ListObjects(ctx, coll.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Object, len(rows))
	for i, r := range rows {
		out[i] = objectOf(r)
	}
	return out, nil
}

// Object finds one resource by its address.
func (s *Service) Object(ctx context.Context, u User, coll Collection, uri string) (Object, error) {
	if coll.Access < AccessRead {
		return Object{}, ErrNotFound
	}
	r, err := s.q.GetObject(ctx, store.GetObjectParams{CollectionID: coll.ID, Uri: uri})
	if errors.Is(err, pgx.ErrNoRows) {
		return Object{}, ErrNotFound
	}
	if err != nil {
		return Object{}, err
	}
	return objectOf(r), nil
}

// ObjectByUID finds one resource by its UID.
func (s *Service) ObjectByUID(ctx context.Context, u User, coll Collection, uid string) (Object, error) {
	if coll.Access < AccessRead {
		return Object{}, ErrNotFound
	}
	r, err := s.q.ObjectByUID(ctx, store.ObjectByUIDParams{CollectionID: coll.ID, Uid: uid})
	if errors.Is(err, pgx.ErrNoRows) {
		return Object{}, ErrNotFound
	}
	if err != nil {
		return Object{}, err
	}
	return objectOf(r), nil
}

// ObjectsAt finds several resources by address (multiget); missing ones
// are simply absent.
func (s *Service) ObjectsAt(ctx context.Context, u User, coll Collection, uris []string) ([]Object, error) {
	if coll.Access < AccessRead {
		return nil, ErrNotFound
	}
	rows, err := s.q.ObjectsByURI(ctx, store.ObjectsByURIParams{CollectionID: coll.ID, Uris: uris})
	if err != nil {
		return nil, err
	}
	out := make([]Object, len(rows))
	for i, r := range rows {
		out[i] = objectOf(r)
	}
	return out, nil
}

// Put is a write's conditions (HTTP If-Match / If-None-Match).
type Put struct {
	// IfMatch: the etag the client last saw; empty: no condition.
	IfMatch string
	// IfNoneMatch: only create (If-None-Match: *).
	IfNoneMatch bool
	// Origin as in Change.
	Origin string
	// NoScheduleReply: an attendee's change sends no reply to the
	// organizer (CalDAV Schedule-Reply: F, RFC 6638 8.1).
	NoScheduleReply bool
	// MailProgram: the write came from a mail program's account (Hearth
	// Mail's ActiveSync, signed in with an app password of the Mail
	// scope). Scheduling sends the answer of an invitation such a client
	// files already answered; from any other client a new copy says
	// nothing, as a calendar copied in must not. A copy such a client
	// writes or deletes while the person holds another copy of the same
	// event (a move between calendars done as a write and a delete) says
	// nothing either.
	MailProgram bool
}

// index is what is stored beside a resource's text.
type index struct {
	uid, component string
	first, last    *time.Time
	title, search  string
}

// check reads a resource for a collection and works out its index.
func (s *Service) check(coll Collection, data []byte) (index, error) {
	if len(data) > MaxObjectSize {
		return index{}, ErrTooLarge
	}
	if coll.Kind == KindAddressBook {
		c, err := readCard(data)
		if err != nil {
			return index{}, err
		}
		title, search := cardTexts(c)
		return index{uid: cardUID(c), component: CompCard, title: title, search: search}, nil
	}
	cal, err := ParseICS(data)
	if err != nil {
		return index{}, &Invalid{Reason: err.Error()}
	}
	if cal.Props.Get("METHOD") != nil {
		// RFC 4791 4.1: stored resources carry no METHOD.
		return index{}, &Invalid{Reason: "a stored calendar object has no METHOD"}
	}
	o, err := readObject(cal, coll.zone())
	if err != nil {
		return index{}, err
	}
	if !coll.Has(o.kind) {
		return index{}, &Invalid{Reason: "this calendar does not hold " + o.kind}
	}
	first, last := o.bounds()
	title, search := o.texts()
	return index{uid: o.uid, component: o.kind, first: first, last: last, title: title, search: search}, nil
}

// zone is the collection's zone for floating times.
func (c Collection) zone() *time.Location {
	if l := LoadZone(c.TimeZone); l != nil {
		return l
	}
	return time.UTC
}

// PutObject stores a resource at an address, creating or replacing it.
// It returns the stored object and whether it was new.
func (s *Service) PutObject(ctx context.Context, u User, coll Collection, uri string, data []byte, p Put) (Object, bool, error) {
	return s.putObject(ctx, u, coll, uri, data, p, nil)
}

func (s *Service) putObject(ctx context.Context, u User, coll Collection, uri string, data []byte, p Put, claim func(*store.Queries, string) error) (Object, bool, error) {
	if err := writable(coll, uri, p); err != nil {
		return Object{}, false, err
	}
	var old *Object
	o, err := s.Object(ctx, u, coll, uri)
	if err == nil {
		old = &o
	} else if !errors.Is(err, ErrNotFound) {
		return Object{}, false, err
	}
	if (p.IfNoneMatch && old != nil) || !matchesETag(old, p.IfMatch) {
		return Object{}, false, ErrPrecondition
	}
	w, err := s.prepareWrite(ctx, u, coll, uri, old, data, p)
	if err != nil {
		return Object{}, false, err
	}
	if old != nil && old.ETag == w.etag {
		return *old, false, nil
	}
	if err := s.tx(ctx, func(q *store.Queries) error {
		return w.apply(ctx, q, claim)
	}); err != nil {
		return Object{}, false, err
	}
	s.changed(ctx, w.change)
	return *w.change.New, old == nil, nil
}

func writable(coll Collection, uri string, p Put) error {
	if coll.Access < AccessWrite || (coll.Kind == KindSubscription && p.Origin != "subscription") {
		return ErrForbidden
	}
	if uri == "" || len(uri) > 255 || strings.Contains(uri, "/") {
		return fault.Invalid("uri", "Not a usable address")
	}
	return nil
}

func matchesETag(old *Object, match string) bool {
	return match == "" || old != nil && (match == "*" || match == old.ETag || match == `"`+old.ETag+`"`)
}

// Validate and index before taking a collection lock. The UPDATE then
// checks the exact version the guards saw, even when the caller supplied
// no ETag. A concurrent MOVE must never turn this into a write elsewhere.
type objectWrite struct {
	change    Change
	uri, etag string
	data      []byte
	ix        index
}

func (s *Service) prepareWrite(ctx context.Context, u User, coll Collection, uri string, old *Object, data []byte, p Put) (*objectWrite, error) {
	if coll.Kind != KindAddressBook {
		if old != nil && p.Origin == "dav" {
			data = keepHearthProps(old.Data, data)
		}
		data = completeTimezones(data)
		for _, g := range s.guards {
			var err error
			data, err = g.BeforeStore(ctx, u, coll, old, data, p.Origin)
			if err != nil {
				return nil, err
			}
		}
	}
	ix, err := s.check(coll, data)
	if err != nil {
		return nil, err
	}
	if old != nil && ix.uid != old.UID {
		return nil, &Invalid{Reason: "the UID of an existing item cannot change"}
	}
	return &objectWrite{
		change: Change{Actor: u, Collection: coll, Old: old, Origin: p.Origin, NoScheduleReply: p.NoScheduleReply, MailProgram: p.MailProgram},
		uri:    uri, etag: etagOf(data), data: data, ix: ix,
	}, nil
}

func (w *objectWrite) apply(ctx context.Context, q *store.Queries, claim func(*store.Queries, string) error) error {
	id, ix := w.change.Collection.ID, w.ix
	tok, err := q.BumpSyncToken(ctx, id)
	if err != nil {
		return err
	}
	if claim != nil {
		if err := claim(q, ix.uid); err != nil {
			return err
		}
	}
	var row store.PimObject
	if old := w.change.Old; old != nil {
		row, err = q.UpdateObject(ctx, store.UpdateObjectParams{ID: old.ID, CollectionID: id, Uri: w.uri, PreviousTag: old.ETag,
			Uid: ix.uid, Etag: w.etag, Component: ix.component, Data: string(w.data), Size: int32(len(w.data)),
			FirstStart: ix.first, LastEnd: ix.last, Title: ix.title, SearchText: ix.search})
	} else {
		row, err = q.InsertObject(ctx, store.InsertObjectParams{CollectionID: id, Uri: w.uri, Uid: ix.uid, Etag: w.etag,
			Component: ix.component, Data: string(w.data), Size: int32(len(w.data)), FirstStart: ix.first, LastEnd: ix.last,
			Title: ix.title, SearchText: ix.search})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPrecondition
	}
	if isUnique(err) {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.ConstraintName == "pim_objects_collection_id_uri_key" {
			return ErrPrecondition
		}
		return ErrUIDConflict
	}
	if err != nil {
		return err
	}
	saved := objectOf(row)
	w.change.New = &saved
	w.change.Collection.SyncToken = tok
	return q.AddChange(ctx, store.AddChangeParams{CollectionID: id, Token: tok, Uri: w.uri})
}

// putSplit commits both parts and both sync records before running either
// hook. A stale edit or a duplicate UID leaves the original series intact.
func (s *Service) putSplit(ctx context.Context, u User, coll Collection, old Object, before []byte, nextURI string, after []byte) (Object, error) {
	p := Put{Origin: "web"}
	if err := writable(coll, old.URI, p); err != nil {
		return Object{}, err
	}
	if err := writable(coll, nextURI, p); err != nil {
		return Object{}, err
	}
	if old.CollectionID != coll.ID || old.URI == nextURI {
		return Object{}, ErrPrecondition
	}
	first, err := s.prepareWrite(ctx, u, coll, old.URI, &old, before, p)
	if err != nil {
		return Object{}, err
	}
	next, err := s.prepareWrite(ctx, u, coll, nextURI, nil, after, p)
	if err != nil {
		return Object{}, err
	}
	if err := s.tx(ctx, func(q *store.Queries) error {
		if err := first.apply(ctx, q, nil); err != nil {
			return err
		}
		return next.apply(ctx, q, nil)
	}); err != nil {
		return Object{}, err
	}
	s.changed(ctx, first.change)
	s.changed(ctx, next.change)
	return *next.change.New, nil
}

// DeleteObject removes a resource.
func (s *Service) DeleteObject(ctx context.Context, u User, coll Collection, uri string, p Put) error {
	if coll.Access < AccessWrite || (coll.Kind == KindSubscription && p.Origin != "subscription") {
		return ErrForbidden
	}
	old, err := s.q.GetObject(ctx, store.GetObjectParams{CollectionID: coll.ID, Uri: uri})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	o := objectOf(old)
	if !matchesETag(&o, p.IfMatch) {
		return ErrPrecondition
	}
	err = s.tx(ctx, func(q *store.Queries) error {
		tok, err := q.BumpSyncToken(ctx, coll.ID)
		if err != nil {
			return err
		}
		removed, err := q.DeleteObject(ctx, store.DeleteObjectParams{ID: old.ID, CollectionID: coll.ID, Uri: uri, PreviousTag: old.Etag})
		if err != nil {
			return err
		}
		if removed != 1 {
			return ErrPrecondition
		}
		coll.SyncToken = tok
		return q.AddChange(ctx, store.AddChangeParams{CollectionID: coll.ID, Token: tok, Uri: uri, Deleted: true})
	})
	if err != nil {
		return err
	}
	s.changed(ctx, Change{Actor: u, Collection: coll, Old: &o, Origin: p.Origin, NoScheduleReply: p.NoScheduleReply, MailProgram: p.MailProgram})
	return nil
}

// Move controls a conditional rename. DAV can replace a destination. Web
// moves require an unused destination so an unrelated item is never lost.
type Move struct {
	IfMatch   string
	Overwrite bool
}

// MoveObject moves a resource without overwriting an existing one.
func (s *Service) MoveObject(ctx context.Context, u User, from Collection, uri string, to Collection, toURI string) (Object, error) {
	o, _, err := s.MoveObjectWith(ctx, u, from, uri, to, toURI, Move{})
	return o, err
}

// MoveObjectWith returns the moved resource and whether it replaced a
// destination. Both collections and both change records commit together.
func (s *Service) MoveObjectWith(ctx context.Context, u User, from Collection, uri string, to Collection, toURI string, p Move) (Object, bool, error) {
	if toURI == "" {
		toURI = uri
	}
	if err := writable(from, uri, Put{}); err != nil {
		return Object{}, false, err
	}
	if err := writable(to, toURI, Put{}); err != nil {
		return Object{}, false, err
	}
	if from.ID == to.ID && uri == toURI {
		return Object{}, false, ErrForbidden
	}
	if (from.Kind == KindAddressBook) != (to.Kind == KindAddressBook) {
		return Object{}, false, ErrWrongKind
	}
	old, err := s.Object(ctx, u, from, uri)
	if errors.Is(err, ErrNotFound) && p.IfMatch != "" {
		return Object{}, false, ErrPrecondition
	}
	if err != nil {
		return Object{}, false, err
	}
	if !matchesETag(&old, p.IfMatch) {
		return Object{}, false, ErrPrecondition
	}
	if !to.Has(old.Component) {
		return Object{}, false, ErrWrongKind
	}
	var moved store.PimObject
	var replaced *Object
	err = s.tx(ctx, func(q *store.Queries) error {
		// Opposite-direction moves lock the collections in the same
		// order. A rename within one collection still needs two tokens.
		a, b := &from, &to
		if a.ID > b.ID {
			a, b = b, a
		}
		var err error
		a.SyncToken, err = q.BumpSyncToken(ctx, a.ID)
		if err != nil {
			return err
		}
		b.SyncToken, err = q.BumpSyncToken(ctx, b.ID)
		if err != nil {
			return err
		}
		if p.Overwrite {
			target, err := q.DeleteMoveTarget(ctx, store.DeleteMoveTargetParams{CollectionID: to.ID, Uri: toURI})
			if err == nil {
				o := objectOf(target)
				replaced = &o
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		moved, err = q.MoveObject(ctx, store.MoveObjectParams{ID: old.ID, FromCollection: from.ID, FromUri: uri,
			PreviousTag: old.ETag, ToCollection: to.ID, Uri: toURI})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPrecondition
		}
		if isUnique(err) {
			if p.Overwrite {
				return ErrUIDConflict
			}
			return ErrExists
		}
		if err != nil {
			return err
		}
		if err := q.AddChange(ctx, store.AddChangeParams{CollectionID: from.ID, Token: from.SyncToken, Uri: uri, Deleted: true}); err != nil {
			return err
		}
		return q.AddChange(ctx, store.AddChangeParams{CollectionID: to.ID, Token: to.SyncToken, Uri: toURI})
	})
	if err != nil {
		return Object{}, false, err
	}
	n := objectOf(moved)
	// Two copies of the same UID can share a meeting link. Treat that
	// replacement as one update so it cannot cancel its own invitation.
	arrival := Change{Actor: u, Collection: to, New: &n, Origin: "move"}
	if replaced != nil {
		if replaced.UID == n.UID {
			arrival.Old = replaced
		} else {
			s.changed(ctx, Change{Actor: u, Collection: to, Old: replaced, Origin: "dav"})
		}
	}
	s.changed(ctx, Change{Actor: u, Collection: from, Old: &old, Origin: "move"})
	s.changed(ctx, arrival)
	return n, replaced != nil, nil
}

// SyncChange is one entry of a sync report.
type SyncChange struct {
	URI     string
	Deleted bool
	// Token is the change's sync token (the current one for a full
	// listing).
	Token int64
}

// ErrSyncTokenGone means a token is older than the changes kept: the
// client must sync from scratch (RFC 6578 valid-sync-token).
var ErrSyncTokenGone = fault.New(403, "invalid_sync_token", "This sync token is no longer valid")

// Changes lists what changed after a token (0: everything there is, as
// additions), and the collection's current token.
func (s *Service) Changes(ctx context.Context, u User, coll Collection, since int64) ([]SyncChange, int64, error) {
	if coll.Access < AccessRead {
		return nil, 0, ErrNotFound
	}
	cur, err := s.q.GetCollection(ctx, coll.ID)
	if err != nil {
		return nil, 0, err
	}
	if since <= 0 {
		meta, err := s.q.ListObjectMeta(ctx, coll.ID)
		if err != nil {
			return nil, 0, err
		}
		out := make([]SyncChange, len(meta))
		for i, m := range meta {
			out[i] = SyncChange{URI: m.Uri, Token: cur.SyncToken}
		}
		return out, cur.SyncToken, nil
	}
	if since > cur.SyncToken {
		return nil, 0, ErrSyncTokenGone
	}
	if since < cur.SyncToken {
		oldest, err := s.q.OldestChange(ctx, coll.ID)
		if err != nil {
			return nil, 0, err
		}
		// Changes up to `oldest-1` were trimmed: a token before that
		// cannot be answered exactly.
		if oldest == 0 || since < oldest-1 {
			return nil, 0, ErrSyncTokenGone
		}
	}
	rows, err := s.q.ChangesSince(ctx, store.ChangesSinceParams{CollectionID: coll.ID, Token: since})
	if err != nil {
		return nil, 0, err
	}
	out := make([]SyncChange, len(rows))
	for i, r := range rows {
		out[i] = SyncChange{URI: r.Uri, Deleted: r.Deleted, Token: r.Token}
	}
	return out, cur.SyncToken, nil
}

// TrimChanges forgets changes older than keep (the scheduler runs it).
func (s *Service) TrimChanges(ctx context.Context, keep time.Duration) (int64, error) {
	return s.q.TrimChanges(ctx, s.now().Add(-keep))
}

func (s *Service) tx(ctx context.Context, f func(q *store.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := f(s.q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// changed runs the hooks and tells everyone who sees the collection.
func (s *Service) changed(ctx context.Context, c Change) {
	for _, h := range s.hooks {
		h.Changed(ctx, c)
	}
	users, err := s.q.UsersWithAccess(ctx, c.Collection.ID)
	if err != nil {
		return
	}
	uri := ""
	switch {
	case c.New != nil:
		uri = c.New.URI
	case c.Old != nil:
		uri = c.Old.URI
	}
	s.publish(ctx, users, "pim.object", map[string]any{"collection": c.Collection.ID, "uri": uri, "deleted": c.New == nil, "syncToken": c.Collection.SyncToken})
}
