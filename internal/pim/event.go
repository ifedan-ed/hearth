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
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"

	"hearth/internal/fault"
)

// Event is one event (a series' master, or one occurrence of it).
type Event struct {
	CalendarID int64  `json:"calendarId,omitempty"`
	URI        string `json:"uri,omitempty"`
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
	// for none. Saving "new" through the web's routes makes one.
	TalkMeeting string `json:"talkMeeting,omitempty" maxLength:"22"`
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
		return t.Format("2006-01-02")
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
	if v, err := p.Text(); err == nil {
		return v
	}
	return p.Value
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
		return w.Time.Format("2006-01-02"), ""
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
		p.Value = m.t.Format(fmtDate)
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

// apply writes the model's fields onto a component. It reports whether
// the times or the rule changed (a new SEQUENCE for invitations).
func (e Event) apply(c *ical.Component, cal *ical.Calendar, floating *time.Location, organizer User, master bool) (bool, error) {
	if strings.TrimSpace(e.Title) == "" {
		e.Title = "Untitled event"
	}
	start, err := parseMoment(e.Start, e.AllDay, e.TimeZone, floating)
	if err != nil {
		return false, fault.Invalid("start", "Give a start like 2026-12-01T09:00")
	}
	endZone := e.TimeZone
	if e.EndTimeZone != "" {
		endZone = e.EndTimeZone
	}
	end, err := parseMoment(e.End, e.AllDay, endZone, floating)
	if err != nil {
		return false, fault.Invalid("end", "Give an end like 2026-12-01T10:00")
	}
	if e.AllDay && !end.t.After(start.t) {
		end.t = start.t.AddDate(0, 0, 1)
	}
	if end.t.Before(start.t) {
		return false, fault.Invalid("end", "The event ends before it starts")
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
		seq := 0
		if p := c.Props.Get(ical.PropSequence); p != nil {
			seq, _ = strconv.Atoi(strings.TrimSpace(p.Value))
		}
		setRaw(c, ical.PropSequence, strconv.Itoa(seq+1))
	}
	return changed, nil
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
			o.Params.Set(ical.ParamCommonName, me.DisplayName)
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
		set(ical.ParamCommonName, a.Name)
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

// splitAt ends a series before an occurrence (UNTIL just before it) and
// returns the rule the rest of it keeps (COUNT reduced by what stays).
func (o *object) splitAt(at time.Time) (string, error) {
	m := o.master
	rp := m.Props.Get(ical.PropRecurrenceRule)
	if rp == nil {
		return "", errors.New("not a series")
	}
	s, _, _, _ := o.z.span(m)
	parts := strings.Split(rp.Value, ";")
	var keep, rest []string
	count := -1
	for _, p := range parts {
		k := strings.ToUpper(strings.SplitN(p, "=", 2)[0])
		switch k {
		case "UNTIL":
			rest = append(rest, p)
		case "COUNT":
			count, _ = strconv.Atoi(strings.SplitN(p, "=", 2)[1])
		default:
			keep = append(keep, p)
			rest = append(rest, p)
		}
	}
	if count > 0 {
		// How many instances of the rule come before the split. COUNT
		// counts the rule's own instances, removed ones (EXDATE) too.
		before := 0
		if opt, err := rrule.StrToROptionInLocation(rp.Value, s.Time.Location()); err == nil {
			opt.Dtstart = s.Time
			if r, err := rrule.NewRRule(*opt); err == nil {
				before = len(r.Between(s.Time, at, true))
				if len(r.Between(at, at, true)) > 0 {
					before-- // the split instance itself is in the rest
				}
			}
		}
		remaining := count - before
		if remaining < 1 {
			remaining = 1
		}
		rest = append(rest, "COUNT="+strconv.Itoa(remaining))
	}
	var until string
	if s.AllDay {
		until = at.AddDate(0, 0, -1).Format(fmtDate)
	} else {
		until = at.Add(-time.Second).UTC().Format(fmtUTC)
	}
	keep = append(keep, "UNTIL="+until)
	rp.Value = strings.Join(keep, ";")
	m.Props.Set(rp)
	// Overrides and exceptions from the split on belong to the new series.
	var stay []*ical.Component
	kept := o.cal.Children[:0]
	for _, c := range o.cal.Children {
		if c.Props.Get(ical.PropRecurrenceID) != nil {
			if k, ok := o.overrideKey(c); ok && !k.Before(at.UTC()) {
				continue
			}
			stay = append(stay, c)
		}
		kept = append(kept, c)
	}
	o.cal.Children = kept
	o.overrides = stay
	return strings.Join(rest, ";"), nil
}
