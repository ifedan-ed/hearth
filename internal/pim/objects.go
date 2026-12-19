package pim

// Resources in a collection: reading, storing (with the checks CalDAV and
// CardDAV require), deleting, and what changed since a sync token.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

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
	if coll.Access < AccessWrite || (coll.Kind == KindSubscription && p.Origin != "subscription") {
		return Object{}, false, ErrForbidden
	}
	if uri == "" || len(uri) > 255 || strings.Contains(uri, "/") {
		return Object{}, false, fault.Invalid("uri", "Not a usable address")
	}
	old, err := s.q.GetObject(ctx, store.GetObjectParams{CollectionID: coll.ID, Uri: uri})
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Object{}, false, err
	}
	if p.IfNoneMatch && exists {
		return Object{}, false, ErrPrecondition
	}
	if p.IfMatch != "" && (!exists || (p.IfMatch != "*" && strings.Trim(p.IfMatch, `"`) != old.Etag)) {
		return Object{}, false, ErrPrecondition
	}
	var oldObj *Object
	if exists {
		o := objectOf(old)
		oldObj = &o
	}
	if coll.Kind != KindAddressBook {
		if exists && p.Origin == "dav" {
			data = keepHearthProps(old.Data, data)
		}
		data = completeTimezones(data)
		for _, g := range s.guards {
			data, err = g.BeforeStore(ctx, u, coll, oldObj, data, p.Origin)
			if err != nil {
				return Object{}, false, err
			}
		}
	}
	ix, err := s.check(coll, data)
	if err != nil {
		return Object{}, false, err
	}
	if exists && ix.uid != old.Uid {
		// RFC 4791 5.3.2.1: a resource keeps its UID.
		return Object{}, false, &Invalid{Reason: "the UID of an existing item cannot change"}
	}
	etag := etagOf(data)
	if exists && etag == old.Etag {
		return objectOf(old), false, nil
	}
	var row store.PimObject
	err = s.tx(ctx, func(q *store.Queries) error {
		tok, err := q.BumpSyncToken(ctx, coll.ID)
		if err != nil {
			return err
		}
		if claim != nil {
			if err := claim(q, ix.uid); err != nil {
				return err
			}
		}
		if exists {
			row, err = q.UpdateObject(ctx, store.UpdateObjectParams{ID: old.ID, Uid: ix.uid, Etag: etag, Component: ix.component,
				Data: string(data), Size: int32(len(data)), FirstStart: ix.first, LastEnd: ix.last, Title: ix.title, SearchText: ix.search})
		} else {
			row, err = q.InsertObject(ctx, store.InsertObjectParams{CollectionID: coll.ID, Uri: uri, Uid: ix.uid, Etag: etag,
				Component: ix.component, Data: string(data), Size: int32(len(data)), FirstStart: ix.first, LastEnd: ix.last,
				Title: ix.title, SearchText: ix.search})
		}
		if isUnique(err) {
			return ErrUIDConflict
		}
		if err != nil {
			return err
		}
		coll.SyncToken = tok
		return q.AddChange(ctx, store.AddChangeParams{CollectionID: coll.ID, Token: tok, Uri: uri, Deleted: false})
	})
	if err != nil {
		return Object{}, false, err
	}
	obj := objectOf(row)
	s.changed(ctx, Change{Actor: u, Collection: coll, Old: oldObj, New: &obj, Origin: p.Origin, NoScheduleReply: p.NoScheduleReply, MailProgram: p.MailProgram})
	return obj, !exists, nil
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
	if p.IfMatch != "" && p.IfMatch != "*" && strings.Trim(p.IfMatch, `"`) != old.Etag {
		return ErrPrecondition
	}
	err = s.tx(ctx, func(q *store.Queries) error {
		tok, err := q.BumpSyncToken(ctx, coll.ID)
		if err != nil {
			return err
		}
		if err := q.DeleteObject(ctx, old.ID); err != nil {
			return err
		}
		coll.SyncToken = tok
		return q.AddChange(ctx, store.AddChangeParams{CollectionID: coll.ID, Token: tok, Uri: uri, Deleted: true})
	})
	if err != nil {
		return err
	}
	o := objectOf(old)
	s.changed(ctx, Change{Actor: u, Collection: coll, Old: &o, Origin: p.Origin, NoScheduleReply: p.NoScheduleReply, MailProgram: p.MailProgram})
	return nil
}

// MoveObject moves a resource to another collection of the same kind
// (dragging an event to another calendar; a DAV MOVE).
func (s *Service) MoveObject(ctx context.Context, u User, from Collection, uri string, to Collection, toURI string) (Object, error) {
	if from.Access < AccessWrite || to.Access < AccessWrite || to.Kind == KindSubscription || from.Kind == KindSubscription {
		return Object{}, ErrForbidden
	}
	if (from.Kind == KindAddressBook) != (to.Kind == KindAddressBook) {
		return Object{}, ErrWrongKind
	}
	old, err := s.Object(ctx, u, from, uri)
	if err != nil {
		return Object{}, err
	}
	if toURI == "" {
		toURI = uri
	}
	if !to.Has(old.Component) {
		return Object{}, ErrWrongKind
	}
	var moved store.PimObject
	err = s.tx(ctx, func(q *store.Queries) error {
		t1, err := q.BumpSyncToken(ctx, from.ID)
		if err != nil {
			return err
		}
		t2, err := q.BumpSyncToken(ctx, to.ID)
		if err != nil {
			return err
		}
		if err := q.MoveObject(ctx, store.MoveObjectParams{ID: old.ID, ToCollection: to.ID, Uri: toURI}); err != nil {
			if isUnique(err) {
				return ErrExists
			}
			return err
		}
		if err := q.AddChange(ctx, store.AddChangeParams{CollectionID: from.ID, Token: t1, Uri: uri, Deleted: true}); err != nil {
			return err
		}
		if err := q.AddChange(ctx, store.AddChangeParams{CollectionID: to.ID, Token: t2, Uri: toURI, Deleted: false}); err != nil {
			return err
		}
		moved, err = q.GetObjectByID(ctx, old.ID)
		return err
	})
	if err != nil {
		return Object{}, err
	}
	n := objectOf(moved)
	s.changed(ctx, Change{Actor: u, Collection: from, Old: &old, Origin: "move"})
	s.changed(ctx, Change{Actor: u, Collection: to, New: &n, Origin: "move"})
	return n, nil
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
