package pim

import (
	"context"
	"strings"
	"time"
)

// What the content index needs from this store (internal/index/pimsrc):
// who reads which collections, as one statement a search can afford, and
// stored resources read into the models the screens show. The rules stay
// here; the index only asks.

// Readable is a calendar or address book a person reads, with its name
// as they see it (their own name for a shared one).
type Readable struct {
	ID      int64
	Kind    string
	OwnerID int64
	Name    string
	// Zone is the zone the person's days are counted in: their own, else
	// the collection's, else UTC.
	Zone *time.Location
}

// Readable lists the calendars and address books a person reads: their
// own and those shared with them directly, through a group or through a
// team. Subscriptions are left out (they are someone else's published
// calendar, not the person's content). The same rule as Collections, in
// one statement and without making anyone's first calendar: it is asked
// on every search.
func (s *Service) Readable(ctx context.Context, userID int64) ([]Readable, error) {
	rows, err := s.q.ReadableCollections(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Readable, len(rows))
	for i, r := range rows {
		out[i] = Readable{ID: r.ID, Kind: r.Kind, OwnerID: r.OwnerID, Name: r.Name, Zone: time.UTC}
		for _, z := range []string{r.UserZone, r.Timezone} {
			if l := LoadZone(z); l != nil {
				out[i].Zone = l
				break
			}
		}
	}
	return out, nil
}

// Brief is what a search hit shows of a stored resource, read without
// its text.
type Brief struct {
	ID           int64
	CollectionID int64
	URI          string
	Component    string
	Title        string
	// Start is when an event starts (nil for anything else, or an event
	// without a start). Not the stored first_start: that is widened by
	// 14 hours either way for range queries (object.bounds).
	Start    *Start
	Modified time.Time
	// Private: an event its owner marked private or confidential; others
	// who read the calendar see only that the time is taken.
	Private bool
}

// Briefs reads resources by id, as the server: the caller decides who
// may see each from its collection (Readable) and Private.
func (s *Service) Briefs(ctx context.Context, ids []int64) ([]Brief, error) {
	rows, err := s.q.ObjectBriefs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Brief, len(rows))
	for i, r := range rows {
		out[i] = Brief{ID: r.ID, CollectionID: r.CollectionID, URI: r.Uri, Component: r.Component, Title: r.Title,
			Modified: r.ModifiedAt, Private: r.Private}
		if st, ok := startOfLine(r.Dtstart); ok {
			out[i].Start = &st
		} else if r.Component == CompEvent && r.FirstStart != nil {
			// A start line the statement could not take whole (folded):
			// the stored bound, unwidened.
			out[i].Start = &Start{At: r.FirstStart.Add(14 * time.Hour)}
		}
	}
	return out, nil
}

// Start is when an event starts: an instant, or for a floating or
// all-day start the wall time read as UTC with Local set (the same
// wall time, and day, wherever one is).
type Start struct {
	At    time.Time
	Local bool
}

// Day is the start's day for a person in zone z, as "2006-01-02".
func (s Start) Day(z *time.Location) string {
	if s.Local || z == nil {
		return s.At.UTC().Format("2006-01-02")
	}
	return s.At.In(z).Format("2006-01-02")
}

// StartOf is when an event, as the screens read it (ReadEvent), starts.
func StartOf(e Event) (Start, bool) {
	if e.AllDay {
		t, err := time.Parse("2006-01-02", e.Start)
		return Start{At: t, Local: true}, err == nil
	}
	return wallStart(e.Start, "2006-01-02T15:04:05", e.TimeZone)
}

// wallStart reads a wall time in a zone: "UTC", an IANA name (or one
// LoadZone knows), else floating.
func wallStart(v, layout, zone string) (Start, bool) {
	if zone == "UTC" {
		t, err := time.Parse(layout, v)
		return Start{At: t}, err == nil
	}
	if l := LoadZone(zone); l != nil {
		t, err := time.ParseInLocation(layout, v, l)
		return Start{At: t}, err == nil
	}
	t, err := time.Parse(layout, v)
	return Start{At: t, Local: true}, err == nil
}

// startOfLine reads an event's DTSTART line as stored
// ("DTSTART;TZID=Europe/London:20261208T100000", "DTSTART;VALUE=DATE:
// 20261208", "DTSTART:20261208T100000Z", or floating without either).
func startOfLine(line string) (Start, bool) {
	line = strings.TrimRight(line, "\r\n")
	i := strings.LastIndexByte(line, ':')
	if !strings.HasPrefix(line, "DTSTART") || i < 0 {
		return Start{}, false
	}
	params, v := line[len("DTSTART"):i], line[i+1:]
	if len(v) == 8 {
		t, err := time.Parse("20060102", v)
		return Start{At: t, Local: true}, err == nil
	}
	if strings.HasSuffix(v, "Z") {
		return wallStart(strings.TrimSuffix(v, "Z"), "20060102T150405", "UTC")
	}
	zone := ""
	for _, p := range strings.Split(params, ";") {
		if k, val, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, "TZID") {
			zone = val
		}
	}
	return wallStart(v, "20060102T150405", zone)
}

// IndexedCollection is a calendar or address book with its change number
// (its sync token, which every change of its resources raises).
type IndexedCollection struct {
	ID        int64
	SyncToken int64
}

// IndexedCollections lists every calendar and address book there is,
// subscriptions left out: the index's first pass and its reconcile.
func (s *Service) IndexedCollections(ctx context.Context) ([]IndexedCollection, error) {
	rows, err := s.q.IndexedCollections(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]IndexedCollection, len(rows))
	for i, r := range rows {
		out[i] = IndexedCollection{ID: r.ID, SyncToken: r.SyncToken}
	}
	return out, nil
}

// ReadTask reads a stored task as the Tasks screen shows it, times in
// the list's zone.
func ReadTask(o Object, list Collection) (Task, error) {
	if o.Component != CompTodo {
		return Task{}, ErrNotFound
	}
	t, ok := taskOf(o, list.ID, list.zone())
	if !ok {
		return Task{}, &Invalid{Reason: "not a task"}
	}
	return t, nil
}

// ReadContact reads a stored card as the Contacts screen shows it; a
// card with no formatted name gets the name the list shows for it.
func ReadContact(o Object) (Contact, error) {
	if o.Component != CompCard {
		return Contact{}, ErrNotFound
	}
	cards, err := parseVRaw([]byte(o.Data))
	if err != nil || len(cards) == 0 {
		return Contact{}, &Invalid{Reason: "not a card"}
	}
	m := contactOf(cards[0])
	m.Book, m.URI, m.ETag = o.CollectionID, o.URI, o.ETag
	if m.FN == "" {
		m.FN = displayName(m)
	}
	return m, nil
}
