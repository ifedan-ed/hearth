package pim

// The web calendar's operations on events: occurrences for a view, and
// reading, saving, deleting and answering one event, plus .ics import and
// export. All writes go through PutObject and DeleteObject, so the checks,
// sync tokens, hooks (invitations, reminders) and live updates are the
// same as for a DAV client.

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// maxViewRange bounds one occurrences request (a month view with its
// spill-over days is about 6 weeks; a year's agenda is the most).
const maxViewRange = 400 * 24 * time.Hour

// Views lists every event occurrence in [from, to) in the collections
// given, sorted by start. me is used to find one's own answer.
func (s *Service) Views(ctx context.Context, u User, colls []Collection, from, to time.Time) ([]View, error) {
	if !to.After(from) || to.Sub(from) > maxViewRange {
		return nil, fault.Invalid("range", "Ask for at most a year at a time")
	}
	// Their own answer may be under their mailbox's address.
	u = s.Addressed(ctx, u)
	out := []View{}
	for _, c := range colls {
		if c.Kind == KindAddressBook || !c.Has(CompEvent) {
			continue
		}
		found, err := s.InRange(ctx, u, c, CompEvent, from, to)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			private := Hidden(c, f.Object)
			for _, oc := range f.Occurrences {
				out = append(out, viewOf(c, f.Object, oc, u, private))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].End.After(out[j].End)
	})
	return out, nil
}

// viewOf is one occurrence for a view. private: it is not for the reader
// (Hidden), who sees only that the time is taken.
func viewOf(c Collection, o Object, oc Occurrence, me User, private bool) View {
	comp := oc.Component
	v := View{CalendarID: c.ID, URI: o.URI, ETag: o.ETag, Recurring: oc.Recurring, Title: text(comp, ical.PropSummary),
		Location: text(comp, ical.PropLocation), AllDay: oc.AllDay, Start: oc.Start.UTC(), End: oc.End.UTC(),
		Status: strings.ToUpper(text(comp, ical.PropStatus)), Color: text(comp, ical.PropColor),
		Busy: !strings.EqualFold(text(comp, ical.PropTransparency), "TRANSPARENT")}
	if v.Title == "" {
		v.Title = "Untitled event"
	}
	if oc.Recurring {
		v.RecurrenceID = formatRID(oc.RecurrenceID, oc.DaySlot)
	}
	if oc.AllDay {
		v.Day, v.EndDay = dateText(oc.Start, time.DateOnly), dateText(oc.End, time.DateOnly)
	} else if p := comp.Props.Get(ical.PropDateTimeStart); p != nil {
		v.TimeZone = p.Params.Get(ical.PropTimezoneID)
	}
	if private {
		// Nor who organizes it or how anybody answered.
		v.Title, v.Location, v.Color, v.Private = "Busy", "", "", true
		return v
	}
	if org := comp.Props.Get(ical.PropOrganizer); org != nil {
		v.Organizer = mailOf(org.Value)
		v.IOrganize = me.Is(v.Organizer)
	}
	for _, a := range comp.Props[ical.PropAttendee] {
		v.Invited = true
		if me.Is(mailOf(a.Value)) {
			v.MyPartStat = strings.ToUpper(a.Params.Get(ical.ParamParticipationStatus))
			if v.MyPartStat == "" {
				v.MyPartStat = "NEEDS-ACTION"
			}
		}
	}
	return v
}

// GetEvent reads one event (or one occurrence of it).
func (s *Service) GetEvent(ctx context.Context, u User, coll Collection, uri, rid string) (Event, error) {
	o, err := s.Object(ctx, u, coll, uri)
	if err != nil {
		return Event{}, err
	}
	e, err := ReadEvent(o, coll, rid)
	if err != nil {
		return Event{}, err
	}
	if _, class := hidden(coll, o); class != "" {
		return Event{CalendarID: coll.ID, URI: uri, ETag: o.ETag, UID: e.UID, Title: "Busy", Start: e.Start, End: e.End,
			AllDay: e.AllDay, TimeZone: e.TimeZone, RecurrenceID: e.RecurrenceID, Class: class}, nil
	}
	title, err := s.bookingTitle(ctx, coll, o)
	if err != nil {
		return Event{}, err
	}
	e.Booking = title != ""
	return e, nil
}

var eventURISafe = regexp.MustCompile(`[^A-Za-z0-9._@-]`)

// CreateEvent stores a new event. Its address is made here; its UID too,
// unless the event brings one (an event added from a booking's markup in
// mail keeps the booking's identifier, so the mail screen finds it again).
func (s *Service) CreateEvent(ctx context.Context, u User, coll Collection, e Event) (Event, error) {
	return s.CreateEventWith(ctx, u, coll, e, nil)
}

// CreateEventWith runs claim with the event's UID in the same transaction
// as its insertion. A failed claim (e.g. another request scheduled a poll)
// stores no event and sends no invitations. Use only q inside claim.
func (s *Service) CreateEventWith(ctx context.Context, u User, coll Collection, e Event, claim func(q *store.Queries, uid string) error) (Event, error) {
	if !coll.Has(CompEvent) {
		return Event{}, ErrWrongKind
	}
	// An event with guests is organized as their mailbox (applyAttendees).
	u = s.Addressed(ctx, u)
	cal := ical.NewCalendar()
	setRaw(cal.Component, ical.PropProductID, "-//Hearth//Calendar//EN")
	setRaw(cal.Component, ical.PropVersion, "2.0")
	c := ical.NewComponent(ical.CompEvent)
	uri := newUID()
	uid := strings.TrimSpace(e.UID)
	if uid == "" || len(uid) > 255 {
		uid = uri
	}
	setRaw(c, ical.PropUID, uid)
	cal.Children = append(cal.Children, c)
	if _, err := e.apply(c, cal, s.floating(u, coll), u, true); err != nil {
		return Event{}, err
	}
	if o, err := readObject(cal, coll.zone()); err == nil && o.once {
		return Event{}, errUnfollowed
	}
	data, err := EncodeICS(cal)
	if err != nil {
		return Event{}, err
	}
	o, _, err := s.putObject(ctx, u, coll, uri+".ics", data, Put{IfNoneMatch: true, Origin: "web", IssuedMeeting: e.issuedMeeting}, claim)
	if err != nil {
		return Event{}, err
	}
	return ReadEvent(o, coll, "")
}

// floating is the zone floating times are read in: the calendar's, else
// the person's.
func (s *Service) floating(u User, c Collection) *time.Location {
	if l := LoadZone(c.TimeZone); l != nil {
		return l
	}
	if u.Zone != nil {
		return u.Zone
	}
	return time.UTC
}

// load reads a stored event for changing, checking the etag the client saw.
// What someone is not shown (Hidden) they do not change either.
func (s *Service) load(ctx context.Context, u User, coll Collection, uri, etag string) (Object, *object, error) {
	o, err := s.Object(ctx, u, coll, uri)
	if err != nil {
		return Object{}, nil, err
	}
	if etag != "" && strings.Trim(etag, `"`) != o.ETag {
		return Object{}, nil, ErrPrecondition
	}
	if o.Component != CompEvent {
		return Object{}, nil, ErrNotEvent
	}
	if Hidden(coll, o) {
		return Object{}, nil, ErrForbidden
	}
	cal, err := ParseICS([]byte(o.Data))
	if err != nil {
		return Object{}, nil, err
	}
	obj, err := readObject(cal, coll.zone())
	if err != nil {
		return Object{}, nil, err
	}
	obj.dropUnfollowed()
	return o, obj, nil
}

func (s *Service) store(ctx context.Context, u User, coll Collection, uri, etag string, cal *ical.Calendar, issued *string) (Object, error) {
	normalize(cal)
	data, err := EncodeICS(cal)
	if err != nil {
		return Object{}, &Invalid{Reason: err.Error()}
	}
	o, _, err := s.PutObject(ctx, u, coll, uri, data, Put{IfMatch: etag, Origin: "web", IssuedMeeting: issued})
	return o, err
}

// UpdateEvent saves a changed event. For a recurring one, scope says
// what changes: the whole series, one occurrence (rid), or that one and
// the following ones (a new series from there).
func (s *Service) UpdateEvent(ctx context.Context, u User, coll Collection, uri, etag, scope, rid string, e Event) (Event, error) {
	u = s.Addressed(ctx, u)
	o, obj, err := s.load(ctx, u, coll, uri, etag)
	if err != nil {
		return Event{}, err
	}
	fl := s.floating(u, coll)
	recurring := obj.master != nil && (obj.master.Props.Get(ical.PropRecurrenceRule) != nil || obj.master.Props.Get(ical.PropRecurrenceDates) != nil)
	var at time.Time
	if rid != "" {
		if at, err = parseRID(rid, obj.z); err != nil {
			return Event{}, fault.Invalid("recurrence_id", "Not an occurrence")
		}
	}
	if rid != "" && (obj.master == nil || !recurring && obj.override(at) != nil) {
		// Single occurrences without their series: each is its own event.
		scope = ScopeThis
	} else if !recurring || rid == "" {
		scope = ScopeAll
	} else {
		if scope == ScopeFollowing {
			first, _, _, _ := obj.z.span(obj.master)
			if at.Equal(first.Time) {
				// From the first is the whole series. Keep the occurrence
				// ID: even the first occurrence can have an override.
				scope = ScopeAll
			}
		}
	}
	switch scope {
	case ScopeAll:
		var slot *time.Time
		if recurring && rid != "" {
			slot = &at
		}
		if err := obj.editSeries(e, slot, fl, u); err != nil {
			return Event{}, err
		}
		saved, err := s.store(ctx, u, coll, uri, o.ETag, obj.cal, e.issuedMeeting)
		if err != nil {
			return Event{}, err
		}
		return ReadEvent(saved, coll, "")
	case ScopeThis:
		c := obj.override(at)
		if c == nil {
			if !obj.has(at) {
				return Event{}, errNoOccurrence
			}
			c = obj.newOverride(at)
		}
		if _, err := e.apply(c, obj.cal, fl, u, false); err != nil {
			return Event{}, err
		}
		saved, err := s.store(ctx, u, coll, uri, o.ETag, obj.cal, e.issuedMeeting)
		if err != nil {
			return Event{}, err
		}
		return ReadEvent(saved, coll, rid)
	case ScopeFollowing:
		origRule := firstRule(obj.master)
		next, err := obj.splitAt(at, true)
		if err != nil {
			return Event{}, err
		}
		if e.RRule == origRule {
			e.RRule = firstRule(next.master)
		}
		if err := next.editSeries(e, &at, fl, u); err != nil {
			return Event{}, err
		}
		if obj.sharesMeeting(next) {
			return Event{}, ErrMeetingSplit
		}
		// Encode both halves before asking the store to commit them
		// together. Neither invitations nor sync changes can escape a
		// failed second write.
		normalize(obj.cal)
		normalize(next.cal)
		before, err := EncodeICS(obj.cal)
		if err != nil {
			return Event{}, &Invalid{Reason: err.Error()}
		}
		after, err := EncodeICS(next.cal)
		if err != nil {
			return Event{}, &Invalid{Reason: err.Error()}
		}
		created, err := s.putSplit(ctx, u, coll, o, before, next.uid+".ics", after, e.issuedMeeting)
		if err != nil {
			return Event{}, err
		}
		return ReadEvent(created, coll, "")
	}
	return Event{}, fault.Invalid("scope", "Change all, this, or this and following")
}

// editSeries edits a whole series or the new half of a split using the
// occurrence displayed by the editor. A nil slot means the master itself.
func (o *object) editSeries(e Event, slot *time.Time, fl *time.Location, u User) error {
	c := o.master
	if c == nil {
		c = o.overrides[0]
	}
	previousRule := firstRule(c)
	sameRule := o.master != nil && previousRule != "" && previousRule == e.RRule
	// Moving the start moves every slot, whether or not the rule changes in
	// the same save: what is skipped or changed moves along.
	realign := o.master != nil && previousRule != "" && e.RRule != "" && (len(o.overrides) > 0 || c.Props.Get(ical.PropExceptionDates) != nil)
	before, _ := o.z.at(c.Props.Get(ical.PropDateTimeStart))
	var override *ical.Component
	occurrence := e
	if slot != nil {
		// The client edited an occurrence's times while asking for
		// the whole series: move the series by the same amount.
		override = o.override(*slot)
		if err := o.rebaseOnto(&e, *slot, override); err != nil {
			return err
		}
	}
	if _, err := e.apply(c, o.cal, fl, u, c == o.master); err != nil {
		return err
	}
	if sameRule {
		after, err := o.z.at(c.Props.Get(ical.PropDateTimeStart))
		if err != nil {
			return err
		}
		c.Props.Get(ical.PropRecurrenceRule).Value = moveRule(previousRule, before.Time, after.Time)
	}
	if realign {
		if err := o.moveExceptionKeys(before); err != nil {
			return err
		}
	}
	if o.master != nil && previousRule != "" && e.RRule == "" {
		o.stopRepeating()
	} else if override != nil {
		// This detached component still supplies the occurrence the
		// user opened. Keep its edited fields visible there too.
		if _, err := occurrence.apply(override, o.cal, fl, u, false); err != nil {
			return err
		}
	}
	if o.master != nil {
		var no unwalkable
		if _, err := o.rule(); errors.As(err, &no) {
			return errUnfollowed
		}
	}
	return nil
}

// firstRule is a component's rule ("" for none).
func firstRule(c *ical.Component) string {
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil {
		return p.Value
	}
	return ""
}

// rebaseOnto turns an occurrence's edited times into the series' times:
// the series moves by as much as the occurrence was moved.
func (o *object) rebaseOnto(e *Event, at time.Time, override *ical.Component) error {
	ms, me, ok, _ := o.z.span(o.master)
	if !ok {
		return nil
	}
	fl := o.z.floating
	ns, err := parseMoment(e.Start, e.AllDay, e.TimeZone, fl)
	if err != nil {
		return fault.Invalid("start", "Give a start like 2026-12-01T09:00")
	}
	endZone := e.TimeZone
	if e.EndTimeZone != "" {
		endZone = e.EndTimeZone
	}
	ne, err := parseMoment(e.End, e.AllDay, endZone, fl)
	if err != nil {
		return fault.Invalid("end", "Give an end like 2026-12-01T10:00")
	}
	length := ne.t.Sub(ns.t)
	at = at.In(ms.Time.Location())
	target := ns.t.Location()
	if override != nil {
		shown, master := eventOf(override, o.z), eventOf(o.master, o.z)
		e.seriesDetails(shown, master)
		// The original recurrence ID is the slot this exception replaced,
		// not the start the person saw. A move already made for this one
		// occurrence is never an instruction to move the series again.
		os, oe, _, _ := o.z.span(override)
		if ns.t.Equal(os.Time) && ne.t.Equal(oe.Time) && e.AllDay == shown.AllDay && e.TimeZone == shown.TimeZone {
			e.Start, e.End, e.AllDay = master.Start, master.End, master.AllDay
			e.TimeZone, e.EndTimeZone = master.TimeZone, master.EndTimeZone
			return nil
		}
		at = os.Time
		if e.TimeZone == shown.TimeZone && e.AllDay == master.AllDay {
			e.TimeZone = master.TimeZone
			target = ms.Time.Location()
			if e.EndTimeZone == shown.EndTimeZone {
				e.EndTimeZone = master.EndTimeZone
			}
		}
		if length == oe.Time.Sub(os.Time) && e.AllDay == ms.AllDay {
			length = me.Time.Sub(ms.Time)
		}
	}
	if e.AllDay != ms.AllDay {
		// Switching between all-day and timed: keep the first day.
		day := ms.Time
		if e.AllDay {
			e.Start = day.Format("2006-01-02")
			e.End = day.AddDate(0, 0, int(ne.t.Sub(ns.t).Hours()/24+0.5)).Format("2006-01-02")
			return nil
		}
	}
	shift := wallClock(ns.t).Sub(wallClock(at))
	st := moveWall(ms.Time, shift, target)
	en := st.Add(length)
	if e.AllDay {
		days := int(length.Hours()/24 + 0.5)
		e.Start, e.End = st.Format("2006-01-02"), st.AddDate(0, 0, days).Format("2006-01-02")
		return nil
	}
	e.Start, e.End = st.Format("2006-01-02T15:04:05"), en.Format("2006-01-02T15:04:05")
	if e.TimeZone == "UTC" {
		e.Start, e.End = st.UTC().Format("2006-01-02T15:04:05"), en.UTC().Format("2006-01-02T15:04:05")
	}
	if e.EndTimeZone != "" {
		if l := LoadZone(e.EndTimeZone); l != nil {
			e.End = en.In(l).Format("2006-01-02T15:04:05")
		}
	}
	return nil
}

// has says whether an instant is one of the series' occurrences.
func (o *object) has(at time.Time) bool {
	for _, x := range o.Occurrences(at.Add(-time.Second), at.Add(time.Second), 3) {
		if x.RecurrenceID.Equal(at) || x.Start.Equal(at) {
			return true
		}
	}
	return false
}

// newOverride copies the master into an override of one occurrence.
func (o *object) newOverride(at time.Time) *ical.Component {
	m := o.master
	c := copyComponent(m)
	for _, n := range []string{ical.PropRecurrenceRule, ical.PropRecurrenceDates, ical.PropExceptionDates} {
		c.Props.Del(n)
	}
	s, _, _, _ := o.z.span(m)
	rid := moment{t: at, allDay: s.AllDay}
	if !s.AllDay {
		p := m.Props.Get(ical.PropDateTimeStart)
		switch {
		case s.Floating:
			rid.t = at.In(o.z.floating)
		case p.Params.Get(ical.PropTimezoneID) != "":
			rid.zone = p.Params.Get(ical.PropTimezoneID)
			rid.t = at.In(s.Time.Location())
		default:
			rid.zone = "UTC"
		}
	}
	setMoment(c, ical.PropRecurrenceID, rid)
	o.cal.Children = append(o.cal.Children, c)
	o.overrides = append(o.overrides, c)
	return c
}

// copyComponent is a deep copy (props, params, alarms).
func copyComponent(c *ical.Component) *ical.Component {
	n := ical.NewComponent(c.Name)
	for k, ps := range c.Props {
		cp := make([]ical.Prop, len(ps))
		for i, p := range ps {
			q := p
			q.Params = ical.Params{}
			for pk, pv := range p.Params {
				q.Params[pk] = append([]string(nil), pv...)
			}
			cp[i] = q
		}
		n.Props[k] = cp
	}
	for _, ch := range c.Children {
		n.Children = append(n.Children, copyComponent(ch))
	}
	return n
}

// DeleteEvent deletes an event, or for a recurring one, one occurrence
// (an exception) or it and the following ones (the series ends before).
func (s *Service) DeleteEvent(ctx context.Context, u User, coll Collection, uri, etag, scope, rid string) error {
	o, obj, err := s.load(ctx, u, coll, uri, etag)
	if err != nil {
		return err
	}
	recurring := obj.master != nil && (obj.master.Props.Get(ical.PropRecurrenceRule) != nil || obj.master.Props.Get(ical.PropRecurrenceDates) != nil)
	if rid == "" || scope == ScopeAll || scope == "" {
		return s.DeleteObject(ctx, u, coll, uri, Put{IfMatch: o.ETag, Origin: "web"})
	}
	at, err := parseRID(rid, obj.z)
	if err != nil {
		return fault.Invalid("recurrence_id", "Not an occurrence")
	}
	if obj.master == nil {
		// Only overrides (an invitation to some occurrences): drop that one.
		kept := obj.cal.Children[:0]
		left := 0
		for _, c := range obj.cal.Children {
			if c.Props.Get(ical.PropRecurrenceID) != nil {
				if k, ok := obj.overrideKey(c); ok && k.Equal(at.UTC()) {
					continue
				}
				left++
			}
			kept = append(kept, c)
		}
		obj.cal.Children = kept
		if left == 0 {
			return s.DeleteObject(ctx, u, coll, uri, Put{IfMatch: o.ETag, Origin: "web"})
		}
		_, err := s.store(ctx, u, coll, uri, o.ETag, obj.cal, nil)
		return err
	}
	switch scope {
	case ScopeThis:
		if !obj.has(at) && obj.override(at) == nil {
			return errNoOccurrence
		}
		// Remove an override of it, then exclude it from the series.
		kept := obj.cal.Children[:0]
		for _, c := range obj.cal.Children {
			if c.Props.Get(ical.PropRecurrenceID) != nil {
				if k, ok := obj.overrideKey(c); ok && k.Equal(at.UTC()) {
					continue
				}
			}
			kept = append(kept, c)
		}
		obj.cal.Children = kept
		s0, _, _, _ := obj.z.span(obj.master)
		ex := moment{t: at, allDay: s0.AllDay}
		if p := obj.master.Props.Get(ical.PropDateTimeStart); !s0.AllDay {
			switch {
			case s0.Floating:
				ex.t = at.In(obj.z.floating)
			case p.Params.Get(ical.PropTimezoneID) != "":
				ex.zone, ex.t = p.Params.Get(ical.PropTimezoneID), at.In(s0.Time.Location())
			default:
				ex.zone = "UTC"
			}
		}
		tmp := ical.NewComponent("X")
		setMoment(tmp, ical.PropExceptionDates, ex)
		obj.master.Props.Add(tmp.Props.Get(ical.PropExceptionDates))
	case ScopeFollowing:
		if !recurring {
			return s.DeleteObject(ctx, u, coll, uri, Put{IfMatch: o.ETag, Origin: "web"})
		}
		first, _, _, _ := obj.z.span(obj.master)
		if at.Equal(first.Time) {
			return s.DeleteObject(ctx, u, coll, uri, Put{IfMatch: o.ETag, Origin: "web"})
		}
		if _, err := obj.splitAt(at, false); err != nil {
			return err
		}
	default:
		return fault.Invalid("scope", "Delete all, this, or this and following")
	}
	_, err = s.store(ctx, u, coll, uri, o.ETag, obj.cal, nil)
	return err
}

// Participation answers.
var partStats = map[string]bool{"ACCEPTED": true, "DECLINED": true, "TENTATIVE": true, "NEEDS-ACTION": true}

// ErrNotInvited: the person is not among the attendees.
var ErrNotInvited = fault.New(403, "not_invited", "You are not invited to this event")

// Respond sets one's own answer to an invitation, for the series or one
// occurrence. The scheduling hooks tell the organizer.
func (s *Service) Respond(ctx context.Context, u User, coll Collection, uri, etag, rid, partStat string) (Event, error) {
	partStat = strings.ToUpper(partStat)
	if !partStats[partStat] {
		return Event{}, fault.Invalid("partstat", "Answer ACCEPTED, DECLINED or TENTATIVE")
	}
	if u = s.Addressed(ctx, u); u.Email == "" && u.Mailbox == "" {
		return Event{}, ErrNotInvited
	}
	o, obj, err := s.load(ctx, u, coll, uri, etag)
	if err != nil {
		return Event{}, err
	}
	var targets []*ical.Component
	if rid == "" {
		if obj.master != nil {
			targets = append(targets, obj.master)
		}
		// One answer for the series answers the overrides too.
		targets = append(targets, obj.overrides...)
	} else {
		at, err := parseRID(rid, obj.z)
		if err != nil {
			return Event{}, fault.Invalid("recurrence_id", "Not an occurrence")
		}
		c := obj.override(at)
		if c == nil {
			if obj.master == nil || !obj.has(at) {
				return Event{}, errNoOccurrence
			}
			c = obj.newOverride(at)
		}
		targets = []*ical.Component{c}
	}
	found := false
	for _, c := range targets {
		ps := c.Props[ical.PropAttendee]
		for i := range ps {
			if u.Is(mailOf(ps[i].Value)) {
				ps[i].Params.Set(ical.ParamParticipationStatus, partStat)
				ps[i].Params.Del(ical.ParamRSVP)
				found = true
			}
		}
		setRaw(c, ical.PropDateTimeStamp, time.Now().UTC().Format(fmtUTC))
	}
	if !found {
		return Event{}, ErrNotInvited
	}
	saved, err := s.store(ctx, u, coll, uri, o.ETag, obj.cal, nil)
	if err != nil {
		return Event{}, err
	}
	return ReadEvent(saved, coll, rid)
}

// EventImport is what an .ics import did.
type EventImport struct {
	Created int                `json:"created"`
	Updated int                `json:"updated"`
	Skipped int                `json:"skipped"`
	Errors  []EventImportError `json:"errors"`
}

// EventImportError is one item that could not be imported.
type EventImportError struct {
	UID     string `json:"uid"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

// ImportICS adds the events of an .ics file to a calendar: one resource
// per UID (its overrides with it), with the zones it uses. An item whose
// UID is already there replaces it. Kinds the calendar does not hold are
// skipped.
func (s *Service) ImportICS(ctx context.Context, u User, coll Collection, data []byte) (EventImport, error) {
	res := EventImport{Errors: []EventImportError{}}
	if coll.Access < AccessWrite || coll.Kind == KindSubscription {
		return res, ErrForbidden
	}
	cals, err := ParseICSAll(data)
	if err != nil {
		return res, fault.Invalid("ics", err.Error())
	}
	type group struct {
		comps []*ical.Component
		zones map[string]bool
	}
	groups := map[string]*group{}
	var order []string
	tzs := map[string]*ical.Component{}
	for _, cal := range cals {
		for _, c := range cal.Children {
			switch c.Name {
			case ical.CompTimezone:
				if p := c.Props.Get(ical.PropTimezoneID); p != nil {
					tzs[p.Value] = c
				}
			case ical.CompEvent, ical.CompToDo, ical.CompJournal:
				uid := ""
				if p := c.Props.Get(ical.PropUID); p != nil {
					uid = p.Value
				}
				if uid == "" {
					// Some exports leave UIDs out; make one per component.
					uid = newUID()
					setRaw(c, ical.PropUID, uid)
				}
				g := groups[uid]
				if g == nil {
					g = &group{zones: map[string]bool{}}
					groups[uid] = g
					order = append(order, uid)
				}
				g.comps = append(g.comps, c)
				for _, ps := range c.Props {
					for _, p := range ps {
						if z := p.Params.Get(ical.PropTimezoneID); z != "" {
							g.zones[z] = true
						}
					}
				}
			}
		}
	}
	for _, uid := range order {
		g := groups[uid]
		title := text(g.comps[0], ical.PropSummary)
		if !coll.Has(g.comps[0].Name) {
			res.Skipped++
			continue
		}
		cal := ical.NewCalendar()
		setRaw(cal.Component, ical.PropProductID, "-//Hearth//Calendar//EN")
		setRaw(cal.Component, ical.PropVersion, "2.0")
		for z := range g.zones {
			if tz, ok := tzs[z]; ok {
				cal.Children = append(cal.Children, tz)
			}
		}
		cal.Children = append(cal.Children, g.comps...)
		normalize(cal)
		text, err := EncodeICS(cal)
		if err != nil {
			res.Errors = append(res.Errors, EventImportError{UID: uid, Title: title, Message: err.Error()})
			continue
		}
		uri := uid + ".ics"
		if existing, err := s.ObjectByUID(ctx, u, coll, uid); err == nil {
			if Hidden(coll, existing) {
				// What they are not shown they do not write over.
				res.Errors = append(res.Errors, EventImportError{UID: uid, Title: title, Message: ErrForbidden.Message})
				continue
			}
			uri = existing.URI
		} else if len(uri) > 200 || eventURISafe.MatchString(uid) {
			uri = newUID() + ".ics"
		}
		_, created, err := s.PutObject(ctx, u, coll, uri, text, Put{Origin: OriginImport})
		if err != nil {
			msg := err.Error()
			if inv, ok := AsInvalid(err); ok {
				msg = inv.Reason
			} else if f, ok := fault.As(err); ok {
				msg = f.Message
			}
			res.Errors = append(res.Errors, EventImportError{UID: uid, Title: title, Message: msg})
			continue
		}
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}
	return res, nil
}

// ExportICS writes a whole calendar as one .ics file, each zone once.
func (s *Service) ExportICS(ctx context.Context, u User, coll Collection) ([]byte, error) {
	objs, err := s.Objects(ctx, u, coll)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Hearth//Calendar//EN\r\nCALSCALE:GREGORIAN\r\n")
	b.WriteString("X-WR-CALNAME:" + escapeText(coll.Name) + "\r\n")
	if coll.Color != "" {
		b.WriteString("X-APPLE-CALENDAR-COLOR:" + coll.Color + "\r\n")
	}
	seen := map[string]bool{}
	var zonesOut, items bytes.Buffer
	for _, o := range ShownAll(coll, objs) {
		cal, err := ParseICS([]byte(o.Data))
		if err != nil {
			continue
		}
		normalize(cal)
		for _, c := range cal.Children {
			one := ical.NewCalendar()
			setRaw(one.Component, ical.PropProductID, "x")
			setRaw(one.Component, ical.PropVersion, "2.0")
			one.Children = []*ical.Component{c}
			var tmp bytes.Buffer
			if err := ical.NewEncoder(&tmp).Encode(one); err != nil {
				continue
			}
			inner := componentText(tmp.String())
			if c.Name == ical.CompTimezone {
				id := ""
				if p := c.Props.Get(ical.PropTimezoneID); p != nil {
					id = p.Value
				}
				if seen[id] {
					continue
				}
				seen[id] = true
				zonesOut.WriteString(inner)
				continue
			}
			items.WriteString(inner)
		}
	}
	b.Write(zonesOut.Bytes())
	b.Write(items.Bytes())
	b.WriteString("END:VCALENDAR\r\n")
	return b.Bytes(), nil
}

// componentText cuts the component's lines out of an encoded calendar.
func componentText(cal string) string {
	start := strings.Index(cal, "\r\nBEGIN:")
	end := strings.LastIndex(cal, "END:VCALENDAR")
	if start < 0 || end < 0 {
		return ""
	}
	return cal[start+2 : end]
}

func escapeText(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`).Replace(s)
}
