package pim

// Resources in a collection: reading, storing (with the checks CalDAV and
// CardDAV require), deleting, and what changed since a sync token.

import (
	"bytes"
	"context"
	"errors"
	"hearth/internal/etag"
	"net/url"
	"strings"
	"time"

	"github.com/emersion/go-ical"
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
	// IssuedMeeting comes only from a new server-issued meeting or an
	// authoritative booking. A client-supplied property cannot claim it.
	IssuedMeeting *string
	// BookingMove marks a calendar write after a booking or a move.
	// The reservation time has committed. Only Appointments sets it.
	BookingMove bool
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

// check reads a resource for a collection and works out its index. DAV
// reuses the checked calendar to preserve a meeting on a phone edit.
func (s *Service) check(coll Collection, data []byte) (index, *object, error) {
	if len(data) > MaxObjectSize {
		return index{}, nil, ErrTooLarge
	}
	if coll.Kind == KindAddressBook {
		c, err := readCard(data)
		if err != nil {
			return index{}, nil, err
		}
		title, search := cardTexts(c)
		return index{uid: cardUID(c), component: CompCard, title: title, search: search}, nil, nil
	}
	cal, err := ParseICS(data)
	if err != nil {
		return index{}, nil, &Invalid{Reason: err.Error()}
	}
	if cal.Props.Get("METHOD") != nil {
		// RFC 4791 4.1: stored resources carry no METHOD.
		return index{}, nil, &Invalid{Reason: "a stored calendar object has no METHOD"}
	}
	// The stored bounds are widened around UTC (bounds), whoever looks.
	o, err := readObject(cal, coll.Zone(time.UTC))
	if err != nil {
		return index{}, nil, err
	}
	if !coll.Has(o.kind) {
		return index{}, nil, &Invalid{Reason: "this calendar does not hold " + o.kind}
	}
	first, last := o.bounds()
	title, search := o.texts()
	return index{uid: o.uid, component: o.kind, first: first, last: last, title: title, search: search}, o, nil
}

// davMeeting runs after the UID check. A DAV client may lose X-properties
// when rebuilding an event. Restore the saved master's token only if that
// same invitation is still on the master. An explicit empty property or
// removing all its links takes the meeting out. MOVE keeps the object as-is.
func (o *object) davMeeting(old *Object, data []byte) ([]byte, error) {
	var prior *ical.Component
	var token string
	if old == nil && o.master != nil {
		// A copy carrying both parts of an invitation can later MOVE
		// over its original. The meeting's object binding, not this
		// property, decides which copy can reschedule or end the room.
		if t := text(o.master, PropTalkMeeting); len(t) == 22 && davInvitation(o.master, t) != "" {
			token = t
		}
	}
	if old != nil && old.Component == CompEvent && strings.Contains(old.Data, PropTalkMeeting) {
		cal, err := ParseICS([]byte(old.Data))
		if err != nil {
			return nil, invalid("could not read the previous meeting")
		}
		for _, c := range cal.Children {
			uid := c.Props.Get(ical.PropUID)
			if c.Name == CompEvent && c.Props.Get(ical.PropRecurrenceID) == nil && uid != nil && uid.Value == o.uid {
				prior, token = c, text(c, PropTalkMeeting)
				break
			}
		}
	}
	changed := false
	for _, c := range o.cal.Children {
		if c.Name != CompEvent {
			continue
		}
		props := c.Props[PropTalkMeeting]
		switch {
		case len(props) == 0:
			if c == o.master && prior != nil && len(token) == 22 {
				if link := davInvitation(prior, token); link != "" && link == davInvitation(c, token) {
					setText(c, PropTalkMeeting, token)
					changed = true
				}
			}
		case len(props) != 1:
			return nil, invalid("ambiguous meeting on an event")
		case props[0].Value == "" || old == nil && text(c, PropTalkMeeting) != token:
			c.Props.Del(PropTalkMeeting)
			changed = true
		case text(c, PropTalkMeeting) != token:
			return nil, invalid("a calendar edit cannot replace the event's meeting")
		case c == o.master && !bytes.Contains(data, []byte(PropTalkMeeting)):
			// Canonicalize a folded or lower-case name for MeetingOf.
			changed = true
		}
	}
	if !changed {
		return data, nil
	}
	out, err := EncodeICS(o.cal)
	if err != nil {
		return nil, invalid("could not save the event's meeting")
	}
	if len(out) > MaxObjectSize {
		return nil, ErrTooLarge
	}
	return out, nil
}

// davInvitation recognizes a complete invitation, including its original
// host. A token in a different site's URL, query or fragment is insufficient.
func davInvitation(c *ical.Component, token string) string {
	match := func(link string) bool {
		if !strings.HasSuffix(link, token) {
			return false
		}
		u, err := url.Parse(link)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
			return false
		}
		at := u.Scheme + "://" + u.Host
		return link == at+MeetPagePrefix+token || link == at+JoinPagePrefix+token
	}
	for _, field := range []string{ical.PropURL, ical.PropLocation} {
		if link := strings.TrimSpace(text(c, field)); match(link) {
			return link
		}
	}
	for link := range strings.FieldsSeq(text(c, ical.PropDescription)) {
		if match(link) {
			return link
		}
	}
	return ""
}

// zone is the zone of the collection's floating and all-day times: its
// own, else that of the person it is seen as.
func (c Collection) zone() *time.Location { return c.Zone(c.seenIn) }

// zoneOf is a person's time zone, read where the User came without one.
func (s *Service) zoneOf(ctx context.Context, u User) (*time.Location, error) {
	if u.Zone != nil || u.ID == 0 {
		return u.Zone, nil
	}
	r, err := s.q.GetUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	return UserOf(r).Zone, nil
}

// PutObject stores a resource at an address, creating or replacing it.
// It returns the stored object and whether it was new.
func (s *Service) PutObject(ctx context.Context, u User, coll Collection, uri string, data []byte, p Put) (Object, bool, error) {
	return s.putObject(ctx, u, coll, uri, data, p, nil)
}

// PutObjectWith runs a reservation guard in the calendar transaction.
// Only q may be used for storage inside claim.
func (s *Service) PutObjectWith(ctx context.Context, u User, coll Collection, uri string, data []byte, p Put, claim func(*store.Queries, string) error) (Object, bool, error) {
	return s.putObject(ctx, u, coll, uri, data, p, claim)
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
	// A compressing proxy may hand the client a weak copy of the tag
	// (package etag); it still names this version.
	return match == "" || old != nil && (match == "*" || etag.Bare(match) == old.ETag)
}

// BookingAt distinguishes the original resource from local guest copies
// and imports. After cancellation the same address may be reused.
func BookingAt(b store.ApptBooking, obj Object) bool {
	return b.EventUid == obj.UID && b.CalendarID != nil && *b.CalendarID == obj.CollectionID &&
		b.EventUri == obj.URI && (b.CancelledAt == nil || !obj.Created.After(*b.CancelledAt))
}

// A page title is always nonempty and can be shown to a meeting service.
func (s *Service) bookingTitle(ctx context.Context, coll Collection, o Object) (string, error) {
	b, err := s.bookingForEdit(ctx, coll, o)
	if err != nil || b == nil {
		return "", err
	}
	return b.Title, nil
}

// A copied invitation can have the same UID. Only the exact calendar
// resource saved with the booking owns its meeting.
func (s *Service) bookingForEdit(ctx context.Context, coll Collection, o Object) (*store.ApptBooking, error) {
	if !strings.HasPrefix(o.UID, "appt-") {
		return nil, nil
	}
	b, err := s.q.ApptBookingByUID(ctx, o.UID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A booking page can write to a shared calendar. The appointment
	// organiser and the calendar's owner may be different people.
	if o.CollectionID != coll.ID || !BookingAt(b, o) {
		return nil, nil
	}
	return &b, nil
}

// ErrBookingMeeting protects the invitation printed on the confirmation
// and in the visitor's calendar even if an editor omits the old link.
var ErrBookingMeeting = fault.Invalid("booking_meeting", "This appointment keeps the meeting chosen at booking. To change it, cancel the appointment and make a new booking.")

// Validate and index before taking a collection lock. The UPDATE then
// checks the exact version the guards saw, even when the caller supplied
// no ETag. A concurrent MOVE must never turn this into a write elsewhere.
type objectWrite struct {
	issuedMeeting    *string
	movingInvitation string
	checkConnection  func(context.Context, *store.Queries) error
	confirming       *store.ApptCurrentMoveParams
	change           Change
	uri, etag        string
	data             []byte
	ix               index
}

func (s *Service) prepareWrite(ctx context.Context, u User, coll Collection, uri string, old *Object, data []byte, p Put) (*objectWrite, error) {
	if coll.Kind != KindAddressBook {
		if old != nil && old.Component == CompTodo && p.Origin == "dav" {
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
	ix, cal, err := s.check(coll, data)
	if err != nil {
		return nil, err
	}
	if old != nil && ix.uid != old.UID {
		return nil, &Invalid{Reason: "the UID of an existing item cannot change"}
	}
	if p.Origin == "dav" && ix.component == CompEvent {
		// Only the private meeting property changes. It contributes
		// neither to the time bounds nor to the indexed text.
		data, err = cal.davMeeting(old, data)
		if err != nil {
			return nil, err
		}
	}
	var movingInvitation string
	var checkConnection func(context.Context, *store.Queries) error
	var confirming *store.ApptCurrentMoveParams
	if old != nil && ix.component == CompEvent && strings.HasPrefix(old.UID, "appt-") {
		previous, _ := MeetingOf(old.Data)
		current, cancelled := MeetingOf(string(data))
		// Calendar and CalDAV can move an appointment outside the
		// booking form. Check the original invitation for a new time.
		// Allow notes, cancellation and Appointments' own calendar repair.
		same := func(a, b *time.Time) bool {
			return a == b || a != nil && b != nil && a.Equal(*b)
		}
		moving := current != "" && !cancelled && !p.BookingMove &&
			(!same(old.Start, ix.first) || !same(old.End, ix.last))
		if current != previous || moving {
			b, err := s.bookingForEdit(ctx, coll, *old)
			if err != nil {
				return nil, err
			}
			if b != nil {
				if current != previous {
					return nil, ErrBookingMeeting
				}
				// A second calendar client can finish a committed public
				// move. It has not chosen a new slot. Keep this repair
				// possible even if the invitation has since closed.
				confirm := b.PendingCalendarStart != nil && b.PendingCalendarObjectID != nil && *b.PendingCalendarObjectID == old.ID &&
					b.Meeting != nil && *b.Meeting == current
				if confirm {
					// The search index widens both ends for floating times.
					// Compare actual instants just as Appointments does.
					occ, ok := FirstOccurrenceOf(cal.cal, coll.Zone(time.UTC))
					confirm = ok && !occ.Recurring && !occ.AllDay && occ.Start.Equal(b.StartsAt) && occ.End.Equal(b.EndsAt)
				}
				if confirm {
					confirming = &store.ApptCurrentMoveParams{ID: b.ID, OwnerID: b.OwnerID, StartsAt: b.StartsAt, EndsAt: b.EndsAt,
						EventUid: b.EventUid, EventUri: b.EventUri, CalendarID: b.CalendarID, CalendarMoveRevision: b.CalendarMoveRevision}
				} else {
					movingInvitation = current
					if check := s.bookingConnection; check != nil &&
						(b.ConferenceProvider != nil || b.BigbluebuttonConnectionID != nil || b.JitsiConnectionID != nil || b.PlugnmeetConnectionID != nil) {
						checkConnection = func(ctx context.Context, q *store.Queries) error { return check(ctx, q, *b) }
					}
				}
			}
		}
	}
	return &objectWrite{
		issuedMeeting: p.IssuedMeeting, movingInvitation: movingInvitation, confirming: confirming, checkConnection: checkConnection,
		change: Change{Actor: u, Collection: coll, Old: old, Origin: p.Origin, BookingMove: p.BookingMove,
			NoScheduleReply: p.NoScheduleReply, MailProgram: p.MailProgram},
		uri: uri, etag: etagOf(data), data: data, ix: ix,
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
	// UpdateObject has locked the exact calendar version. Verify
	// either a pending reservation or the open invitation second.
	// Refusal rolls the event and the collection's sync token back.
	if w.confirming != nil {
		if _, err := q.ApptCurrentMove(ctx, *w.confirming); errors.Is(err, pgx.ErrNoRows) {
			return ErrPrecondition
		} else if err != nil {
			return err
		}
	} else if w.movingInvitation != "" {
		open, err := q.TalkBookingInvitationOpen(ctx, w.movingInvitation)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !open {
			return fault.Invalid("booking_meeting_closed", "This appointment's meeting is closed. Cancel the appointment and book again to choose a new time.")
		}
		if w.checkConnection != nil {
			if err := w.checkConnection(ctx, q); err != nil {
				return err
			}
		}
	}
	if w.issuedMeeting != nil {
		if err := q.TalkBindEvent(ctx, store.TalkBindEventParams{
			Token: *w.issuedMeeting, ObjectID: row.ID, OwnerID: w.change.Actor.ID,
		}); err != nil {
			return err
		}
	}
	saved := objectOf(row)
	w.change.New = &saved
	w.change.Collection.SyncToken = tok
	return q.AddChange(ctx, store.AddChangeParams{CollectionID: id, Token: tok, Uri: w.uri})
}

// putSplit commits both parts and both sync records before running either
// hook. A stale edit or a duplicate UID leaves the original series intact.
func (s *Service) putSplit(ctx context.Context, u User, coll Collection, old Object, before []byte, nextURI string, after []byte, issued *string) (Object, error) {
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
	p.IssuedMeeting = issued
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

// A floating appointment moved into another zone can gain a different
// instant even though its wall time is unchanged. The owner's copy and
// every guest update must agree on both the new instant and sequence.
func (s *Service) shiftedBooking(old Object, to Collection, uri string) (store.UpdateObjectParams, error) {
	ix, o, err := s.check(to, []byte(old.Data))
	if err != nil {
		return store.UpdateObjectParams{}, err
	}
	if o == nil || o.master == nil {
		return store.UpdateObjectParams{}, ErrPrecondition
	}
	advanceEventSequence(o.master)
	stamp := s.now().UTC().Format(fmtUTC)
	setRaw(o.master, ical.PropDateTimeStamp, stamp)
	setRaw(o.master, ical.PropLastModified, stamp)
	data, err := EncodeICS(o.cal)
	if err != nil {
		return store.UpdateObjectParams{}, err
	}
	if len(data) > MaxObjectSize {
		return store.UpdateObjectParams{}, ErrTooLarge
	}
	return store.UpdateObjectParams{ID: old.ID, CollectionID: to.ID, Uri: uri, PreviousTag: old.ETag,
		Uid: ix.uid, Etag: etagOf(data), Component: ix.component, Data: string(data), Size: int32(len(data)),
		FirstStart: ix.first, LastEnd: ix.last, Title: ix.title, SearchText: ix.search}, nil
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
	if from.ID != to.ID && Hidden(from, old) {
		return Object{}, false, ErrForbidden
	}
	if !to.Has(old.Component) {
		return Object{}, false, ErrWrongKind
	}
	// Parse appointment clocks before taking locks. A floating event may
	// change time in a new zone, in which case the arrival is a real edit.
	booking := old.Component == CompEvent && strings.HasPrefix(old.UID, "appt-")
	var source, destination Occurrence
	var shift store.UpdateObjectParams
	var shiftErr error
	if booking {
		source, _ = FirstOccurrence([]byte(old.Data), from.Zone(time.UTC))
		destination = source
		if from.TimeZone != to.TimeZone {
			destination, _ = FirstOccurrence([]byte(old.Data), to.Zone(time.UTC))
			if !destination.Start.Equal(source.Start) || !destination.End.Equal(source.End) {
				shift, shiftErr = s.shiftedBooking(old, to, toURI)
			}
		}
	}
	var relocated bool
	var moved store.PimObject
	var replaced *Object
	err = s.tx(ctx, func(q *store.Queries) error {
		var bookingOwner int64
		if booking {
			id, err := q.ApptRelocationOwner(ctx, store.ApptRelocationOwnerParams{Uid: old.UID, OldCalendar: from.ID, OldUri: uri})
			if err == nil {
				if err := q.ApptLockOwner(ctx, id); err != nil {
					return err
				}
				bookingOwner = id
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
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
				if Hidden(to, o) {
					return ErrForbidden
				}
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
		if bookingOwner != 0 {
			// A public move must see the event at exactly one address,
			// even before the first post-commit hook runs. Recheck the
			// address and slot under the booking owner's lock.
			b, err := q.ApptRelocateBooking(ctx, store.ApptRelocateBookingParams{
				OwnerID: bookingOwner, Uid: old.UID, OldCalendar: from.ID, OldUri: uri, SourceModified: old.Modified,
				NewCalendar: to.ID, NewUri: toURI,
			})
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				// An attendee's copy, or an import after cancellation.
			case err != nil:
				return err
			case b.Status != "booked":
				// A cancellation can be deleting the original event.
				if source.Component == nil || !strings.EqualFold(text(source.Component, ical.PropStatus), "CANCELLED") {
					return ErrPrecondition
				}
			case !b.StartsAt.Equal(source.Start) || !b.EndsAt.Equal(source.End):
				// The booking has a new slot whose calendar write is pending.
				return ErrPrecondition
			default:
				relocated = destination.Start.Equal(source.Start) && destination.End.Equal(source.End)
				if !relocated {
					if shiftErr != nil {
						return shiftErr
					}
					moved, err = q.UpdateObject(ctx, shift)
					if err != nil {
						return err
					}
				}
			}
		}
		if replaced != nil && replaced.UID == moved.Uid && moved.Component == CompEvent {
			previous, _ := MeetingOf(replaced.Data)
			if now, _ := MeetingOf(moved.Data); previous != "" && previous == now {
				if err := q.TalkMoveEventBinding(ctx, store.TalkMoveEventBindingParams{
					Token: now, ObjectID: moved.ID, ReplacedID: replaced.ID,
				}); err != nil {
					return err
				}
			}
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
	arrival := Change{Actor: u, Collection: to, New: &n, Origin: "move", BookingMove: relocated}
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
