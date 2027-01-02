package pim

// Asking for what falls in a time range (the calendar views, CalDAV
// calendar-query, free/busy) and searching by words.

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
)

// Found is a resource with its occurrences in the range asked for.
type Found struct {
	Object      Object
	Occurrences []Occurrence
}

// InRange lists the resources of a component ("" for any) with at least
// one occurrence overlapping [from, to), each with those occurrences.
func (s *Service) InRange(ctx context.Context, u User, coll Collection, component string, from, to time.Time) ([]Found, error) {
	if coll.Access < AccessRead {
		return nil, ErrNotFound
	}
	var comp *string
	if component != "" {
		comp = &component
	}
	rows, err := s.q.ObjectsInRange(ctx, store.ObjectsInRangeParams{CollectionID: coll.ID, Component: comp, RangeStart: &from, RangeEnd: &to})
	if err != nil {
		return nil, err
	}
	out := []Found{}
	for _, r := range rows {
		o := objectOf(r)
		occ, err := OccurrencesOf(o.Data, coll.zone(), from, to)
		if err != nil || len(occ) == 0 {
			continue
		}
		out = append(out, Found{Object: o, Occurrences: occ})
	}
	return out, nil
}

// OccurrencesOf expands a stored calendar text over [from, to).
func OccurrencesOf(data string, zone *time.Location, from, to time.Time) ([]Occurrence, error) {
	cal, err := ParseICS([]byte(data))
	if err != nil {
		return nil, err
	}
	o, err := readObject(cal, zone)
	if err != nil {
		return nil, err
	}
	return o.Occurrences(from, to, 0), nil
}

// OverridesIn are the changed occurrences of cal, its own components,
// that matter in [from, to) (RFC 4791 9.6.6): the ones that take place in
// it, and the ones whose original time is in it (moved away from there,
// or cancelled).
func OverridesIn(cal *ical.Calendar, zone *time.Location, from, to time.Time) (map[*ical.Component]bool, error) {
	o, err := readObject(cal, zone)
	if err != nil {
		return nil, err
	}
	in := map[*ical.Component]bool{}
	for _, oc := range o.Occurrences(from, to, 0) {
		in[oc.Component] = true
	}
	var length time.Duration
	if o.master != nil {
		if s, e, ok, err := o.z.span(o.master); err == nil && ok {
			length = e.Time.Sub(s.Time)
		}
	}
	for _, c := range o.overrides {
		if at, ok := o.slot(c); ok && at.Time.Before(to) && (!at.Time.Before(from) || at.Time.Add(length).After(from)) {
			in[c] = true
		}
	}
	return in, nil
}

// Busy is one busy period for free/busy.
type Busy struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Type as FBTYPE: BUSY, BUSY-TENTATIVE, BUSY-UNAVAILABLE.
	Type string `json:"type"`
}

// FreeBusy is when a person is busy in [from, to): every event in their
// own calendars that is not transparent, not cancelled and not declined,
// merged (RFC 4791 7.10, RFC 6638 free-busy for scheduling). Nothing of
// the events themselves is told.
func (s *Service) FreeBusy(ctx context.Context, owner User, from, to time.Time) ([]Busy, error) {
	own, err := s.q.OwnCollections(ctx, owner.ID)
	if err != nil {
		return nil, err
	}
	zone, err := s.zoneOf(ctx, owner)
	if err != nil {
		return nil, err
	}
	var colls []Collection
	for _, r := range own {
		if r.Kind == KindCalendar {
			colls = append(colls, s.view(r, owner.Username, AccessOwner, zone))
		}
	}
	return s.busyIn(ctx, owner, colls, from, to, "")
}

// FreeBusyIn is FreeBusy over the calendars given (any the person may
// read; one gone or no longer readable is skipped: it holds no time of
// theirs any more), leaving out the event whose UID
// is except: a booking being moved does not stand in its own way
// (internal/appointments). The caller supplies its queries so every read
// under the booking owner's lock stays on the transaction's connection.
// Borrowing another one can deadlock when all other connections are
// waiting for the same lock.
func (s *Service) FreeBusyIn(ctx context.Context, q *store.Queries, owner User, ids []int64, from, to time.Time, except string) ([]Busy, error) {
	// Scope both Collection's access checks and InRange's event reads
	// to this call. Other users of the shared service keep their pool.
	reader := *s
	reader.q = q
	colls := make([]Collection, 0, len(ids))
	for _, id := range ids {
		c, err := reader.Collection(ctx, owner, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if c.Kind == KindAddressBook {
			continue
		}
		colls = append(colls, c)
	}
	return reader.busyIn(ctx, owner, colls, from, to, except)
}

// busyIn gathers and merges the busy periods of the collections.
func (s *Service) busyIn(ctx context.Context, owner User, colls []Collection, from, to time.Time, except string) ([]Busy, error) {
	// They may be invited under their mailbox's address.
	owner = s.Addressed(ctx, owner)
	var busy []Busy
	for _, c := range colls {
		found, err := s.InRange(ctx, owner, c, CompEvent, from, to)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			if except != "" && f.Object.UID == except {
				continue
			}
			for _, oc := range f.Occurrences {
				typ := busyType(oc.Component, owner)
				if typ == "" || oc.Start.IsZero() {
					continue
				}
				s, e := oc.Start, oc.End
				if s.Before(from) {
					s = from
				}
				if e.After(to) {
					e = to
				}
				if !e.After(s) {
					continue
				}
				busy = append(busy, Busy{Start: s.UTC(), End: e.UTC(), Type: typ})
			}
		}
	}
	return mergeBusy(busy), nil
}

// busyType reads how an event counts for free/busy ("" for not at all).
func busyType(c *ical.Component, me User) string {
	if p := c.Props.Get(ical.PropTransparency); p != nil && strings.EqualFold(p.Value, "TRANSPARENT") {
		return ""
	}
	status := ""
	if p := c.Props.Get(ical.PropStatus); p != nil {
		status = strings.ToUpper(p.Value)
	}
	if status == "CANCELLED" {
		return ""
	}
	for _, a := range c.Props[ical.PropAttendee] {
		if me.Is(mailOf(a.Value)) {
			switch strings.ToUpper(a.Params.Get(ical.ParamParticipationStatus)) {
			case "DECLINED":
				return ""
			case "TENTATIVE", "NEEDS-ACTION":
				return "BUSY-TENTATIVE"
			}
		}
	}
	if status == "TENTATIVE" {
		return "BUSY-TENTATIVE"
	}
	return "BUSY"
}

// mergeBusy joins overlapping periods of the same type.
func mergeBusy(b []Busy) []Busy {
	sort.Slice(b, func(i, j int) bool {
		if b[i].Type != b[j].Type {
			return b[i].Type < b[j].Type
		}
		return b[i].Start.Before(b[j].Start)
	})
	var out []Busy
	for _, x := range b {
		if n := len(out); n > 0 && out[n-1].Type == x.Type && !x.Start.After(out[n-1].End) {
			if x.End.After(out[n-1].End) {
				out[n-1].End = x.End
			}
			continue
		}
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	if out == nil {
		out = []Busy{}
	}
	return out
}

// Search finds resources by words in the collections given (all the
// user's of that kind when ids is empty).
func (s *Service) Search(ctx context.Context, u User, kind, component, query string, ids []int64, limit int) ([]Object, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return []Object{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	all, err := s.Collections(ctx, u, "")
	if err != nil {
		return nil, err
	}
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var use []int64
	for _, c := range all {
		if kind == KindCalendar && c.Kind == KindAddressBook || kind == KindAddressBook && c.Kind != KindAddressBook {
			continue
		}
		if len(ids) > 0 && !want[c.ID] {
			continue
		}
		use = append(use, c.ID)
	}
	if len(use) == 0 {
		return []Object{}, nil
	}
	var comp *string
	if component != "" {
		comp = &component
	}
	q := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
	rows, err := s.q.SearchObjects(ctx, store.SearchObjectsParams{CollectionIds: use, Component: comp, Query: q, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]Object, len(rows))
	for i, r := range rows {
		out[i] = objectOf(r)
	}
	return out, nil
}
