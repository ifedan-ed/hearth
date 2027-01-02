package pim

// Events as the web app sees them: a JSON model read from and written into
// the iCalendar text. Writing edits the parsed component in place, so what
// the web does not show (X- properties, attachments, alarms it cannot
// model, other clients' data) is kept. Recurring series are edited as
// calendar apps do: one occurrence (an override), this and the following
// ones (the series split in two), or all of them.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"

	"hearth/internal/fault"
)

// Event is one event (a series' master, or one occurrence of it).
type Event struct {
	// Set by WithMeetingLink for a newly issued room. Never decoded
	// from a request, a calendar subscription or an imported invitation.
	issuedMeeting *string
	CalendarID    int64  `json:"calendarId,omitempty"`
	URI           string `json:"uri,omitempty"`
	// UID: made by Hearth for a new event unless one is given (a
	// booking's identifier from a mail's markup).
	UID  string `json:"uid,omitempty" maxLength:"255"`
	ETag string `json:"etag,omitempty"`
	// RecurrenceID: which occurrence this is ("" for the series or a
	// one-off): its original start, UTC "2006-01-02T15:04:05Z", or a date.
	RecurrenceID string `json:"recurrenceId,omitempty"`
	Title        string `json:"title" maxLength:"1000"`
	Location     string `json:"location,omitempty" maxLength:"2000"`
	Description  string `json:"description,omitempty" maxLength:"100000"`
	URL          string `json:"url,omitempty" maxLength:"2000"`
	AllDay       bool   `json:"allDay,omitempty"`
	// Start and End: "2006-01-02" when all day (End is the day after the
	// last); otherwise the wall time "2006-01-02T15:04:05" in TimeZone.
	Start string `json:"start"`
	End   string `json:"end"`
	// TimeZone: an IANA name, "UTC", or "" for floating (the same wall
	// time wherever one is). EndTimeZone when the end is in another.
	TimeZone    string `json:"timeZone,omitempty"`
	EndTimeZone string `json:"endTimeZone,omitempty"`
	// RRule is the rule as RFC 5545 writes it ("FREQ=WEEKLY;BYDAY=MO").
	RRule  string `json:"rrule,omitempty" maxLength:"500"`
	Status string `json:"status,omitempty" enum:"CONFIRMED,TENTATIVE,CANCELLED,"`
	// Free: the event does not block time (TRANSP:TRANSPARENT).
	Free       bool       `json:"free,omitempty"`
	Class      string     `json:"class,omitempty" enum:"PUBLIC,PRIVATE,CONFIDENTIAL,"`
	Color      string     `json:"color,omitempty" maxLength:"30"`
	Categories []string   `json:"categories,omitempty" maxItems:"50"`
	Alarms     []Alarm    `json:"alarms,omitempty" maxItems:"20"`
	Organizer  *Attendee  `json:"organizer,omitempty"`
	Attendees  []Attendee `json:"attendees,omitempty" maxItems:"500"`
	Sequence   int        `json:"sequence,omitempty"`
	// Exceptions are the occurrences removed from a series (EXDATE).
	Exceptions int `json:"exceptions,omitempty"`
	// TalkMeeting is the event's Talk meeting's token (meeting.go), ""
	// for none. A new selection holds the provider and connection only
	// until the web route replaces it with a short invitation token.
	TalkMeeting string `json:"talkMeeting,omitempty" maxLength:"82"`
	// Booking is derived from the stored calendar resource. The meeting
	// stays with this booking and cannot be changed in Calendar.
	Booking bool `json:"booking,omitempty" readOnly:"true"`
}

// Alarm is a reminder (VALARM).
type Alarm struct {
	// Action: DISPLAY (a notification) or EMAIL.
	Action string `json:"action" enum:"DISPLAY,EMAIL,AUDIO"`
	// Trigger: a duration before (negative) or after the start, as
	// RFC 5545 writes it ("-PT15M"), or an instant ("20261201T080000Z").
	Trigger string `json:"trigger" maxLength:"40"`
	// RelatedEnd: the duration counts from the end.
	RelatedEnd bool `json:"relatedEnd,omitempty"`
}

// Attendee is a person invited (or the organizer).
type Attendee struct {
	Email string `json:"email" maxLength:"254"`
	Name  string `json:"name,omitempty" maxLength:"200"`
	// Role: REQ-PARTICIPANT, OPT-PARTICIPANT, NON-PARTICIPANT, CHAIR.
	Role string `json:"role,omitempty"`
	// PartStat: NEEDS-ACTION, ACCEPTED, DECLINED, TENTATIVE, DELEGATED.
	PartStat string `json:"partStat,omitempty"`
	RSVP     bool   `json:"rsvp,omitempty"`
	// Kind: INDIVIDUAL, GROUP, RESOURCE, ROOM.
	Kind string `json:"kind,omitempty"`
}

// View is one occurrence as the calendar views draw it.
type View struct {
	CalendarID   int64     `json:"calendarId"`
	URI          string    `json:"uri"`
	ETag         string    `json:"etag"`
	RecurrenceID string    `json:"recurrenceId,omitempty"`
	Recurring    bool      `json:"recurring"`
	Title        string    `json:"title"`
	Location     string    `json:"location,omitempty"`
	AllDay       bool      `json:"allDay"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	// Day and EndDay: the dates of an all-day occurrence (EndDay after
	// the last day), so no zone shifts them.
	Day      string `json:"day,omitempty"`
	EndDay   string `json:"endDay,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
	Status   string `json:"status,omitempty"`
	Color    string `json:"color,omitempty"`
	// Invited: there are attendees; MyPartStat is yours among them.
	Invited    bool   `json:"invited"`
	Organizer  string `json:"organizer,omitempty"`
	MyPartStat string `json:"myPartStat,omitempty"`
	// IOrganize: the organizer is the person, by their account's address
	// or their own mailbox's (the screen cannot tell the second).
	IOrganize bool `json:"iOrganize,omitempty"`
	Busy      bool `json:"busy"`
	Private   bool `json:"private,omitempty"`
}

// Edit scopes for a recurring series.
const (
	ScopeAll       = "all"
	ScopeThis      = "this"
	ScopeFollowing = "following"
)

// ErrNotEvent: the item is not an event (a task, a journal).
var ErrNotEvent = fault.Invalid("not_event", "This item is not an event")

// formatRID writes an occurrence's id as the API gives it.
func formatRID(t time.Time, allDay bool) string {
	if allDay {
		return dateText(t, time.DateOnly)
	}
	return t.UTC().Format(time.RFC3339)
}

// parseRID reads an occurrence id (UTC instant or a date).
func parseRID(s string, z *zones) (time.Time, error) {
	if len(s) == 10 {
		return time.ParseInLocation("2006-01-02", s, z.floating)
	}
	return time.Parse(time.RFC3339, s)
}

// text reads a text property ("" when missing).
func text(c *ical.Component, name string) string {
	p := c.Props.Get(name)
	if p == nil {
		return ""
	}
	return TextOf(p)
}

var unescaper = strings.NewReplacer(`\\`, `\`, `\;`, ";", `\,`, ",", `\n`, "\n", `\N`, "\n")

// TextOf is the text of a property with one value. A comma belongs to it
// even where a program did not escape it: go-ical's Text reads a list and
// gives what stands before the first bare comma.
func TextOf(p *ical.Prop) string {
	if _, err := p.Text(); err != nil {
		return p.Value
	}
	return unescaper.Replace(p.Value)
}

func setText(c *ical.Component, name, v string) {
	if v == "" {
		c.Props.Del(name)
		return
	}
	p := ical.NewProp(name)
	p.SetText(v)
	c.Props.Set(p)
}

func setRaw(c *ical.Component, name, v string) *ical.Prop {
	p := ical.NewProp(name)
	p.Value = v
	c.Props.Set(p)
	return c.Props.Get(name)
}

// mailOf strips "mailto:" from a calendar address.
func mailOf(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		return v[7:]
	}
	return v
}

func attendeeOf(p ical.Prop) Attendee {
	return Attendee{Email: mailOf(p.Value), Name: p.Params.Get(ical.ParamCommonName), Role: p.Params.Get(ical.ParamRole),
		PartStat: p.Params.Get(ical.ParamParticipationStatus), RSVP: strings.EqualFold(p.Params.Get(ical.ParamRSVP), "TRUE"),
		Kind: p.Params.Get(ical.ParamCalendarUserType)}
}

// wallOf writes a When as the API's start/end and its zone name.
func wallOf(w When, p *ical.Prop) (string, string) {
	if w.AllDay {
		return dateText(w.Time, time.DateOnly), ""
	}
	switch {
	case w.Floating:
		return w.Time.Format("2006-01-02T15:04:05"), ""
	case p != nil && p.Params.Get(ical.PropTimezoneID) != "":
		return w.Time.Format("2006-01-02T15:04:05"), w.Time.Location().String()
	default:
		return w.Time.UTC().Format("2006-01-02T15:04:05"), "UTC"
	}
}

// eventOf reads one component into the model.
func eventOf(c *ical.Component, z *zones) Event {
	e := Event{Title: text(c, ical.PropSummary), Location: text(c, ical.PropLocation), Description: text(c, ical.PropDescription),
		Status: strings.ToUpper(text(c, ical.PropStatus)), Class: strings.ToUpper(text(c, ical.PropClass)), Color: text(c, ical.PropColor),
		Free: strings.EqualFold(text(c, ical.PropTransparency), "TRANSPARENT")}
	if p := c.Props.Get(ical.PropURL); p != nil {
		e.URL = p.Value
	}
	if p := c.Props.Get(ical.PropUID); p != nil {
		e.UID = p.Value
	}
	if s, en, ok, err := z.span(c); ok && err == nil {
		e.AllDay = s.AllDay
		e.Start, e.TimeZone = wallOf(s, c.Props.Get(ical.PropDateTimeStart))
		var endTZ string
		e.End, endTZ = wallOf(en, c.Props.Get(ical.PropDateTimeEnd))
		if c.Props.Get(ical.PropDateTimeEnd) == nil {
			// From DURATION (or the default length): the start's zone.
			if !en.AllDay && !s.Floating && e.TimeZone != "UTC" && e.TimeZone != "" {
				e.End = en.Time.In(s.Time.Location()).Format("2006-01-02T15:04:05")
			}
			endTZ = e.TimeZone
		}
		if endTZ != e.TimeZone {
			e.EndTimeZone = endTZ
		}
	}
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil {
		e.RRule = p.Value
	}
	e.Exceptions = len(c.Props[ical.PropExceptionDates])
	if p := c.Props.Get(ical.PropSequence); p != nil {
		e.Sequence, _ = strconv.Atoi(strings.TrimSpace(p.Value))
	}
	for _, p := range c.Props[ical.PropCategories] {
		if l, err := p.TextList(); err == nil {
			e.Categories = append(e.Categories, l...)
		}
	}
	if p := c.Props.Get(ical.PropOrganizer); p != nil {
		o := attendeeOf(*p)
		e.Organizer = &o
	}
	for _, p := range c.Props[ical.PropAttendee] {
		e.Attendees = append(e.Attendees, attendeeOf(p))
	}
	e.Alarms = alarmsOf(c)
	e.TalkMeeting = text(c, PropTalkMeeting)
	return e
}

// alarmsOf reads a component's reminders (events' and tasks').
func alarmsOf(c *ical.Component) []Alarm {
	var out []Alarm
	for _, a := range c.Children {
		if a.Name == ical.CompAlarm {
			out = append(out, alarmOf(a))
		}
	}
	return out
}

// alarmOf is one VALARM as the model has it.
func alarmOf(a *ical.Component) Alarm {
	al := Alarm{Action: strings.ToUpper(text(a, ical.PropAction))}
	if p := a.Props.Get(ical.PropTrigger); p != nil {
		al.Trigger = p.Value
		al.RelatedEnd = strings.EqualFold(p.Params.Get("RELATED"), "END")
	}
	return al
}

// ReadEvent reads a stored event: the series (rid "") or one occurrence,
// which is its override when there is one, else the series' master at
// that occurrence's times.
func ReadEvent(o Object, coll Collection, rid string) (Event, error) {
	if o.Component != CompEvent {
		return Event{}, ErrNotEvent
	}
	cal, err := ParseICS([]byte(o.Data))
	if err != nil {
		return Event{}, err
	}
	obj, err := readObject(cal, coll.zone())
	if err != nil {
		return Event{}, err
	}
	obj.dropUnfollowed()
	var e Event
	switch {
	case rid == "":
		c := obj.master
		if c == nil && len(obj.overrides) > 0 {
			c = obj.overrides[0]
		}
		e = eventOf(c, obj.z)
	default:
		at, err := parseRID(rid, obj.z)
		if err != nil {
			return Event{}, fault.Invalid("recurrence_id", "Not an occurrence")
		}
		if c := obj.override(at); c != nil {
			e = eventOf(c, obj.z)
			// The repeat control edits the series even when opened on a
			// changed occurrence. Only the master stores the actual rule.
			if obj.master != nil {
				e.RRule = firstRule(obj.master)
				e.Exceptions = len(obj.master.Props[ical.PropExceptionDates])
			}
		} else if obj.master != nil {
			e = eventOf(obj.master, obj.z)
			if err := obj.shiftTo(&e, at); err != nil {
				return Event{}, err
			}
		} else {
			return Event{}, ErrNotFound
		}
		e.RecurrenceID = rid
	}
	e.CalendarID, e.URI, e.ETag, e.UID = coll.ID, o.URI, o.ETag, obj.uid
	return e, nil
}

// seriesDetails applies only edits made in the occurrence's form to the
// series. A room, invitation list or meeting changed for just one date
// must not silently replace the series' own when editing its title.
func (e *Event) seriesDetails(shown, master Event) {
	keep := func(value *string, before, original string) {
		if *value == before {
			*value = original
		}
	}
	keep(&e.Title, shown.Title, master.Title)
	keep(&e.Location, shown.Location, master.Location)
	keep(&e.Description, shown.Description, master.Description)
	keep(&e.URL, shown.URL, master.URL)
	keep(&e.TalkMeeting, shown.TalkMeeting, master.TalkMeeting)
	keep(&e.Status, shown.Status, master.Status)
	keep(&e.Class, shown.Class, master.Class)
	keep(&e.Color, shown.Color, master.Color)
	if e.Free == shown.Free {
		e.Free = master.Free
	}
	if slices.Equal(e.Categories, shown.Categories) {
		e.Categories = master.Categories
	}
	if slices.Equal(e.Attendees, shown.Attendees) {
		e.Attendees = master.Attendees
	}
	if slices.Equal(e.Alarms, shown.Alarms) {
		e.Alarms = master.Alarms
	}
}

// stopRepeating removes the series-only data when the repeat control
// changes from a rule to no repetition. A detached override would otherwise
// still appear as an extra event beside the one remaining master.
func (o *object) stopRepeating() {
	o.master.Props.Del(ical.PropExceptionDates)
	o.master.Props.Del(ical.PropRecurrenceDates)
	o.cal.Children = slices.DeleteFunc(o.cal.Children, func(c *ical.Component) bool {
		return c.Name == ical.CompEvent && c.Props.Get(ical.PropRecurrenceID) != nil
	})
	o.overrides = nil
}

// Compare local clock readings on a common scale. Moving a series by a
// calendar day is still one day when the clocks change in between.
func wallClock(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

func moveWall(t time.Time, shift time.Duration, zone *time.Location) time.Time {
	w := wallClock(t).Add(shift)
	return time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), 0, zone)
}

// moveExceptionKeys keeps a moved occurrence or skipped date matched to
// its slot after moving the master. An override's own DTSTART is its
// explicitly chosen time and stays independent of that slot.
func (o *object) moveExceptionKeys(before When) error {
	after, err := o.z.at(o.master.Props.Get(ical.PropDateTimeStart))
	if err != nil {
		return err
	}
	if before == after {
		return nil
	}
	shift := wallClock(after.Time).Sub(wallClock(before.Time))
	format := fmtDateTime
	zone := o.master.Props.Get(ical.PropDateTimeStart).Params.Get(ical.PropTimezoneID)
	if after.AllDay {
		format = fmtDate
	} else if !after.Floating && zone == "" {
		format = fmtUTC
	}
	move := func(p *ical.Prop) error {
		values := strings.Split(p.Value, ",")
		for i, v := range values {
			w, err := o.z.parse(strings.TrimSpace(v), p.Params.Get(ical.ParamValue), p.Params.Get(ical.PropTimezoneID))
			if err != nil {
				return err
			}
			t := moveWall(w.Time.In(before.Time.Location()), shift, after.Time.Location())
			values[i] = t.Format(format)
			if after.AllDay {
				values[i] = dateText(t, format)
			}
		}
		p.Value = strings.Join(values, ",")
		if p.Params == nil {
			p.Params = ical.Params{}
		}
		p.Params.Del(ical.ParamValue)
		p.Params.Del(ical.PropTimezoneID)
		if after.AllDay {
			p.Params.Set(ical.ParamValue, "DATE")
		} else if zone != "" {
			p.Params.Set(ical.PropTimezoneID, zone)
		}
		return nil
	}
	for _, c := range o.overrides {
		if err := move(c.Props.Get(ical.PropRecurrenceID)); err != nil {
			return err
		}
	}
	exceptions := o.master.Props[ical.PropExceptionDates]
	for i := range exceptions {
		if err := move(&exceptions[i]); err != nil {
			return err
		}
	}
	return nil
}

// override finds the override of the occurrence at an instant.
func (o *object) override(at time.Time) *ical.Component {
	for _, c := range o.overrides {
		if k, ok := o.overrideKey(c); ok && k.Equal(at.UTC()) {
			return c
		}
	}
	return nil
}

// shiftTo sets a master's model to one occurrence's times.
func (o *object) shiftTo(e *Event, at time.Time) error {
	s, en, ok, err := o.z.span(o.master)
	if err != nil || !ok {
		return ErrNotFound
	}
	if s.AllDay {
		days := int(en.Time.Sub(s.Time).Hours()/24 + 0.5)
		st := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
		e.Start, e.End = st.Format("2006-01-02"), st.AddDate(0, 0, days).Format("2006-01-02")
		return nil
	}
	loc := s.Time.Location()
	ns := at.In(loc)
	e.Start = ns.Format("2006-01-02T15:04:05")
	end := ns.Add(en.Time.Sub(s.Time))
	if e.EndTimeZone != "" {
		if l := LoadZone(e.EndTimeZone); l != nil {
			end = end.In(l)
		}
	}
	e.End = end.Format("2006-01-02T15:04:05")
	if e.TimeZone == "UTC" {
		e.Start, e.End = ns.UTC().Format("2006-01-02T15:04:05"), end.UTC().Format("2006-01-02T15:04:05")
	}
	return nil
}

// moment is one parsed start or end of the model.
type moment struct {
	t      time.Time
	allDay bool
	zone   string // IANA, "UTC" or "" (floating)
}

func parseMoment(v string, allDay bool, zone string, floating *time.Location) (moment, error) {
	if allDay {
		t, err := time.ParseInLocation("2006-01-02", v, floating)
		return moment{t: t, allDay: true}, err
	}
	loc := floating
	switch zone {
	case "":
	case "UTC", "Etc/UTC", "Z":
		loc, zone = time.UTC, "UTC"
	default:
		if loc = LoadZone(zone); loc == nil {
			return moment{}, ErrBadZone
		}
	}
	t, err := time.ParseInLocation("2006-01-02T15:04:05", v, loc)
	if err != nil {
		t, err = time.ParseInLocation("2006-01-02T15:04", v, loc)
	}
	return moment{t: t, zone: zone}, err
}

// setMoment writes DTSTART, DTEND or RECURRENCE-ID.
func setMoment(c *ical.Component, name string, m moment) {
	p := ical.NewProp(name)
	switch {
	case m.allDay:
		p.Params.Set(ical.ParamValue, "DATE")
		p.Value = dateText(m.t, fmtDate)
	case m.zone == "UTC":
		p.Value = m.t.UTC().Format(fmtUTC)
	case m.zone == "":
		p.Value = m.t.Format(fmtDateTime)
	default:
		p.Params.Set(ical.PropTimezoneID, m.zone)
		p.Value = m.t.Format(fmtDateTime)
	}
	c.Props.Set(p)
}

// MeetingWindow applies the same floating, end-zone and all-day rules as
// the stored event. A provider can validate the interval before any write.
func (s *Service) MeetingWindow(u User, c Collection, e Event) (time.Time, time.Time, error) {
	start, end, err := e.moments(s.floating(u, c))
	return start.t, end.t, err
}

func (e Event) moments(floating *time.Location) (moment, moment, error) {
	start, err := parseMoment(e.Start, e.AllDay, e.TimeZone, floating)
	if err != nil {
		return moment{}, moment{}, fault.Invalid("start", "Give a start like 2026-12-01T09:00")
	}
	endZone := e.TimeZone
	if e.EndTimeZone != "" {
		endZone = e.EndTimeZone
	}
	end, err := parseMoment(e.End, e.AllDay, endZone, floating)
	if err != nil {
		return moment{}, moment{}, fault.Invalid("end", "Give an end like 2026-12-01T10:00")
	}
	if e.AllDay && !end.t.After(start.t) {
		end.t = start.t.AddDate(0, 0, 1)
	}
	if end.t.Before(start.t) {
		return moment{}, moment{}, fault.Invalid("end", "The event ends before it starts")
	}
	return start, end, nil
}

// apply writes the model's fields onto a component. It reports whether
// the times or the rule changed (a new SEQUENCE for invitations).
func (e Event) apply(c *ical.Component, cal *ical.Calendar, floating *time.Location, organizer User, master bool) (bool, error) {
	if strings.TrimSpace(e.Title) == "" {
		e.Title = "Untitled event"
	}
	start, end, err := e.moments(floating)
	if err != nil {
		return false, err
	}
	before := c.Props.Get(ical.PropDateTimeStart)
	beforeEnd := c.Props.Get(ical.PropDateTimeEnd)
	beforeRule := c.Props.Get(ical.PropRecurrenceRule)
	old := ""
	if before != nil {
		old = before.Value + before.Params.Get(ical.PropTimezoneID)
	}
	if beforeEnd != nil {
		old += "/" + beforeEnd.Value
	}
	if beforeRule != nil {
		old += "/" + beforeRule.Value
	}
	setMoment(c, ical.PropDateTimeStart, start)
	c.Props.Del(ical.PropDuration)
	setMoment(c, ical.PropDateTimeEnd, end)
	for _, m := range []moment{start, end} {
		if m.zone != "" && m.zone != "UTC" {
			if l := LoadZone(m.zone); l != nil {
				ensureVTimezone(cal, l, m.t.Year())
			}
		}
	}
	setText(c, ical.PropSummary, e.Title)
	setText(c, ical.PropLocation, e.Location)
	setText(c, ical.PropDescription, e.Description)
	setText(c, PropTalkMeeting, e.TalkMeeting)
	if e.URL == "" {
		c.Props.Del(ical.PropURL)
	} else {
		setRaw(c, ical.PropURL, e.URL)
	}
	if e.Status == "" {
		c.Props.Del(ical.PropStatus)
	} else {
		setRaw(c, ical.PropStatus, e.Status)
	}
	if e.Class == "" || e.Class == "PUBLIC" {
		c.Props.Del(ical.PropClass)
	} else {
		setRaw(c, ical.PropClass, e.Class)
	}
	if !e.Free {
		c.Props.Del(ical.PropTransparency)
	} else {
		setRaw(c, ical.PropTransparency, "TRANSPARENT")
	}
	setText(c, ical.PropColor, e.Color)
	c.Props.Del(ical.PropCategories)
	if len(e.Categories) > 0 {
		p := ical.NewProp(ical.PropCategories)
		p.SetTextList(e.Categories)
		c.Props.Set(p)
	}
	if master {
		if e.RRule == "" {
			c.Props.Del(ical.PropRecurrenceRule)
		} else {
			if err := checkRule(e.RRule); err != nil {
				return false, err
			}
			setRaw(c, ical.PropRecurrenceRule, strings.TrimPrefix(e.RRule, "RRULE:"))
		}
	}
	applyAlarms(c, e.Alarms)
	applyAttendees(c, e, organizer)
	now := ical.NewProp(ical.PropDateTimeStamp)
	now.Value = time.Now().UTC().Format(fmtUTC)
	c.Props.Set(now)
	lm := ical.NewProp(ical.PropLastModified)
	lm.Value = now.Value
	c.Props.Set(lm)
	if c.Props.Get(ical.PropCreated) == nil {
		cr := ical.NewProp(ical.PropCreated)
		cr.Value = now.Value
		c.Props.Set(cr)
	}
	after := c.Props.Get(ical.PropDateTimeStart).Value + c.Props.Get(ical.PropDateTimeStart).Params.Get(ical.PropTimezoneID) + "/" + c.Props.Get(ical.PropDateTimeEnd).Value
	if r := c.Props.Get(ical.PropRecurrenceRule); r != nil {
		after += "/" + r.Value
	}
	changed := before != nil && old != after
	if changed {
		advanceEventSequence(c)
	}
	return changed, nil
}

func advanceEventSequence(c *ical.Component) {
	seq := 0
	if p := c.Props.Get(ical.PropSequence); p != nil {
		seq, _ = strconv.Atoi(strings.TrimSpace(p.Value))
	}
	setRaw(c, ical.PropSequence, strconv.Itoa(seq+1))
}

// checkRule checks a recurrence rule the way the store will read it.
func checkRule(rule string) error {
	rule = strings.TrimPrefix(strings.TrimSpace(rule), "RRULE:")
	if !strings.HasPrefix(strings.ToUpper(rule), "FREQ=") && !strings.Contains(strings.ToUpper(rule), ";FREQ=") {
		return fault.Invalid("rrule", "A repeat rule needs FREQ")
	}
	return nil
}

// applyAlarms makes the reminders the model's. A VALARM the model still
// has (the same action, trigger and anchor) is kept as it is, with what
// its client put on it (Apple's X-WR-ALARMUID, ACKNOWLEDGED); only those
// removed go and only those added are written.
func applyAlarms(c *ical.Component, alarms []Alarm) {
	same := func(a, b Alarm) bool {
		action := func(x string) string {
			if x == "" {
				return "DISPLAY"
			}
			return strings.ToUpper(x)
		}
		return action(a.Action) == action(b.Action) && a.Trigger == b.Trigger && a.RelatedEnd == b.RelatedEnd
	}
	wanted := append([]Alarm(nil), alarms...)
	kept := c.Children[:0]
	for _, ch := range c.Children {
		if ch.Name != ical.CompAlarm {
			kept = append(kept, ch)
			continue
		}
		have := alarmOf(ch)
		for i, w := range wanted {
			if same(have, w) {
				kept = append(kept, ch)
				wanted = append(wanted[:i], wanted[i+1:]...)
				break
			}
		}
	}
	c.Children = kept
	for _, a := range wanted {
		if a.Trigger == "" {
			continue
		}
		v := ical.NewComponent(ical.CompAlarm)
		action := strings.ToUpper(a.Action)
		if action == "" {
			action = "DISPLAY"
		}
		setRaw(v, ical.PropAction, action)
		t := ical.NewProp(ical.PropTrigger)
		t.Value = a.Trigger
		if !strings.HasPrefix(a.Trigger, "-P") && !strings.HasPrefix(a.Trigger, "P") && !strings.HasPrefix(a.Trigger, "+P") {
			t.Params.Set(ical.ParamValue, "DATE-TIME")
		} else if a.RelatedEnd {
			t.Params.Set("RELATED", "END")
		}
		v.Props.Set(t)
		setText(v, ical.PropDescription, text(c, ical.PropSummary))
		if action == "EMAIL" {
			setText(v, ical.PropSummary, text(c, ical.PropSummary))
		}
		c.Children = append(c.Children, v)
	}
}

// applyAttendees writes the attendee list, keeping what clients added to
// people already there (their parameters), and makes the user organizer
// of an event that gets its first attendees.
func applyAttendees(c *ical.Component, e Event, me User) {
	old := map[string]ical.Prop{}
	for _, p := range c.Props[ical.PropAttendee] {
		old[strings.ToLower(mailOf(p.Value))] = p
	}
	c.Props.Del(ical.PropAttendee)
	if len(e.Attendees) == 0 {
		// No one invited: no organizer either (a plain event again).
		if p := c.Props.Get(ical.PropOrganizer); p != nil && me.Is(mailOf(p.Value)) {
			c.Props.Del(ical.PropOrganizer)
		}
		return
	}
	// The organizer's address is their own mailbox's when they have one
	// (User.OrganizerAddress): guests' answers by mail come back to it.
	if c.Props.Get(ical.PropOrganizer) == nil && me.OrganizerAddress() != "" {
		o := ical.NewProp(ical.PropOrganizer)
		o.Value = "mailto:" + me.OrganizerAddress()
		if me.DisplayName != "" {
			o.Params.Set(ical.ParamCommonName, CommonName(me.DisplayName))
		}
		c.Props.Set(o)
	}
	for _, a := range e.Attendees {
		mail := strings.TrimSpace(a.Email)
		if mail == "" {
			continue
		}
		p, ok := old[strings.ToLower(mail)]
		if !ok {
			p = *ical.NewProp(ical.PropAttendee)
			p.Params = ical.Params{}
		}
		p.Value = "mailto:" + mail
		set := func(k, v string) {
			if v == "" {
				p.Params.Del(k)
			} else {
				p.Params.Set(k, v)
			}
		}
		set(ical.ParamCommonName, CommonName(a.Name))
		role := a.Role
		if role == "" {
			role = "REQ-PARTICIPANT"
		}
		set(ical.ParamRole, role)
		ps := a.PartStat
		if ps == "" {
			ps = "NEEDS-ACTION"
		}
		set(ical.ParamParticipationStatus, ps)
		if a.RSVP || (!ok && ps == "NEEDS-ACTION") {
			set(ical.ParamRSVP, "TRUE")
		} else {
			set(ical.ParamRSVP, "")
		}
		set(ical.ParamCalendarUserType, a.Kind)
		c.Props.Add(&p)
	}
}

// newUID makes a UID for a new event.
func newUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:])
}

// normalize makes a calendar encodable: PRODID, VERSION, and a DTSTAMP on
// every component (some clients leave it out; the encoder insists).
func normalize(cal *ical.Calendar) {
	if cal.Props.Get(ical.PropProductID) == nil {
		setRaw(cal.Component, ical.PropProductID, "-//Hearth//Calendar//EN")
	}
	if cal.Props.Get(ical.PropVersion) == nil {
		setRaw(cal.Component, ical.PropVersion, "2.0")
	}
	cal.Props.Del(ical.PropMethod)
	for _, c := range cal.Children {
		switch c.Name {
		case ical.CompEvent, ical.CompToDo, ical.CompJournal:
			if c.Props.Get(ical.PropDateTimeStamp) == nil {
				setRaw(c, ical.PropDateTimeStamp, time.Now().UTC().Format(fmtUTC))
			}
		}
	}
}

// errNoOccurrence: the occurrence named is not in the series.
var errNoOccurrence = fault.New(404, "not_found", "That occurrence is not in the series")

// ErrMeetingSplit protects a room with a single event lifecycle. With
// two independently editable events, deleting either could end it for both.
var ErrMeetingSplit = fault.Invalid("meeting_series_split", "Remove the meeting link before splitting this series, or change all events.")

// sharesMeeting checks managed rooms only. Links a person typed into the
// event remain ordinary text. A new meeting on the second half is fine.
func (o *object) sharesMeeting(next *object) bool {
	rooms := make(map[string]bool)
	for _, c := range o.cal.Children {
		if c.Name == ical.CompEvent {
			if token := text(c, PropTalkMeeting); token != "" {
				rooms[token] = true
			}
		}
	}
	for _, c := range next.cal.Children {
		if c.Name == ical.CompEvent && rooms[text(c, PropTalkMeeting)] {
			return true
		}
	}
	return false
}

// splitAt partitions a series by original slot, even if an occurrence was
// moved across the boundary. Deleting "this and following" keeps only the
// original. Updating assigns the tail a new UID before either is stored.
func (o *object) splitAt(at time.Time, keepFollowing bool) (*object, error) {
	start, end, _, _ := o.z.span(o.master)
	if !at.After(start.Time) || (o.override(at) == nil && !o.has(at)) {
		return nil, errNoOccurrence
	}
	var next *object
	if keepFollowing {
		// Copy the calendar header and master. Reuse unchanged time zone
		// definitions, and move detached components instead of cloning them.
		header := *o.cal.Component
		header.Children = nil
		cal := &ical.Calendar{Component: copyComponent(&header)}
		for _, c := range o.cal.Children {
			if c.Name != ical.CompEvent {
				cal.Children = append(cal.Children, c)
			}
		}
		m := copyComponent(o.master)
		cal.Children = append(cal.Children, m)
		next = &object{cal: cal, master: m, z: newZones(cal, o.z.floating), uid: newUID(), kind: o.kind}
		setRaw(m, ical.PropUID, next.uid)
		m.Props.Del(ical.PropSequence)
		// The new master starts in the rule's original slot. An edit
		// made from an exception rebases from its displayed time later.
		st := at.In(start.Time.Location())
		en := st.Add(end.Time.Sub(start.Time))
		if start.AllDay {
			en = st.AddDate(0, 0, int((end.Time.Sub(start.Time)+12*time.Hour)/(24*time.Hour)))
		}
		anchor(m.Props.Get(ical.PropDateTimeStart), start, st)
		anchor(m.Props.Get(ical.PropDateTimeEnd), end, en)
	}
	if p := o.master.Props.Get(ical.PropRecurrenceRule); p != nil {
		rest, err := splitRule(p, start, at)
		if err != nil {
			return nil, err
		}
		if next != nil {
			if rest == "" {
				next.master.Props.Del(ical.PropRecurrenceRule)
			} else {
				next.master.Props.Get(ical.PropRecurrenceRule).Value = rest
			}
		}
	}
	if err := o.keepDates(at, false); err != nil {
		return nil, err
	}
	if next != nil {
		if err := next.keepDates(at, true); err != nil {
			return nil, err
		}
	}
	kept := o.cal.Children[:0]
	o.overrides = nil
	for _, c := range o.cal.Children {
		if c.Name == ical.CompEvent && c != o.master {
			k, ok := o.overrideKey(c)
			if !ok {
				return nil, fault.Invalid("recurrence_id", "An occurrence has no usable date")
			}
			if !k.Before(at) {
				if next != nil {
					setRaw(c, ical.PropUID, next.uid)
					next.cal.Children = append(next.cal.Children, c)
					next.overrides = append(next.overrides, c)
				}
				continue
			}
			o.overrides = append(o.overrides, c)
		}
		kept = append(kept, c)
	}
	o.cal.Children = kept
	return next, nil
}

// anchor dates the new master without changing a field's zone, floating
// time or date representation. A duration in place of DTEND stays valid.
func anchor(p *ical.Prop, original When, at time.Time) {
	switch {
	case p == nil:
		return
	case original.AllDay:
		p.Value = dateText(at.In(original.Time.Location()), fmtDate)
	case strings.HasSuffix(p.Value, "Z"):
		p.Value = at.UTC().Format(fmtUTC)
	default:
		p.Value = at.In(original.Time.Location()).Format(fmtDateTime)
	}
}

// keepDates retains each EXDATE and RDATE on just its side. A property
// may carry several dates, or RDATE periods with a duration or explicit end.
// Keep its original values and parameters, including client extensions.
func (o *object) keepDates(at time.Time, following bool) error {
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		props := o.master.Props[name]
		kept := props[:0]
		for _, p := range props {
			all := strings.Split(p.Value, ",")
			values := all[:0]
			for _, v := range all {
				value, kind := v, p.Params.Get(ical.ParamValue)
				if kind == "PERIOD" {
					value, _, _ = strings.Cut(v, "/")
					kind = ""
				}
				w, err := o.z.parse(strings.TrimSpace(value), kind, p.Params.Get(ical.PropTimezoneID))
				if err != nil {
					return &Invalid{Reason: err.Error()}
				}
				if w.Time.Before(at) != following {
					values = append(values, v)
				}
			}
			if len(values) != 0 {
				p.Value = strings.Join(values, ",")
				kept = append(kept, p)
			}
		}
		if len(kept) == 0 {
			o.master.Props.Del(name)
		} else {
			o.master.Props[name] = kept
		}
	}
	return nil
}

// splitRule ends the original rule just before the split. COUNT counts
// the rule's slots even when skipped. A single bounded iterator avoids
// materialising or expanding an unbounded interval to a distant override.
func splitRule(p *ical.Prop, start When, at time.Time) (string, error) {
	opt, err := ruleOptions(p.Value, start)
	if err != nil {
		return "", &Invalid{Reason: err.Error()}
	}
	if !opt.Until.IsZero() && opt.Until.Before(at) {
		// A later explicit RDATE. The original rule already ended.
		return "", nil
	}
	var keep, rest []string
	for _, part := range strings.Split(p.Value, ";") {
		key, _, _ := strings.Cut(part, "=")
		switch strings.ToUpper(key) {
		case "UNTIL":
			rest = append(rest, part)
		case "COUNT":
			// Reduced below.
		default:
			keep = append(keep, part)
			rest = append(rest, part)
		}
	}
	if opt.Count > 0 {
		opt.Dtstart = start.Time
		r, err := rrule.NewRRule(*opt)
		if err != nil {
			return "", &Invalid{Reason: err.Error()}
		}
		next := r.Iterator()
		before := 0
		for {
			t, ok := next()
			if !ok {
				// COUNT was exhausted before this explicit date.
				return "", nil
			}
			if !t.Before(at) {
				break
			}
			before++
			if before >= maxSteps {
				return "", errNoOccurrence
			}
		}
		rest = append(rest, "COUNT="+strconv.Itoa(opt.Count-before))
	}
	until := at.Add(-time.Second).UTC().Format(fmtUTC)
	if start.AllDay {
		until = dateText(at.AddDate(0, 0, -1), fmtDate)
	}
	p.Value = strings.Join(append(keep, "UNTIL="+until), ";")
	return strings.Join(rest, ";"), nil
}
