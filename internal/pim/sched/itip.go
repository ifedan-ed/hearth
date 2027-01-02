package sched

// Reading and writing iTIP (RFC 5546): who organizes, who attends, what
// changed, and the REQUEST, CANCEL and REPLY messages built from a stored
// event. Everything works on go-ical components; nothing here touches the
// database.

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// iTIP methods.
const (
	MethodRequest = "REQUEST"
	MethodCancel  = "CANCEL"
	MethodReply   = "REPLY"
)

// Participation answers (PARTSTAT).
const (
	PartNeedsAction = "NEEDS-ACTION"
	PartAccepted    = "ACCEPTED"
	PartDeclined    = "DECLINED"
	PartTentative   = "TENTATIVE"
)

const prodID = "-//Hearth//Calendar//EN"

// addr is a calendar user address as compared: "mailto:" dropped, lower
// case, trimmed. Anything else (a principal URL) is kept as it is.
func addr(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		v = v[7:]
	}
	return strings.ToLower(v)
}

// isMe says whether a calendar user address is this person: their
// account's address, their own mailbox's (pim.User.Is), or their
// principal's address (some clients write that).
func isMe(u pim.User, value string) bool {
	a := addr(value)
	if a == "" {
		return false
	}
	if u.Is(a) {
		return true
	}
	return strings.TrimSuffix(a, "/") == strings.ToLower("/remote.php/dav/principals/users/"+u.Username)
}

// items are a calendar's scheduling components (events and tasks; never
// time zones).
func items(cal *ical.Calendar) []*ical.Component {
	var out []*ical.Component
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent || c.Name == ical.CompToDo {
			out = append(out, c)
		}
	}
	return out
}

// organizerOf is the organizer's address and property, from the first
// component that names one.
func organizerOf(cal *ical.Calendar) (string, *ical.Prop) {
	for _, c := range items(cal) {
		if p := c.Props.Get(ical.PropOrganizer); p != nil {
			return addr(p.Value), p
		}
	}
	return "", nil
}

// serverSchedules says whether the server schedules for this property
// (SCHEDULE-AGENT absent or SERVER; CLIENT and NONE mean hands off).
func serverSchedules(p *ical.Prop) bool {
	a := strings.ToUpper(p.Params.Get("SCHEDULE-AGENT"))
	return a == "" || a == "SERVER"
}

// ridKey names a component within its object: "" for the master, else
// its RECURRENCE-ID as written.
func ridKey(c *ical.Component) string {
	if p := c.Props.Get(ical.PropRecurrenceID); p != nil {
		return p.Value
	}
	return ""
}

// attendeesOf maps each attendee address to its property, per component.
func attendeesOf(c *ical.Component) map[string]*ical.Prop {
	out := map[string]*ical.Prop{}
	for i := range c.Props[ical.PropAttendee] {
		p := &c.Props[ical.PropAttendee][i]
		out[addr(p.Value)] = p
	}
	return out
}

// everyAttendee is every attendee address in any component, with the
// first property seen for it (for CN and SCHEDULE-AGENT).
func everyAttendee(cal *ical.Calendar) map[string]*ical.Prop {
	out := map[string]*ical.Prop{}
	if cal == nil {
		return out
	}
	for _, c := range items(cal) {
		for a, p := range attendeesOf(c) {
			if _, ok := out[a]; !ok {
				out[a] = p
			}
		}
	}
	return out
}

// partstat is an attendee's answer in a component ("" when not invited
// to it).
func partstat(c *ical.Component, who string) string {
	p, ok := attendeesOf(c)[who]
	if !ok {
		return ""
	}
	if v := strings.ToUpper(p.Params.Get(ical.ParamParticipationStatus)); v != "" {
		return v
	}
	return PartNeedsAction
}

// sequence is a component's SEQUENCE (0 when absent).
func sequence(c *ical.Component) int {
	if p := c.Props.Get(ical.PropSequence); p != nil {
		n, _ := strconv.Atoi(strings.TrimSpace(p.Value))
		return n
	}
	return 0
}

func setSequence(c *ical.Component, n int) {
	p := ical.NewProp(ical.PropSequence)
	p.Value = strconv.Itoa(n)
	c.Props.Set(p)
}

func setStamp(c *ical.Component, t time.Time) {
	p := ical.NewProp(ical.PropDateTimeStamp)
	p.Value = t.UTC().Format("20060102T150405Z")
	c.Props.Set(p)
}

func text(c *ical.Component, name string) string {
	if p := c.Props.Get(name); p != nil {
		return pim.TextOf(p)
	}
	return ""
}

// volatile are properties that change without the event changing for its
// attendees: stamps, counters, and clients' own bookkeeping.
var volatile = map[string]bool{ical.PropDateTimeStamp: true, ical.PropLastModified: true, ical.PropSequence: true, ical.PropCreated: true}

// personal are what an attendee may change on their own copy (RFC 6638
// 3.2.2.1): how it shows for them, never what it is.
var personal = map[string]bool{ical.PropTransparency: true, ical.PropCategories: true, "COLOR": true}

// attendeeOwnParams are the attendee parameters that are the attendee's
// answer, not the organizer's data.
var attendeeOwnParams = map[string]bool{ical.ParamParticipationStatus: true, ical.ParamRSVP: true, "SCHEDULE-STATUS": true,
	"SCHEDULE-FORCE-SEND": true, "X-NUM-GUESTS": true, "X-RESPONSE-COMMENT": true}

// fingerprint is what an event says to its attendees, as one string:
// two versions with the same fingerprint need no new invitation. Every
// attendee's own answer is left out (a reply is not a change), as are
// stamps, alarms and X- properties. skipPersonal also leaves out what an
// attendee may change for themselves (TRANSP, CATEGORIES).
func fingerprint(cal *ical.Calendar, skipPersonal bool) string {
	var comps []string
	for _, c := range items(cal) {
		var lines []string
		for name, props := range c.Props {
			if volatile[name] || strings.HasPrefix(name, "X-") || (skipPersonal && personal[name]) {
				continue
			}
			for _, p := range props {
				lines = append(lines, propLine(name, p))
			}
		}
		sort.Strings(lines)
		comps = append(comps, c.Name+"|"+ridKey(c)+"|"+strings.Join(lines, "\n"))
	}
	sort.Strings(comps)
	h := sha256.Sum256([]byte(strings.Join(comps, "\n--\n")))
	return hex.EncodeToString(h[:])
}

// propLine writes a property canonically, attendees without their own
// answer parameters, organizer without scheduling parameters.
func propLine(name string, p ical.Prop) string {
	var params []string
	for k, vs := range p.Params {
		if strings.HasPrefix(k, "SCHEDULE-") || strings.HasPrefix(k, "X-") {
			continue
		}
		if name == ical.PropAttendee && attendeeOwnParams[k] {
			continue
		}
		params = append(params, k+"="+strings.Join(vs, ","))
	}
	sort.Strings(params)
	v := p.Value
	if name == ical.PropAttendee || name == ical.PropOrganizer {
		v = addr(v)
	}
	return name + ";" + strings.Join(params, ";") + ":" + v
}

// cancelled says whether the event as a whole is cancelled.
func cancelled(cal *ical.Calendar) bool {
	for _, c := range items(cal) {
		if ridKey(c) == "" && strings.EqualFold(text(c, ical.PropStatus), "CANCELLED") {
			return true
		}
	}
	return false
}

// clone copies a calendar deeply (encode and parse: go-ical shares maps
// and slices otherwise).
func clone(cal *ical.Calendar) *ical.Calendar {
	data, err := pim.EncodeICS(cal)
	if err != nil {
		return cal
	}
	c, err := pim.ParseICS(data)
	if err != nil {
		return cal
	}
	return c
}

// newCalendar is an empty VCALENDAR with the time zones of src.
func newCalendar(src *ical.Calendar, method string) *ical.Calendar {
	out := ical.NewCalendar()
	out.Props.SetText(ical.PropVersion, "2.0")
	out.Props.SetText(ical.PropProductID, prodID)
	if method != "" {
		out.Props.SetText(ical.PropMethod, method)
	}
	if src != nil {
		for _, c := range src.Children {
			if c.Name == ical.CompTimezone {
				out.Children = append(out.Children, c)
			}
		}
	}
	return out
}

// stripScheduling removes the server's own parameters (SCHEDULE-*) from
// organizer and attendees: they never travel in iTIP or into copies.
func stripScheduling(c *ical.Component) {
	for _, name := range []string{ical.PropOrganizer, ical.PropAttendee} {
		for i := range c.Props[name] {
			for k := range c.Props[name][i].Params {
				if strings.HasPrefix(k, "SCHEDULE-") {
					delete(c.Props[name][i].Params, k)
				}
			}
		}
	}
}

// stripAlarms removes reminders: they are each person's own.
func stripAlarms(c *ical.Component) {
	kept := c.Children[:0]
	for _, ch := range c.Children {
		if ch.Name != ical.CompAlarm {
			kept = append(kept, ch)
		}
	}
	c.Children = kept
}

// request is the REQUEST for one attendee: the components they are
// invited to, without alarms or scheduling parameters. An occurrence they
// were taken out of is an exception in their series (EXDATE): just left
// out, it would stay in their calendar as the series has it.
func request(src *ical.Calendar, who string) *ical.Calendar {
	cp := clone(src)
	out := newCalendar(cp, MethodRequest)
	var series *ical.Component
	var without []ical.Prop
	for _, c := range items(cp) {
		rid := c.Props.Get(ical.PropRecurrenceID)
		if _, ok := attendeesOf(c)[who]; !ok {
			if rid != nil && rid.Params.Get(ical.ParamRange) == "" {
				without = append(without, *rid)
			}
			continue
		}
		if rid == nil {
			series = c
		}
		stripAlarms(c)
		stripScheduling(c)
		out.Children = append(out.Children, c)
	}
	if series != nil {
		for _, p := range without {
			p.Name = ical.PropExceptionDates
			series.Props.Add(&p)
		}
	}
	return out
}

// cancel is the CANCEL for one attendee: each component they were in,
// cut down to what identifies it, marked cancelled, its sequence raised.
func cancel(src *ical.Calendar, who string) *ical.Calendar {
	cp := clone(src)
	out := newCalendar(cp, MethodCancel)
	for _, c := range items(cp) {
		att, ok := attendeesOf(c)[who]
		if !ok {
			continue
		}
		n := ical.NewComponent(c.Name)
		for _, name := range []string{ical.PropUID, ical.PropOrganizer, ical.PropDateTimeStart, ical.PropDateTimeEnd, ical.PropDuration,
			ical.PropRecurrenceID, ical.PropRecurrenceRule, ical.PropSummary, ical.PropLocation} {
			if p := c.Props.Get(name); p != nil {
				n.Props.Set(p)
			}
		}
		a := *att
		n.Props.Add(&a)
		n.Props.SetText(ical.PropStatus, "CANCELLED")
		setSequence(n, sequence(c)+1)
		setStamp(n, time.Now())
		stripScheduling(n)
		out.Children = append(out.Children, n)
	}
	return out
}

// reply is a REPLY from one attendee for the components given (by
// ridKey), each with just the organizer, that attendee and their answer.
func reply(src *ical.Calendar, who string, keys map[string]string) *ical.Calendar {
	cp := clone(src)
	out := newCalendar(cp, MethodReply)
	for _, c := range items(cp) {
		answer, ok := keys[ridKey(c)]
		if !ok {
			continue
		}
		n := ical.NewComponent(c.Name)
		for _, name := range []string{ical.PropUID, ical.PropOrganizer, ical.PropDateTimeStart, ical.PropDateTimeEnd, ical.PropDuration,
			ical.PropRecurrenceID, ical.PropSummary, ical.PropSequence} {
			if p := c.Props.Get(name); p != nil {
				n.Props.Set(p)
			}
		}
		if att, ok := attendeesOf(c)[who]; ok {
			a := *att
			a.Params = ical.Params{}
			for k, v := range att.Params {
				a.Params[k] = v
			}
			a.Params.Set(ical.ParamParticipationStatus, answer)
			delete(a.Params, ical.ParamRSVP)
			n.Props.Add(&a)
		}
		setStamp(n, time.Now())
		stripScheduling(n)
		out.Children = append(out.Children, n)
	}
	return out
}

// setAnswer sets an attendee's PARTSTAT in a component; false when they
// are not in it.
func setAnswer(c *ical.Component, who, answer string) bool {
	for i := range c.Props[ical.PropAttendee] {
		p := &c.Props[ical.PropAttendee][i]
		if addr(p.Value) == who {
			p.Params.Set(ical.ParamParticipationStatus, answer)
			delete(p.Params, ical.ParamRSVP)
			return true
		}
	}
	return false
}

// override finds cal's component for the occurrence a message names by
// rid, making one from the master when the object has none yet (an attendee
// answering for one occurrence of a series). The moment counts, not how it
// is written: a guest's program may name it in UTC or a zone of its own.
// nil when the series has no such occurrence. zone is that of times with
// none (nil: UTC).
func override(cal, msg *ical.Calendar, rid *ical.Prop, zone *time.Location) *ical.Component {
	if zone == nil {
		zone = time.UTC
	}
	var at pim.When
	if rid != nil {
		var err error
		if at, err = pim.At(msg, rid, zone); err != nil {
			return nil
		}
	}
	var master *ical.Component
	for _, c := range items(cal) {
		own := c.Props.Get(ical.PropRecurrenceID)
		if own == nil {
			master = c
		} else if rid != nil {
			if w, err := pim.At(cal, own, zone); err == nil && w.AllDay == at.AllDay && w.Time.Equal(at.Time) {
				return c
			}
		}
	}
	if master == nil || rid == nil {
		return master
	}
	occ, ok := occurrenceAt(cal, at, zone)
	if !ok {
		return nil
	}
	n := ical.NewComponent(master.Name)
	for name, props := range master.Props {
		switch name {
		case ical.PropRecurrenceRule, ical.PropRecurrenceDates, ical.PropExceptionDates, ical.PropDateTimeStart, ical.PropDateTimeEnd:
			continue
		}
		n.Props[name] = append([]ical.Prop(nil), props...)
		if name == ical.PropAttendee {
			// Its own copies, so answers set here do not reach the master.
			for i := range n.Props[name] {
				ps := ical.Params{}
				for k, v := range props[i].Params {
					ps[k] = append([]string(nil), v...)
				}
				n.Props[name][i].Params = ps
			}
		}
	}
	// Written as the series writes its own times, whose zones the object has.
	write := func(name string, t time.Time, as *ical.Prop) {
		w, err := pim.At(cal, as, zone)
		if err != nil {
			return
		}
		p := ical.NewProp(name)
		for k, v := range as.Params {
			p.Params[k] = append([]string(nil), v...)
		}
		switch t = t.In(w.Time.Location()); {
		case w.AllDay:
			// Where midnight is skipped it reads as an hour before.
			p.Value = t.Add(time.Hour).Format("20060102")
		case strings.HasSuffix(as.Value, "Z"):
			p.Value = t.UTC().Format("20060102T150405Z")
		default:
			p.Value = t.Format("20060102T150405")
		}
		n.Props.Set(p)
	}
	start := master.Props.Get(ical.PropDateTimeStart)
	write(ical.PropRecurrenceID, occ.RecurrenceID, start)
	write(ical.PropDateTimeStart, occ.Start, start)
	if end := master.Props.Get(ical.PropDateTimeEnd); end != nil {
		write(ical.PropDateTimeEnd, occ.End, end)
	}
	cal.Children = append(cal.Children, n)
	return n
}

// occurrenceAt is the occurrence of cal's series whose place is at.
func occurrenceAt(cal *ical.Calendar, at pim.When, zone *time.Location) (pim.Occurrence, bool) {
	occs, err := pim.OccurrencesIn(cal, zone, at.Time, at.Time.Add(time.Second), 0)
	if err != nil {
		return pim.Occurrence{}, false
	}
	for _, o := range occs {
		if o.Recurring && o.DaySlot == at.AllDay && o.RecurrenceID.Equal(at.Time) {
			return o, true
		}
	}
	return pim.Occurrence{}, false
}
