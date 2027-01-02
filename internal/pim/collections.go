package pim

// Collections: listing what a person sees, making, changing, sharing and
// publishing calendars and address books.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/lookback"
)

// Default collections every account starts with, at the addresses
// CalDAV and CardDAV clients set up for this kind of server look for.
const (
	DefaultCalendar    = "personal"
	DefaultAddressBook = "contacts"
)

var (
	uriRe   = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,100}$`)
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?$`)
)

// validComponents are what a calendar may be made to hold.
var validComponents = map[string]bool{CompEvent: true, CompTodo: true, CompJournal: true}

// view is a row as somebody sees it; zone is theirs (zoneOf).
func (s *Service) view(r store.PimCollection, owner string, access Access, zone *time.Location) Collection {
	c := Collection{ID: r.ID, OwnerID: r.OwnerID, OwnerName: owner, Kind: r.Kind, URI: r.Uri, Name: r.Name, Description: r.Description,
		Color: r.Color, Order: r.SortOrder, TimeZone: r.Timezone, Components: r.Components, SyncToken: r.SyncToken, Access: access,
		Writable: access >= AccessWrite && r.Kind != KindSubscription, Owned: access == AccessOwner,
		Refresh: r.RefreshSeconds, RefreshedAt: r.RefreshedAt, UpdatedAt: r.UpdatedAt,
		OwnName: r.Name, OwnColor: r.Color, seenIn: zone}
	// A subscription's address is often its key (a private feed), and goes
	// on working after a share ends: its owner's alone. Why a refresh failed
	// may quote it.
	if c.Owned {
		c.SourceURL, c.RefreshErr = r.SourceUrl, r.RefreshError
	} else if r.RefreshError != "" {
		c.RefreshErr = "The calendar could not be refreshed"
	}
	if r.PublishToken != nil {
		c.Published, c.PublishTok = true, *r.PublishToken
	}
	if c.Components == nil {
		c.Components = []string{}
	}
	if c.Sections = r.TaskSections; c.Sections == nil {
		c.Sections = []string{}
	}
	return c
}

// applyPrefs puts a person's own name, colour, order and hiding on.
func applyPrefs(c *Collection, p store.PimPref) {
	if p.Name != "" {
		c.Name = p.Name
	}
	if p.Color != "" {
		c.Color = p.Color
	}
	if p.SortOrder != nil {
		c.Order = *p.SortOrder
	}
	c.Hidden = p.Hidden
}

// EnsureDefaults makes the account's first calendar and address book when
// it has none of that kind, and its Inbox task list once. Safe to call on
// every sign-in or listing.
func (s *Service) EnsureDefaults(ctx context.Context, u User) error {
	if u.Guest {
		return nil
	}
	err := s.makeDefaults(ctx, u)
	if lookback.Refused(err) {
		return nil // a copy shows who had none as they were
	}
	return err
}

func (s *Service) makeDefaults(ctx context.Context, u User) error {
	for _, d := range []struct {
		kind, uri, name string
		comps           []string
	}{
		{KindCalendar, DefaultCalendar, "Personal", []string{CompEvent, CompTodo}},
		{KindAddressBook, DefaultAddressBook, "Contacts", nil},
	} {
		// A calendar with events: a list of tasks only (the Inbox, made
		// first when a task needed it) does not stand in for one.
		var n int64
		var err error
		if d.kind == KindCalendar {
			n, err = s.q.CountOwnEventCalendars(ctx, u.ID)
		} else {
			n, err = s.q.CountOwnCollections(ctx, store.CountOwnCollectionsParams{OwnerID: u.ID, Kind: d.kind})
		}
		if err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		color := ""
		if d.kind == KindCalendar {
			color = "#0082c9"
		}
		// Taken: a request beside this one made it first (a new
		// account's first page asks for calendars and contacts at once).
		_, err = s.q.CreateCollection(ctx, store.CreateCollectionParams{OwnerID: u.ID, Kind: d.kind, Uri: d.uri, Name: d.name,
			Color: color, Components: orEmpty(d.comps)})
		if err != nil && !taken(err) {
			return err
		}
	}
	// The Inbox (taskinbox.go), made once: a listing after it was deleted
	// leaves it gone until a task needs it.
	made, err := s.inboxMade(ctx, u)
	if err != nil || made {
		return err
	}
	_, err = s.TaskInbox(ctx, u)
	return err
}

func orEmpty(x []string) []string {
	if x == nil {
		return []string{}
	}
	return x
}

// Collections lists what a user sees of a kind ("" for all): their own
// and those shared with them.
func (s *Service) Collections(ctx context.Context, u User, kind string) ([]Collection, error) {
	if err := s.EnsureDefaults(ctx, u); err != nil {
		return nil, err
	}
	own, err := s.q.OwnCollections(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	shared, err := s.q.SharedCollections(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	prefs, err := s.q.GetPrefs(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	zone, err := s.zoneOf(ctx, u)
	if err != nil {
		return nil, err
	}
	pm := map[int64]store.PimPref{}
	for _, p := range prefs {
		pm[p.CollectionID] = p
	}
	var out []Collection
	for _, r := range own {
		if kind != "" && r.Kind != kind {
			continue
		}
		c := s.view(r, u.Username, AccessOwner, zone)
		if p, ok := pm[r.ID]; ok {
			applyPrefs(&c, p)
		}
		out = append(out, c)
	}
	for _, r := range shared {
		if kind != "" && r.Kind != kind {
			continue
		}
		a := AccessRead
		if r.Writable {
			a = AccessWrite
		}
		c := s.view(store.PimCollection{ID: r.ID, OwnerID: r.OwnerID, Kind: r.Kind, Uri: r.Uri, Name: r.Name, Description: r.Description,
			Color: r.Color, SortOrder: r.SortOrder, Timezone: r.Timezone, Components: r.Components, SyncToken: r.SyncToken,
			SourceUrl: r.SourceUrl, RefreshSeconds: r.RefreshSeconds, RefreshedAt: r.RefreshedAt, RefreshError: r.RefreshError,
			PublishToken: r.PublishToken, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, TaskSections: r.TaskSections}, r.OwnerName, a, zone)
		if p, ok := pm[r.ID]; ok {
			applyPrefs(&c, p)
		}
		out = append(out, c)
	}
	if out == nil {
		out = []Collection{}
	}
	return out, nil
}

// access works out what a user may do with a collection row.
func (s *Service) access(ctx context.Context, u User, r store.PimCollection) (Access, error) {
	if r.OwnerID == u.ID {
		return AccessOwner, nil
	}
	a, err := s.q.ShareAccess(ctx, store.ShareAccessParams{CollectionID: r.ID, UserID: &u.ID})
	if err != nil {
		return AccessNone, err
	}
	switch {
	case !a.Shared:
		return AccessNone, nil
	case a.Writable:
		return AccessWrite, nil
	}
	return AccessRead, nil
}

// Collection finds one by id, as the user sees it (ErrNotFound when they
// may not see it, so its existence is not told).
func (s *Service) Collection(ctx context.Context, u User, id int64) (Collection, error) {
	r, err := s.q.GetCollection(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Collection{}, ErrNotFound
	}
	if err != nil {
		return Collection{}, err
	}
	return s.seen(ctx, u, r)
}

// CollectionAt finds one by its address: owner's username, kind and uri.
// A subscription is found under the calendar kind too (DAV clients see
// subscriptions among calendars).
func (s *Service) CollectionAt(ctx context.Context, u User, ownerID int64, kind, uri string) (Collection, error) {
	r, err := s.q.CollectionByURI(ctx, store.CollectionByURIParams{OwnerID: ownerID, Kind: kind, Uri: uri})
	if errors.Is(err, pgx.ErrNoRows) && kind == KindCalendar {
		r, err = s.q.CollectionByURI(ctx, store.CollectionByURIParams{OwnerID: ownerID, Kind: KindSubscription, Uri: uri})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Collection{}, ErrNotFound
	}
	if err != nil {
		return Collection{}, err
	}
	return s.seen(ctx, u, r)
}

func (s *Service) seen(ctx context.Context, u User, r store.PimCollection) (Collection, error) {
	a, err := s.access(ctx, u, r)
	if err != nil {
		return Collection{}, err
	}
	if a == AccessNone {
		return Collection{}, ErrNotFound
	}
	owner := u.Username
	if r.OwnerID != u.ID {
		ou, err := s.q.GetUser(ctx, r.OwnerID)
		if err != nil {
			return Collection{}, err
		}
		owner = ou.Username
	}
	zone, err := s.zoneOf(ctx, u)
	if err != nil {
		return Collection{}, err
	}
	c := s.view(r, owner, a, zone)
	prefs, err := s.q.GetPrefs(ctx, u.ID)
	if err != nil {
		return Collection{}, err
	}
	for _, p := range prefs {
		if p.CollectionID == r.ID {
			applyPrefs(&c, p)
		}
	}
	return c, nil
}

// Published finds a published collection by its public token; while its
// owner's account is disabled there is none.
func (s *Service) Published(ctx context.Context, token string) (Collection, error) {
	if token == "" {
		return Collection{}, ErrNotFound
	}
	r, err := s.q.CollectionByPublishToken(ctx, &token)
	if errors.Is(err, pgx.ErrNoRows) {
		return Collection{}, ErrNotFound
	}
	if err != nil {
		return Collection{}, err
	}
	ou, err := s.q.GetUser(ctx, r.OwnerID)
	if err != nil {
		return Collection{}, err
	}
	if ou.DisabledAt != nil {
		return Collection{}, ErrNotFound
	}
	return s.view(r, ou.Username, AccessRead, UserOf(ou).Zone), nil
}

// NewCollection is what making or changing a collection takes.
type NewCollection struct {
	Kind        string
	URI         string // empty: made from the name
	Name        string
	Description string
	Color       string
	Order       int32
	TimeZone    string
	Components  []string
	SourceURL   string // subscriptions
	Refresh     int32  // subscriptions, seconds
}

func (n *NewCollection) check() error {
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" || len(n.Name) > 200 {
		return fault.Invalid("name", "Use 1 to 200 characters for the name")
	}
	if len(n.Description) > 2000 {
		return fault.Invalid("description", "The description is too long")
	}
	if n.Color != "" && !colorRe.MatchString(n.Color) {
		return fault.Invalid("color", "The colour must look like #3366cc")
	}
	if n.TimeZone != "" && LoadZone(n.TimeZone) == nil {
		return fault.Invalid("timezone", "Unknown time zone")
	}
	switch n.Kind {
	case KindCalendar:
		if len(n.Components) == 0 {
			n.Components = []string{CompEvent, CompTodo}
		}
		for _, c := range n.Components {
			if !validComponents[c] {
				return fault.Invalid("components", "A calendar holds VEVENT, VTODO or VJOURNAL")
			}
		}
	case KindAddressBook:
		n.Components = nil
	case KindSubscription:
		n.Components = []string{CompEvent, CompTodo}
		if err := checkFeedURL(n.SourceURL); err != nil {
			return err
		}
		if n.Refresh == 0 {
			n.Refresh = 3600
		}
		if n.Refresh < 300 || n.Refresh > 7*86400 {
			return fault.Invalid("refresh", "Refresh between every 5 minutes and once a week")
		}
	default:
		return fault.Invalid("kind", "Unknown kind of collection")
	}
	return nil
}

// checkFeedURL takes http, https and webcal addresses.
func checkFeedURL(u string) error {
	l := strings.ToLower(u)
	if !(strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "webcal://") || strings.HasPrefix(l, "webcals://")) || len(u) > 2000 {
		return fault.Invalid("source_url", "Give the calendar's web address (https:// or webcal://)")
	}
	return nil
}

// slug turns a name into an address segment.
func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_' || r == '.':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 60 {
		out = out[:60]
	}
	if out == "" || out == "inbox" || out == "outbox" {
		out = "c-" + randomToken(4)
	}
	return out
}

// CreateCollection makes a collection the user owns. With no URI, one is
// made from the name (and a number when taken).
func (s *Service) CreateCollection(ctx context.Context, u User, n NewCollection) (Collection, error) {
	if u.Guest {
		return Collection{}, ErrForbidden
	}
	if err := n.check(); err != nil {
		return Collection{}, err
	}
	explicit := n.URI != ""
	if explicit && (!uriRe.MatchString(n.URI) || n.URI == "inbox" || n.URI == "outbox" || n.URI == "." || n.URI == "..") {
		return Collection{}, fault.Invalid("uri", "Not a usable address for a collection")
	}
	base := n.URI
	if !explicit {
		base = slug(n.Name)
	}
	for i := 0; i < 50; i++ {
		uri := base
		if i > 0 {
			uri = fmt.Sprintf("%s-%d", base, i+1)
		}
		// Calendars and subscriptions share one address space on DAV.
		if n.Kind != KindAddressBook {
			other := KindSubscription
			if n.Kind == KindSubscription {
				other = KindCalendar
			}
			if _, err := s.q.CollectionByURI(ctx, store.CollectionByURIParams{OwnerID: u.ID, Kind: other, Uri: uri}); err == nil {
				if explicit {
					return Collection{}, ErrExists
				}
				continue
			}
		}
		r, err := s.q.CreateCollection(ctx, store.CreateCollectionParams{OwnerID: u.ID, Kind: n.Kind, Uri: uri, Name: n.Name,
			Description: n.Description, Color: n.Color, SortOrder: n.Order, Timezone: n.TimeZone, Components: orEmpty(n.Components),
			SourceUrl: n.SourceURL, RefreshSeconds: n.Refresh})
		if taken(err) {
			if explicit {
				return Collection{}, ErrExists
			}
			continue
		}
		if err != nil {
			return Collection{}, err
		}
		zone, err := s.zoneOf(ctx, u)
		if err != nil {
			return Collection{}, err
		}
		c := s.view(r, u.Username, AccessOwner, zone)
		s.collectionEvent(ctx, c, "pim.collection")
		return c, nil
	}
	return Collection{}, ErrExists
}

// UpdateCollection changes a collection. The owner changes it for
// everyone; a sharee changes only how they see it (name, colour, order,
// hidden), which is kept as their preference.
func (s *Service) UpdateCollection(ctx context.Context, u User, id int64, n NewCollection, hidden bool) (Collection, error) {
	c, err := s.Collection(ctx, u, id)
	if err != nil {
		return Collection{}, err
	}
	n.Kind = c.Kind
	if c.Kind == KindSubscription && n.SourceURL == "" {
		n.SourceURL = c.SourceURL
	}
	if c.Access != AccessOwner && c.Kind == KindSubscription {
		// They change how they see it, never the feed, whose address they
		// are not told: it is checked as a plain calendar.
		n.Kind = KindCalendar
	}
	if err := n.check(); err != nil {
		return Collection{}, err
	}
	if c.Access != AccessOwner {
		order := n.Order
		name, color := n.Name, n.Color
		if name == c.OwnName {
			name = ""
		}
		if color == c.OwnColor {
			color = ""
		}
		if err := s.q.UpsertPrefs(ctx, store.UpsertPrefsParams{CollectionID: id, UserID: u.ID, Name: name, Color: color, SortOrder: &order, Hidden: hidden}); err != nil {
			return Collection{}, err
		}
		return s.Collection(ctx, u, id)
	}
	if _, err := s.q.UpdateCollection(ctx, store.UpdateCollectionParams{ID: id, Name: n.Name, Description: n.Description, Color: n.Color,
		SortOrder: n.Order, Timezone: n.TimeZone, Components: orEmpty(n.Components), SourceUrl: n.SourceURL, RefreshSeconds: n.Refresh}); err != nil {
		return Collection{}, err
	}
	if hidden != c.Hidden {
		if err := s.q.UpsertPrefs(ctx, store.UpsertPrefsParams{CollectionID: id, UserID: u.ID, Hidden: hidden}); err != nil {
			return Collection{}, err
		}
	}
	out, err := s.Collection(ctx, u, id)
	if err == nil {
		s.collectionEvent(ctx, out, "pim.collection")
	}
	return out, err
}

// DeleteCollection deletes a collection the user owns, with everything in
// it; a sharee "deleting" one shared with them directly leaves it. The
// last calendar with events and the last address book stay. Bookings and
// meetings to come are cancelled and the people told, as when the owner
// deletes each one's event (cancelled.go).
func (s *Service) DeleteCollection(ctx context.Context, u User, id int64) error {
	c, err := s.Collection(ctx, u, id)
	if err != nil {
		return err
	}
	if c.Access != AccessOwner {
		return s.q.DeleteUserPimShare(ctx, store.DeleteUserPimShareParams{CollectionID: id, WithUserID: &u.ID})
	}
	owner, err := s.UserByID(ctx, c.OwnerID)
	if err != nil {
		return err
	}
	users, _ := s.q.UsersWithAccess(ctx, id)
	var cancelled []Change
	if err := s.tx(ctx, func(q *store.Queries) error {
		cancelled, err = s.deleteOwn(ctx, q, u, owner, c)
		return err
	}); err != nil {
		return err
	}
	// It is deleted: closing the tab must not leave people untold.
	ctx = context.WithoutCancel(ctx)
	s.publish(ctx, users, "pim.collection", map[string]any{"id": id, "deleted": true})
	for _, ch := range cancelled {
		for _, h := range s.hooks {
			h.Changed(ctx, ch)
		}
	}
	return nil
}

// deleteOwn deletes a collection in q's transaction and returns what the
// hooks hear once it is committed: each booking and meeting to come it held,
// as if its event had been deleted. owner is u with their mailbox's address.
func (s *Service) deleteOwn(ctx context.Context, q *store.Queries, u, owner User, c Collection) ([]Change, error) {
	// Before the calendar's own lock, as a move and a booking take them.
	// Nobody books, moves or cancels in it until it is gone.
	owners, err := q.ApptCalendarOwners(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	for _, o := range owners {
		if err := q.ApptLockOwner(ctx, o); err != nil {
			return nil, err
		}
	}
	own, err := q.LockOwnCollections(ctx, store.LockOwnCollectionsParams{OwnerID: u.ID, Kind: c.Kind})
	if err != nil {
		return nil, err
	}
	if !slices.Contains(own, c.ID) {
		return nil, ErrNotFound // deleted meanwhile
	}
	// The last calendar with events and the last address book stay; a
	// list of tasks only (the Inbox, a Reminders list) may always go.
	var n int64
	switch {
	case c.Kind == KindAddressBook:
		n, err = q.CountOwnCollections(ctx, store.CountOwnCollectionsParams{OwnerID: u.ID, Kind: c.Kind})
	case c.Kind == KindCalendar && c.Has(CompEvent):
		n, err = q.CountOwnEventCalendars(ctx, u.ID)
	default:
		n = 2
	}
	if err != nil {
		return nil, err
	}
	if n <= 1 {
		return nil, ErrLastOne
	}
	var out []Change
	gone := func(o Object) {
		out = append(out, Change{Actor: u, Collection: c, Old: &o, CollectionGone: true})
	}
	if c.Kind == KindCalendar {
		bookings, err := s.bookingsOf(ctx, q, c)
		if err != nil {
			return nil, err
		}
		for _, o := range bookings {
			gone(o)
		}
		if err := s.meetingsOf(ctx, q, owner, c, func(o Object, _ bool) { gone(o) }); err != nil {
			return nil, err
		}
	}
	return out, q.DeleteCollection(ctx, c.ID)
}

// CollectionShare is a collection's share as its owner sees it.
type CollectionShare struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"` // user, group, team
	WithID   int64  `json:"withId"`
	WithName string `json:"withName"`
	Display  string `json:"displayName"`
	Writable bool   `json:"writable"`
}

// Shares lists a collection's shares (owner only).
func (s *Service) Shares(ctx context.Context, u User, id int64) ([]CollectionShare, error) {
	c, err := s.Collection(ctx, u, id)
	if err != nil {
		return nil, err
	}
	if c.Access != AccessOwner {
		return nil, ErrForbidden
	}
	rows, err := s.q.PimSharesOf(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]CollectionShare, 0, len(rows))
	for _, r := range rows {
		sh := CollectionShare{ID: r.ID, Type: r.ShareType, WithName: r.WithName, Display: r.WithDisplay, Writable: r.Writable}
		switch {
		case r.WithUserID != nil:
			sh.WithID = *r.WithUserID
		case r.WithGroupID != nil:
			sh.WithID = *r.WithGroupID
		case r.WithTeamID != nil:
			sh.WithID = *r.WithTeamID
		}
		out = append(out, sh)
	}
	return out, nil
}

// ShareWith shares a collection (owner only) or changes an existing
// share's access. Subscriptions are shared read-only.
func (s *Service) ShareWith(ctx context.Context, u User, id int64, typ string, withID int64, writable bool) (CollectionShare, error) {
	c, err := s.Collection(ctx, u, id)
	if err != nil {
		return CollectionShare{}, err
	}
	if c.Access != AccessOwner {
		return CollectionShare{}, ErrForbidden
	}
	if c.Kind == KindSubscription {
		writable = false
	}
	p := store.CreatePimShareParams{CollectionID: id, ShareType: typ, Writable: writable}
	switch typ {
	case "user":
		if withID == u.ID {
			return CollectionShare{}, fault.Invalid("share_self", "You cannot share with yourself")
		}
		p.WithUserID = &withID
	case "group":
		p.WithGroupID = &withID
	case "team":
		// Only a team one belongs to, as in Files (or one the collection is
		// shared with already).
		member, err := s.q.IsTeamMember(ctx, store.IsTeamMemberParams{TeamID: withID, UserID: u.ID})
		if err != nil {
			return CollectionShare{}, err
		}
		if !member {
			have, err := s.Shares(ctx, u, id)
			if err != nil {
				return CollectionShare{}, err
			}
			if !slices.ContainsFunc(have, func(sh CollectionShare) bool { return sh.Type == typ && sh.WithID == withID }) {
				return CollectionShare{}, fault.Invalid("share_with", "No such person, group or team")
			}
		}
		p.WithTeamID = &withID
	default:
		return CollectionShare{}, fault.Invalid("share_type", "Share with a person, a group or a team")
	}
	r, err := s.q.CreatePimShare(ctx, p)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23503" {
		return CollectionShare{}, fault.Invalid("share_with", "No such person, group or team")
	}
	if err != nil {
		return CollectionShare{}, err
	}
	users, _ := s.q.UsersWithAccess(ctx, id)
	s.publish(ctx, users, "pim.collection", map[string]any{"id": id})
	all, err := s.Shares(ctx, u, id)
	if err != nil {
		return CollectionShare{}, err
	}
	for _, sh := range all {
		if sh.ID == r.ID {
			return sh, nil
		}
	}
	return CollectionShare{ID: r.ID, Type: typ, WithID: withID, Writable: writable}, nil
}

// Unshare removes a share (owner only).
func (s *Service) Unshare(ctx context.Context, u User, id, shareID int64) error {
	c, err := s.Collection(ctx, u, id)
	if err != nil {
		return err
	}
	if c.Access != AccessOwner {
		return ErrForbidden
	}
	users, _ := s.q.UsersWithAccess(ctx, id)
	if err := s.q.DeletePimShare(ctx, store.DeletePimShareParams{ID: shareID, CollectionID: id}); err != nil {
		return err
	}
	s.publish(ctx, users, "pim.collection", map[string]any{"id": id})
	return nil
}

// Publish gives a calendar a public read-only address (on) or takes it
// away (off), returning the token.
func (s *Service) Publish(ctx context.Context, u User, id int64, on bool) (string, error) {
	c, err := s.Collection(ctx, u, id)
	if err != nil {
		return "", err
	}
	if c.Access != AccessOwner || c.Kind == KindAddressBook {
		return "", ErrForbidden
	}
	if !on {
		return "", s.q.SetPublishToken(ctx, store.SetPublishTokenParams{ID: id, Token: nil})
	}
	if c.Published {
		return c.PublishTok, nil
	}
	tok := randomToken(24)
	return tok, s.q.SetPublishToken(ctx, store.SetPublishTokenParams{ID: id, Token: &tok})
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.TrimRight(base64.RawURLEncoding.EncodeToString(b), "=")
}

// taken is CreateCollection's answer for an address already in use.
func taken(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// collectionEvent tells everyone who sees a collection that it changed.
func (s *Service) collectionEvent(ctx context.Context, c Collection, typ string) {
	users, err := s.q.UsersWithAccess(ctx, c.ID)
	if err != nil {
		return
	}
	s.publish(ctx, users, typ, map[string]any{"id": c.ID, "syncToken": c.SyncToken})
}

func (s *Service) publish(ctx context.Context, users []int64, typ string, data any) {
	if s.events == nil || len(users) == 0 {
		return
	}
	if err := s.events.Publish(ctx, users, nil, typ, data); err != nil {
		s.log.Warn("pim: live update failed", "err", err)
	}
}
