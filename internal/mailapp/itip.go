package mailapp

import (
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// iTIP (RFC 5546) for invitations that arrive by mail: what the
// invitation card shows, and merging requests, cancellations and replies
// into a copy in Hearth Calendar. Pure functions over go-ical, so the
// rules are covered by unit tests; invite.go does the storing and mailing.

// Invitee is one person invited, as the card lists them.
type Invitee struct {
	Name   string `json:"name"`
	Email  string `json:"email"`
	Status string `json:"status"`
	Role   string `json:"role"`
	IsMe   bool   `json:"isMe"`
}

// MailPerson is a name and an address.
type MailPerson struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Summary is what an invitation says, for the component it is about (the
// series, or the first occurrence it changes).
type Summary struct {
	Method      string `json:"method"`
	UID         string `json:"uid"`
	Sequence    int    `json:"sequence"`
	Title       string `json:"title"`
	Location    string `json:"location"`
	Description string `json:"description"`
	// URL is the video meeting link, when one is found.
	URL string `json:"url,omitempty"`
	// Start and End: ISO instants in UTC, or YYYY-MM-DD for all-day.
	Start        string      `json:"start,omitempty"`
	End          string      `json:"end,omitempty"`
	AllDay       bool        `json:"allDay"`
	TimeZone     string      `json:"timezone,omitempty"`
	RRule        string      `json:"rrule,omitempty"`
	RecurrenceID string      `json:"recurrenceId,omitempty"`
	Occurrences  int         `json:"occurrences"`
	Status       string      `json:"status"`
	Organizer    *MailPerson `json:"organizer,omitempty"`
	Attendees    []Invitee   `json:"attendees"`
	MyStatus     string      `json:"myStatus,omitempty"`
	IAmOrganizer bool        `json:"iAmOrganizer"`
}

var answers = map[string]bool{"ACCEPTED": true, "TENTATIVE": true, "DECLINED": true}

func address(p *ical.Prop) string {
	if p == nil {
		return ""
	}
	v := strings.TrimSpace(p.Value)
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		v = v[7:]
	}
	return strings.ToLower(v)
}

func method(cal *ical.Calendar) string {
	if p := cal.Props.Get(ical.PropMethod); p != nil {
		return strings.ToUpper(strings.TrimSpace(p.Value))
	}
	return ""
}

func vevents(cal *ical.Calendar) []*ical.Component {
	var out []*ical.Component
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent {
			out = append(out, c)
		}
	}
	return out
}

// master is the event without a RECURRENCE-ID (the series or the single
// event), nil when the message only changes occurrences.
func master(cal *ical.Calendar) *ical.Component {
	for _, c := range vevents(cal) {
		if c.Props.Get(ical.PropRecurrenceID) == nil {
			return c
		}
	}
	return nil
}

func overrides(cal *ical.Calendar) []*ical.Component {
	var out []*ical.Component
	for _, c := range vevents(cal) {
		if c.Props.Get(ical.PropRecurrenceID) != nil {
			out = append(out, c)
		}
	}
	return out
}

// instanceKey names an event within its object: "" for the master, else
// its RECURRENCE-ID as a UTC instant (or date), so the same occurrence
// written in two zones is one.
func instanceKey(cal *ical.Calendar, c *ical.Component) string {
	p := c.Props.Get(ical.PropRecurrenceID)
	if p == nil {
		return ""
	}
	w, err := pim.At(cal, p, time.UTC)
	if err != nil {
		return strings.TrimSpace(p.Value)
	}
	if w.AllDay {
		return w.Time.Format("20060102")
	}
	return w.Time.UTC().Format("20060102T150405Z")
}

func text(c *ical.Component, name string) string {
	if p := c.Props.Get(name); p != nil {
		return strings.TrimSpace(pim.TextOf(p))
	}
	return ""
}

func seq(c *ical.Component) int {
	n, _ := strconv.Atoi(text(c, ical.PropSequence))
	return n
}

// meetingLink is the video meeting's address: Google's and Microsoft's
// own properties, URL, or the first meeting link in the text.
func meetingLink(c *ical.Component) string {
	for _, name := range []string{"X-GOOGLE-CONFERENCE", "X-MICROSOFT-SKYPETEAMSMEETINGURL", ical.PropURL} {
		if v := text(c, name); strings.HasPrefix(strings.ToLower(v), "https://") {
			return v
		}
	}
	return MeetingLinkIn(text(c, ical.PropDescription) + " " + text(c, ical.PropLocation))
}

// MeetingLinkIn is the first video meeting link (Zoom, Meet, Teams,
// Webex, Whereby, Jitsi) in any text: an invitation's description, or a
// message's own text and HTML for its "Add to calendar" suggestions.
func MeetingLinkIn(s string) string { return pim.VideoLinkIn(s) }

func iso(w pim.When) string {
	if w.AllDay {
		return w.Time.Format("2006-01-02")
	}
	return w.Time.UTC().Format("2006-01-02T15:04:05Z")
}

// summarize reads what the card shows; mine are the receiving addresses,
// lower-case.
func summarize(cal *ical.Calendar, mine map[string]bool) Summary {
	ev := master(cal)
	if ev == nil {
		if all := vevents(cal); len(all) > 0 {
			ev = all[0]
		}
	}
	s := Summary{Method: method(cal), Attendees: []Invitee{}, Occurrences: len(overrides(cal))}
	if ev == nil {
		return s
	}
	s.UID, s.Sequence = text(ev, ical.PropUID), seq(ev)
	s.Title, s.Location = text(ev, ical.PropSummary), text(ev, ical.PropLocation)
	s.Description = text(ev, ical.PropDescription)
	if r := []rune(s.Description); len(r) > 4000 {
		s.Description = string(r[:4000])
	}
	s.URL = meetingLink(ev)
	if start, end, err := pim.Span(cal, ev, time.UTC); err == nil {
		s.AllDay = start.AllDay
		s.Start = iso(start)
		if end.Time.After(start.Time) {
			s.End = iso(end)
		}
		if p := ev.Props.Get(ical.PropDateTimeStart); p != nil && !start.AllDay {
			if tz := p.Params.Get(ical.PropTimezoneID); tz != "" {
				if l := pim.LoadZone(tz); l != nil {
					s.TimeZone = l.String()
				}
			}
		}
	}
	s.RRule = text(ev, ical.PropRecurrenceRule)
	if p := ev.Props.Get(ical.PropRecurrenceID); p != nil {
		if w, err := pim.At(cal, p, time.UTC); err == nil {
			s.RecurrenceID = iso(w)
		}
	}
	s.Status = strings.ToUpper(text(ev, ical.PropStatus))
	if s.Status == "" {
		s.Status = "CONFIRMED"
	}
	if o := ev.Props.Get(ical.PropOrganizer); o != nil {
		s.Organizer = &MailPerson{Name: o.Params.Get(ical.ParamCommonName), Email: address(o)}
		s.IAmOrganizer = mine[s.Organizer.Email]
	}
	for _, p := range ev.Props[ical.PropAttendee] {
		a := Invitee{Name: p.Params.Get(ical.ParamCommonName), Email: address(&p),
			Status: strings.ToUpper(p.Params.Get(ical.ParamParticipationStatus)), Role: strings.ToUpper(p.Params.Get(ical.ParamRole))}
		if a.Status == "" {
			a.Status = "NEEDS-ACTION"
		}
		if a.Role == "" {
			a.Role = "REQ-PARTICIPANT"
		}
		a.IsMe = mine[a.Email]
		if a.IsMe {
			s.MyStatus = a.Status
		}
		s.Attendees = append(s.Attendees, a)
	}
	return s
}

// outdated says whether the copy already holds a newer version of any
// event the message carries.
func outdated(incoming, existing *ical.Calendar) bool {
	for _, e := range vevents(incoming) {
		k := instanceKey(incoming, e)
		for _, o := range vevents(existing) {
			if instanceKey(existing, o) == k && seq(o) > seq(e) {
				return true
			}
		}
	}
	return false
}

// stored is a calendar as an object to store: no METHOD (an object is not
// a message).
func stored(cal *ical.Calendar) *ical.Calendar {
	out := ical.NewCalendar()
	for k, v := range cal.Props {
		if k != ical.PropMethod {
			out.Props[k] = append([]ical.Prop(nil), v...)
		}
	}
	if out.Props.Get(ical.PropProductID) == nil {
		out.Props.SetText(ical.PropProductID, "-//Hearth//Mail//EN")
	}
	if out.Props.Get(ical.PropVersion) == nil {
		out.Props.SetText(ical.PropVersion, "2.0")
	}
	out.Children = append(out.Children, cal.Children...)
	return out
}

func copyZones(from, to *ical.Calendar) {
	have := map[string]bool{}
	for _, c := range to.Children {
		if c.Name == ical.CompTimezone {
			have[text(c, ical.PropTimezoneID)] = true
		}
	}
	for _, c := range from.Children {
		if c.Name == ical.CompTimezone && !have[text(c, ical.PropTimezoneID)] {
			to.Children = append([]*ical.Component{c}, to.Children...)
		}
	}
}

func removeEvent(cal *ical.Calendar, gone *ical.Component) {
	kept := cal.Children[:0]
	for _, c := range cal.Children {
		if c != gone {
			kept = append(kept, c)
		}
	}
	cal.Children = kept
}

// mergeRequest merges an invitation into the person's copy (nil for
// none). A message with the whole series replaces the copy; one with
// occurrences replaces just those. ok is false when the copy is newer.
func mergeRequest(incoming, existing *ical.Calendar) (*ical.Calendar, bool) {
	if existing == nil {
		return stored(incoming), true
	}
	if outdated(incoming, existing) {
		return existing, false
	}
	if master(incoming) != nil {
		return stored(incoming), true
	}
	out := stored(existing)
	copyZones(incoming, out)
	for _, occ := range overrides(incoming) {
		k := instanceKey(incoming, occ)
		for _, old := range overrides(out) {
			if instanceKey(out, old) == k {
				removeEvent(out, old)
			}
		}
		out.Children = append(out.Children, occ)
		unExclude(out, k)
	}
	return out, true
}

// answerCopy is the copy an answer from the invitation's card goes on. A
// calendar that holds the invitation already keeps its own copy, with the
// weeks since cancelled or moved and the person's reminders; only a newer
// invitation is merged in. ok is false when the copy is newer.
func answerCopy(incoming, existing *ical.Calendar) (*ical.Calendar, bool) {
	if existing == nil {
		return stored(incoming), true
	}
	if !outdated(incoming, existing) && !newer(incoming, existing) {
		return stored(existing), true
	}
	out, ok := mergeRequest(incoming, existing)
	if ok {
		keepOwnAlarms(out, existing)
	}
	return out, ok
}

// unExclude takes an occurrence that is sent again off the series' EXDATEs.
func unExclude(cal *ical.Calendar, key string) {
	m := master(cal)
	if m == nil {
		return
	}
	var keep []ical.Prop
	for _, p := range m.Props[ical.PropExceptionDates] {
		var vals []string
		for _, v := range strings.Split(p.Value, ",") {
			one := p
			one.Value = strings.TrimSpace(v)
			if w, err := pim.At(cal, &one, time.UTC); err == nil {
				k := w.Time.UTC().Format("20060102T150405Z")
				if w.AllDay {
					k = w.Time.Format("20060102")
				}
				if k == key {
					continue
				}
			}
			vals = append(vals, strings.TrimSpace(v))
		}
		if len(vals) > 0 {
			p.Value = strings.Join(vals, ",")
			keep = append(keep, p)
		}
	}
	if keep == nil {
		delete(m.Props, ical.PropExceptionDates)
	} else {
		m.Props[ical.PropExceptionDates] = keep
	}
}

// setMyStatus sets the person's answer on every event the invitation
// covered, adding them as an attendee when the invitation reached them
// through a list or a forward. It returns the address they answer as.
func setMyStatus(copy, incoming *ical.Calendar, mine map[string]bool, answer, fallback, name string) string {
	keys := map[string]bool{}
	for _, e := range vevents(incoming) {
		keys[instanceKey(incoming, e)] = true
	}
	whole := master(incoming) != nil
	as := ""
	for _, e := range vevents(copy) {
		if !whole && !keys[instanceKey(copy, e)] {
			continue
		}
		found := false
		for i := range e.Props[ical.PropAttendee] {
			p := &e.Props[ical.PropAttendee][i]
			if mine[address(p)] {
				p.Params.Set(ical.ParamParticipationStatus, answer)
				p.Params.Del(ical.ParamRSVP)
				if as == "" {
					as = address(p)
				}
				found = true
			}
		}
		if !found {
			p := ical.NewProp(ical.PropAttendee)
			p.Value = "mailto:" + fallback
			p.Params.Set(ical.ParamParticipationStatus, answer)
			if name != "" {
				p.Params.Set(ical.ParamCommonName, name)
			}
			e.Props.Add(p)
			if as == "" {
				as = fallback
			}
		}
	}
	if as == "" {
		as = fallback
	}
	return as
}

// buildReply is the REPLY for the events the invitation covered.
func buildReply(incoming *ical.Calendar, as, name, answer string, now time.Time) *ical.Calendar {
	out := ical.NewCalendar()
	out.Props.SetText(ical.PropProductID, "-//Hearth//Mail//EN")
	out.Props.SetText(ical.PropVersion, "2.0")
	out.Props.SetText(ical.PropMethod, "REPLY")
	copyZones(incoming, out)
	for _, e := range vevents(incoming) {
		r := ical.NewComponent(ical.CompEvent)
		r.Props.SetText(ical.PropUID, text(e, ical.PropUID))
		r.Props.SetDateTime(ical.PropDateTimeStamp, now.UTC())
		sq := ical.NewProp(ical.PropSequence)
		sq.Value = strconv.Itoa(seq(e))
		r.Props.Set(sq)
		for _, name := range []string{ical.PropRecurrenceID, ical.PropDateTimeStart, ical.PropDateTimeEnd, ical.PropDuration, ical.PropSummary, ical.PropOrganizer} {
			if p := e.Props.Get(name); p != nil {
				r.Props.Set(p)
			}
		}
		a := ical.NewProp(ical.PropAttendee)
		a.Value = "mailto:" + as
		a.Params.Set(ical.ParamParticipationStatus, answer)
		if name != "" {
			a.Params.Set(ical.ParamCommonName, name)
		}
		r.Props.Add(a)
		out.Children = append(out.Children, r)
	}
	return out
}

// applyCancel applies a cancellation to the copy; nil means the whole
// event goes.
func applyCancel(incoming, existing *ical.Calendar) *ical.Calendar {
	if master(incoming) != nil {
		return nil
	}
	out := stored(existing)
	m := master(out)
	for _, occ := range overrides(incoming) {
		k := instanceKey(incoming, occ)
		for _, old := range overrides(out) {
			if instanceKey(out, old) == k {
				removeEvent(out, old)
			}
		}
		if m == nil {
			continue
		}
		rid, err := pim.At(incoming, occ.Props.Get(ical.PropRecurrenceID), time.UTC)
		if err != nil {
			continue
		}
		ex := ical.NewProp(ical.PropExceptionDates)
		if rid.AllDay {
			ex.Params.Set(ical.ParamValue, "DATE")
			ex.Value = rid.Time.Format("20060102")
		} else {
			// In UTC: valid whatever zone the series is in.
			ex.Value = rid.Time.UTC().Format("20060102T150405Z")
		}
		m.Props.Add(ex)
	}
	if len(vevents(out)) == 0 {
		return nil
	}
	return out
}

// applyReply records an attendee's answer in the organizer's copy.
func applyReply(incoming, existing *ical.Calendar) (*ical.Calendar, bool) {
	out := stored(existing)
	changed := false
	for _, r := range vevents(incoming) {
		k := instanceKey(incoming, r)
		var target *ical.Component
		for _, e := range vevents(out) {
			if instanceKey(out, e) == k {
				target = e
			}
		}
		if target == nil {
			continue
		}
		for _, ans := range r.Props[ical.PropAttendee] {
			who := address(&ans)
			status := strings.ToUpper(ans.Params.Get(ical.ParamParticipationStatus))
			if status == "" {
				status = "NEEDS-ACTION"
			}
			for i := range target.Props[ical.PropAttendee] {
				p := &target.Props[ical.PropAttendee][i]
				if address(p) == who {
					p.Params.Set(ical.ParamParticipationStatus, status)
					p.Params.Del(ical.ParamRSVP)
					changed = true
				}
			}
		}
	}
	return out, changed
}
