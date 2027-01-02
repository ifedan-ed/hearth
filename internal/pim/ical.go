package pim

// Reading iCalendar (RFC 5545): checking what a client stores, the span it
// covers, and expanding recurring events into occurrences. Times are read
// here rather than with go-ical's DateTime, which fails on any TZID that is
// not an IANA name; clients send Windows names (Outlook), Mozilla's
// prefixed ids (Thunderbird before 2020) and their own VTIMEZONE blocks.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // the zone database inside the binary (distroless has none)

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"

	"hearth/internal/fault"
)

// Calendar component names.
const (
	CompEvent    = "VEVENT"
	CompTodo     = "VTODO"
	CompJournal  = "VJOURNAL"
	CompFreeBusy = "VFREEBUSY"
	CompCard     = "VCARD"
)

// maxOccurrences bounds one expansion, so a rule like FREQ=SECONDLY cannot
// keep a request busy.
const maxOccurrences = 5000

// maxSteps bounds how far one expansion walks a rule from its start to
// reach the range asked for: a daily event from 1990 is about 13,000
// steps to today, an hourly one from last year about 9,000. Counting
// steps rather than kept occurrences means a long series is still found
// in the range asked for (it used to stop 5000 steps from its start).
const maxSteps = 200000

// maxNesting is the deepest a calendar's components may stand in each
// other: RFC 5545 has three levels (an alarm in an event in a calendar).
const maxNesting = 32

var errNesting = errors.New("not a valid iCalendar text: its parts are nested too deeply")

// tooNested says whether a text's components stand deeper in each other
// than maxNesting. It is asked before the decoder, which calls itself for
// every BEGIN: a text of nothing but BEGIN lines (a subscribed calendar's,
// a stranger's invitation) used up the stack, which ends the whole program.
// A line's name is read as the decoder reads it, over folded lines too.
func tooNested(data []byte) bool {
	depth := 0
	for len(data) > 0 {
		var name []byte
		for first := true; len(data) > 0; first = false {
			if !first {
				if data[0] != ' ' && data[0] != '\t' {
					break
				}
				data = data[1:]
			}
			line, rest, _ := bytes.Cut(data, []byte("\n"))
			data = rest
			if len(name) < len("BEGIN:") {
				line = bytes.TrimSuffix(line, []byte("\r"))
				name = append(name, line[:min(len(line), len("BEGIN:")-len(name))]...)
			}
		}
		switch i := bytes.IndexAny(name, ":;"); {
		case i < 0:
		case bytes.EqualFold(name[:i], []byte("BEGIN")):
			if depth++; depth > maxNesting {
				return true
			}
		case bytes.EqualFold(name[:i], []byte("END")):
			depth--
		}
	}
	return false
}

// maxParams is the longest a line's name and parameters may be together.
// Real ones are a few hundred bytes, a map's or a picture's a few thousand.
const maxParams = 16 << 10

var errParams = errors.New("not a valid iCalendar text: a line's parameters are too long")

// longParams says whether a line's name and parameters are longer than
// maxParams. It is asked before the decoder, which copies a parameter's
// value anew for every byte of it: a guest's name of a million letters
// kept a processor core busy for minutes, at every reading. A line's value
// (a picture, a long description) costs nothing of the kind and may be as
// long as it likes. Parameters end where the decoder ends them: at the
// first colon outside quotes that is not in a parameter's own name.
func longParams(data []byte) bool {
	const (
		name   = iota // the line's name, to ; or :
		param         // a parameter's name, to =
		value         // its value, to , or ; or :
		quoted        // its value, to the closing quote
		rest          // the line's value, to its end
	)
	in, n := name, 0
	for i := 0; i < len(data); i++ {
		c := data[i]
		if c == '\n' {
			if i+1 < len(data) && (data[i+1] == ' ' || data[i+1] == '\t') {
				i++ // folded: the same line goes on
			} else {
				in, n = name, 0
			}
			continue
		}
		if in == rest {
			end := bytes.IndexByte(data[i:], '\n')
			if end < 0 {
				return false
			}
			i += end - 1
			continue
		}
		if n++; n > maxParams {
			return true
		}
		switch {
		case in == quoted:
			if c == '"' {
				in = value
			}
		case in == value && c == '"':
			in = quoted
		case in == param:
			if c == '=' {
				in = value
			}
		case c == ';':
			in = param
		case c == ':':
			in = rest
		}
	}
	return false
}

// decodable refuses the texts the decoder must not be given.
func decodable(data []byte) error {
	if tooNested(data) {
		return errNesting
	}
	if longParams(data) {
		return errParams
	}
	return nil
}

// ParseICS reads an iCalendar text (one VCALENDAR).
func ParseICS(data []byte) (*ical.Calendar, error) {
	if err := decodable(data); err != nil {
		return nil, err
	}
	cal, err := ical.NewDecoder(bytes.NewReader(data)).Decode()
	if err != nil {
		return nil, fmt.Errorf("not a valid iCalendar text: %w", err)
	}
	return cal, nil
}

// ParseICSAll reads every VCALENDAR in a text (an .ics import may hold
// several).
func ParseICSAll(data []byte) ([]*ical.Calendar, error) {
	// Windows programs begin a text file with a byte order mark.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if err := decodable(data); err != nil {
		return nil, err
	}
	dec := ical.NewDecoder(bytes.NewReader(data))
	var out []*ical.Calendar
	for {
		cal, err := dec.Decode()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if !bytes.Contains(bytes.ToUpper(data), []byte("BEGIN:VCALENDAR")) {
				return nil, errors.New("this is not a calendar file (.ics)")
			}
			return nil, fmt.Errorf("not a valid iCalendar text: %w", err)
		}
		out = append(out, cal)
	}
	if len(out) == 0 {
		return nil, errors.New("no calendar in this file")
	}
	return out, nil
}

// CommonName is a person's name as an iCalendar parameter can hold it: no
// double quote and no line break (RFC 5545, 3.2), which people do type. An
// event with either in a name could not be written at all.
func CommonName(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, `"`, "'")), " ")
}

// EncodeICS writes a calendar back to text.
func EncodeICS(cal *ical.Calendar) ([]byte, error) {
	dropCR(cal.Component)
	var b bytes.Buffer
	if err := ical.NewEncoder(&b).Encode(cal); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// dropCR takes the CR out of every value. A browser ends a text box's lines
// with CR LF; SetText writes the LF as \n and leaves the CR, and one CR
// makes the whole calendar unwritable.
func dropCR(c *ical.Component) {
	for _, props := range c.Props {
		for i := range props {
			props[i].Value = strings.ReplaceAll(props[i].Value, "\r", "")
		}
	}
	for _, child := range c.Children {
		dropCR(child)
	}
}

// zones resolves TZIDs within one calendar: IANA names first, then the
// usual foreign spellings, then the calendar's own VTIMEZONE: the zone
// that changes its clocks as the block says (zonerules.go), else the
// block's standard offset all year.
type zones struct {
	cal      *ical.Calendar
	floating *time.Location // for times with no zone at all
	cache    map[string]*time.Location
}

func newZones(cal *ical.Calendar, floating *time.Location) *zones {
	if floating == nil {
		floating = time.UTC
	}
	return &zones{cal: cal, floating: floating, cache: map[string]*time.Location{}}
}

// Span is an event's own start and end (its first occurrence), read with
// the calendar's own time zones (Windows and Mozilla names, VTIMEZONE
// blocks), floating times taken in floating. For other packages that read
// iCalendar they did not store (invitations arriving by mail).
func Span(cal *ical.Calendar, c *ical.Component, floating *time.Location) (start, end When, err error) {
	start, end, _, err = newZones(cal, floating).span(c)
	return start, end, err
}

// At reads one date or date-time property (a RECURRENCE-ID) the same way.
func At(cal *ical.Calendar, p *ical.Prop, floating *time.Location) (When, error) {
	return newZones(cal, floating).at(p)
}

// LoadZone finds a zone by a TZID as clients write them, or nil.
func LoadZone(tzid string) *time.Location {
	tzid = strings.TrimSpace(strings.Trim(tzid, `"`))
	if tzid == "" {
		return nil
	}
	if l, err := time.LoadLocation(tzid); err == nil {
		return l
	}
	// "/mozilla.org/20050126_1/Europe/Berlin", "/citadel.org/.../Europe/Berlin"
	if strings.HasPrefix(tzid, "/") {
		parts := strings.Split(strings.Trim(tzid, "/"), "/")
		for i := range parts {
			if l, err := time.LoadLocation(strings.Join(parts[i:], "/")); err == nil {
				return l
			}
		}
	}
	if iana, ok := windowsZones[tzid]; ok {
		if l, err := time.LoadLocation(iana); err == nil {
			return l
		}
	}
	return nil
}

func (z *zones) get(tzid string) *time.Location {
	if l, ok := z.cache[tzid]; ok {
		return l
	}
	l := LoadZone(tzid)
	if l == nil {
		l = z.fromVTimezone(tzid)
	}
	if l == nil {
		l = z.floating
	}
	z.cache[tzid] = l
	return l
}

// fromVTimezone reads the calendar's VTIMEZONE of that id: its
// X-LIC-LOCATION when that is a real name, else the zone with its clock
// changes, else its STANDARD offset.
func (z *zones) fromVTimezone(tzid string) *time.Location {
	if z.cal == nil {
		return nil
	}
	for _, c := range z.cal.Children {
		if c.Name != ical.CompTimezone || c.Props.Get(ical.PropTimezoneID) == nil || c.Props.Get(ical.PropTimezoneID).Value != tzid {
			continue
		}
		if p := c.Props.Get("X-LIC-LOCATION"); p != nil {
			if l := LoadZone(p.Value); l != nil {
				return l
			}
		}
		if l := zoneByRules(c); l != nil {
			return l
		}
		for _, sub := range c.Children {
			if sub.Name != "STANDARD" {
				continue
			}
			if p := sub.Props.Get("TZOFFSETTO"); p != nil {
				if off, ok := parseOffset(p.Value); ok {
					return time.FixedZone(tzid, off)
				}
			}
		}
	}
	return nil
}

// parseOffset reads "+0100", "-0530" or "+013000" as seconds east of UTC.
func parseOffset(s string) (int, bool) {
	if len(s) != 5 && len(s) != 7 {
		return 0, false
	}
	sign := 1
	switch s[0] {
	case '-':
		sign = -1
	case '+':
	default:
		return 0, false
	}
	n := 0
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	h, m, sec := 0, 0, 0
	if len(s) == 5 {
		h, m = n/100, n%100
	} else {
		h, m, sec = n/10000, n/100%100, n%100
	}
	return sign * (h*3600 + m*60 + sec), true
}

// When is a DTSTART-like value: the instant, and whether it is a date
// (all day), in which case the instant is midnight in the zone used.
type When struct {
	Time   time.Time
	AllDay bool
	// Floating: no zone given (local time wherever one is).
	Floating bool
}

const (
	fmtDate     = "20060102"
	fmtDateTime = "20060102T150405"
	fmtUTC      = "20060102T150405Z"
)

// at reads one date or date-time property.
func (z *zones) at(p *ical.Prop) (When, error) {
	if p == nil {
		return When{}, errors.New("missing")
	}
	v := strings.TrimSpace(p.Value)
	// A list (EXDATE, RDATE) is read by atList; here take the first.
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return z.parse(v, p.Params.Get("VALUE"), p.Params.Get(ical.PropTimezoneID))
}

func (z *zones) parse(v, valueType, tzid string) (When, error) {
	switch {
	case valueType == "DATE" || len(v) == len(fmtDate):
		t, err := time.ParseInLocation(fmtDate, v, z.dateLoc(tzid))
		return When{Time: t, AllDay: true, Floating: tzid == ""}, err
	case strings.HasSuffix(v, "Z"):
		t, err := time.Parse(fmtUTC, v)
		return When{Time: t}, err
	case tzid != "":
		t, err := time.ParseInLocation(fmtDateTime, v, z.get(tzid))
		return When{Time: t}, err
	default:
		t, err := time.ParseInLocation(fmtDateTime, v, z.floating)
		return When{Time: t, Floating: true}, err
	}
}

func (z *zones) dateLoc(tzid string) *time.Location {
	if tzid != "" {
		return z.get(tzid)
	}
	return z.floating
}

// dateText writes the day of an all-day moment. Where the clocks go forward
// at midnight (Chile) that day's midnight is read as 23:00 the day before.
func dateText(t time.Time, layout string) string { return t.Add(time.Hour).Format(layout) }

// atList reads every value of every property of this name (EXDATE, RDATE
// may hold several, comma-separated, and repeat).
func (z *zones) atList(c *ical.Component, name string) ([]When, error) {
	var out []When
	for _, p := range c.Props[name] {
		if p.Params.Get("VALUE") == "PERIOD" {
			// RDATE periods: their starts are the occurrences.
			for _, part := range strings.Split(p.Value, ",") {
				start, _, _ := strings.Cut(part, "/")
				w, err := z.parse(strings.TrimSpace(start), "", p.Params.Get(ical.PropTimezoneID))
				if err != nil {
					return nil, fmt.Errorf("%s: %w", name, err)
				}
				out = append(out, w)
			}
			continue
		}
		for _, v := range strings.Split(p.Value, ",") {
			w, err := z.parse(strings.TrimSpace(v), p.Params.Get("VALUE"), p.Params.Get(ical.PropTimezoneID))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			out = append(out, w)
		}
	}
	return out, nil
}

// span is a component's own start and end (its first occurrence).
func (z *zones) span(c *ical.Component) (start, end When, ok bool, err error) {
	switch c.Name {
	case ical.CompEvent:
		start, err = z.at(c.Props.Get(ical.PropDateTimeStart))
		if err != nil {
			return start, end, false, fmt.Errorf("DTSTART: %w", err)
		}
		if p := c.Props.Get(ical.PropDateTimeEnd); p != nil {
			end, err = z.at(p)
			if err != nil {
				return start, end, false, fmt.Errorf("DTEND: %w", err)
			}
		} else if p := c.Props.Get(ical.PropDuration); p != nil {
			d, derr := p.Duration()
			if derr != nil {
				return start, end, false, fmt.Errorf("DURATION: %w", derr)
			}
			end = When{Time: addDuration(start.Time, d, start.AllDay), AllDay: start.AllDay, Floating: start.Floating}
		} else if start.AllDay {
			end = When{Time: start.Time.AddDate(0, 0, 1), AllDay: true, Floating: start.Floating}
		} else {
			end = start
		}
		if end.Time.Before(start.Time) {
			return start, end, false, errors.New("the event ends before it starts")
		}
		return start, end, true, nil
	case ical.CompToDo:
		// RFC 4791 9.9: a task spans DTSTART..DUE (or +DURATION), or the
		// one it has; with neither it is in every range.
		sp, dp := c.Props.Get(ical.PropDateTimeStart), c.Props.Get(ical.PropDue)
		if sp == nil && dp == nil {
			return start, end, false, nil
		}
		if sp != nil {
			if start, err = z.at(sp); err != nil {
				return start, end, false, fmt.Errorf("DTSTART: %w", err)
			}
		}
		if dp != nil {
			if end, err = z.at(dp); err != nil {
				return start, end, false, fmt.Errorf("DUE: %w", err)
			}
		} else if p := c.Props.Get(ical.PropDuration); p != nil && sp != nil {
			if d, derr := p.Duration(); derr == nil {
				end = When{Time: addDuration(start.Time, d, start.AllDay), AllDay: start.AllDay}
			}
		}
		if sp == nil {
			start = end
		}
		if end.Time.IsZero() {
			end = start
		}
		return start, end, true, nil
	case ical.CompJournal:
		sp := c.Props.Get(ical.PropDateTimeStart)
		if sp == nil {
			return start, end, false, nil
		}
		if start, err = z.at(sp); err != nil {
			return start, end, false, fmt.Errorf("DTSTART: %w", err)
		}
		end = start
		if start.AllDay {
			end.Time = start.Time.AddDate(0, 0, 1)
		}
		return start, end, true, nil
	}
	return start, end, false, nil
}

// addDuration adds an iCalendar duration; whole days on all-day values
// count calendar days (DST-safe).
func addDuration(t time.Time, d time.Duration, allDay bool) time.Time {
	if allDay && d%(24*time.Hour) == 0 {
		return t.AddDate(0, 0, int(d/(24*time.Hour)))
	}
	return t.Add(d)
}

// Occurrence is one instance of an event or task.
type Occurrence struct {
	Start, End time.Time
	AllDay     bool
	// RecurrenceID is the occurrence's original start (empty for a
	// one-off), as RECURRENCE-ID writes it.
	RecurrenceID time.Time
	// DaySlot: RecurrenceID is a date. A changed occurrence keeps the
	// kind of its place in the series, whatever it is itself.
	DaySlot   bool
	Recurring bool
	// Component is the master or, for a changed occurrence, its override.
	Component *ical.Component
}

// object is one stored calendar resource, read: its master (if any) and
// its overrides, all with one UID.
type object struct {
	cal       *ical.Calendar
	z         *zones
	kind      string
	uid       string
	master    *ical.Component
	overrides []*ical.Component
	// once: the master has a rule that is not followed (unwalkable).
	once bool
}

// invalid is a resource a CalDAV or CardDAV server must refuse
// (RFC 4791 5.3.2.1, RFC 6352 6.3.2.1).
func invalid(format string, a ...any) error { return &Invalid{Reason: fmt.Sprintf(format, a...)} }

// readObject checks a stored calendar resource: one kind of component,
// one UID, a master at most once, overrides with RECURRENCE-ID.
func readObject(cal *ical.Calendar, floating *time.Location) (*object, error) {
	o := &object{cal: cal, z: newZones(cal, floating)}
	if cal.Name != ical.CompCalendar {
		return nil, invalid("not a VCALENDAR")
	}
	for _, c := range cal.Children {
		switch c.Name {
		case ical.CompTimezone:
			continue
		case ical.CompEvent, ical.CompToDo, ical.CompJournal, ical.CompFreeBusy:
		default:
			if strings.HasPrefix(c.Name, "X-") {
				continue
			}
			return nil, invalid("%s is not something a calendar holds", c.Name)
		}
		if o.kind == "" {
			o.kind = c.Name
		} else if o.kind != c.Name {
			return nil, invalid("one resource holds one kind of component (%s and %s here)", o.kind, c.Name)
		}
		up := c.Props.Get(ical.PropUID)
		if up == nil || strings.TrimSpace(up.Value) == "" {
			return nil, invalid("%s has no UID", c.Name)
		}
		if o.uid == "" {
			o.uid = up.Value
		} else if o.uid != up.Value {
			return nil, invalid("one resource holds one UID (%q and %q here)", o.uid, up.Value)
		}
		if c.Props.Get(ical.PropRecurrenceID) != nil {
			o.overrides = append(o.overrides, c)
		} else {
			if o.master != nil {
				return nil, invalid("two components without RECURRENCE-ID")
			}
			o.master = c
		}
	}
	if o.kind == "" {
		return nil, invalid("the calendar holds no event, task or journal")
	}
	if o.kind == CompEvent {
		for _, c := range append([]*ical.Component{o.master}, o.overrides...) {
			if c == nil {
				continue
			}
			if c.Props.Get(ical.PropDateTimeStart) == nil {
				return nil, invalid("an event needs DTSTART")
			}
			if c.Props.Get(ical.PropDateTimeEnd) != nil && c.Props.Get(ical.PropDuration) != nil {
				return nil, invalid("an event has DTEND or DURATION, not both")
			}
			if _, _, _, err := o.z.span(c); err != nil {
				return nil, invalid("%s", err.Error())
			}
		}
	}
	if o.master != nil {
		_, err := o.rule()
		var no unwalkable
		if errors.As(err, &no) {
			// The event is kept, and takes place once, at its own start:
			// everywhere alike, as everything reads events here. Its stored
			// text stays as it came until somebody changes it in Hearth.
			o.once = true
		} else if err != nil {
			return nil, invalid("RRULE: %s", err.Error())
		}
	}
	return o, nil
}

// rule is the master's recurrence set, or nil for a one-off.
func (o *object) rule() (*rrule.Set, error) {
	if o.once {
		return nil, nil
	}
	m := o.master
	if m == nil || (m.Props.Get(ical.PropRecurrenceRule) == nil && m.Props.Get(ical.PropRecurrenceDates) == nil) {
		return nil, nil
	}
	start, _, ok, err := o.z.span(m)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	set := &rrule.Set{}
	set.DTStart(start.Time)
	if p := m.Props.Get(ical.PropRecurrenceRule); p != nil {
		opt, err := ruleOptions(p.Value, start)
		if err != nil {
			return nil, err
		}
		opt.Dtstart = start.Time
		r, err := rrule.NewRRule(*opt)
		if err != nil {
			return nil, err
		}
		set.RRule(r)
	}
	rd, err := o.z.atList(m, ical.PropRecurrenceDates)
	if err != nil {
		return nil, err
	}
	for _, w := range rd {
		set.RDate(w.Time)
	}
	ex, err := o.z.atList(m, ical.PropExceptionDates)
	if err != nil {
		return nil, err
	}
	for _, w := range ex {
		set.ExDate(w.Time)
	}
	return set, nil
}

// ruleOptions reads the rule of a series that starts at start. UNTIL is of
// the start's kind (RFC 5545 3.3.10); where a program wrote the other kind,
// the day it names is the last one, and whole.
func ruleOptions(value string, start When) (*rrule.ROption, error) {
	loc := start.Time.Location()
	opt, err := rrule.StrToROptionInLocation(value, loc)
	if err != nil {
		return nil, err
	}
	if err := walkable(opt, start.Time); err != nil {
		return nil, err
	}
	if opt.Until.IsZero() {
		return opt, nil
	}
	for _, part := range strings.Split(strings.ToUpper(value), ";") {
		until, ok := strings.CutPrefix(part, "UNTIL=")
		if !ok || !start.AllDay && len(until) != len(fmtDate) || len(until) < len(fmtDate) {
			continue
		}
		day, err := time.ParseInLocation(fmtDate, until[:len(fmtDate)], loc)
		if err != nil {
			return nil, err
		}
		opt.Until = day.AddDate(0, 0, 1).Add(-time.Second)
	}
	return opt, nil
}

// maxInterval is the longest INTERVAL, far past any real one: added to a
// year it ends the walk, and a greater one runs over and never does.
const maxInterval = 1 << 31

// dropUnfollowed takes a rule that is not followed out of the event, for
// the editor to show and save what the calendar shows.
func (o *object) dropUnfollowed() {
	if !o.once {
		return
	}
	for _, n := range []string{ical.PropRecurrenceRule, ical.PropRecurrenceDates, ical.PropExceptionDates} {
		o.master.Props.Del(n)
	}
	o.once = false
}

// errUnfollowed refuses such a rule in the editor, where nothing is lost.
var errUnfollowed = fault.Invalid("rrule", "Hearth cannot follow this repeat rule. Choose another under Repeat.")

// unwalkable is why a well-formed rule is not followed. Its event or task
// does not repeat (readObject).
type unwalkable string

func (u unwalkable) Error() string { return string(u) }

// walkable refuses, as unwalkable, a rule rrule-go cannot walk from start
// to its end.
//
// BYSETPOS on a rule of a day or less: its sets hold one day, so a position
// past what that day holds never matches, and rrule-go then walks the rule
// step by step (each second, for SECONDLY) up to the year 9999 inside one
// call of its iterator, which no step count or context can stop: one stored
// event kept a core busy for good (decisions.md, "Security review B").
// Calendars use BYSETPOS on weeks, months and years ("the last weekday of
// the month"), which stay allowed.
//
// An hourly rule or a more frequent one steps on, inside one call, until
// it meets an hour, minute and second the rule names. Where its interval
// never brings it to one (every 24 hours from 04:00, at 5 o'clock) it steps
// for ever. Its steps come round within a day, so
// every time of the day they reach is asked.
func walkable(opt *rrule.ROption, start time.Time) error {
	if opt.Interval > maxInterval {
		return unwalkable("INTERVAL is too long")
	}
	if len(opt.Bysetpos) > 0 && opt.Freq >= rrule.DAILY {
		return unwalkable("BYSETPOS is not supported on a daily or more frequent rule")
	}
	if err := inTables(opt); err != nil {
		return err
	}
	unit := map[rrule.Frequency]int{rrule.HOURLY: 3600, rrule.MINUTELY: 60, rrule.SECONDLY: 1}[opt.Freq]
	byHour, byMinute, bySecond := opt.Byhour, opt.Byminute, opt.Bysecond
	switch opt.Freq {
	case rrule.HOURLY:
		// An hourly rule's minutes and seconds are laid out within its
		// hour, a rule of minutes' seconds within its minute.
		byMinute, bySecond = nil, nil
	case rrule.MINUTELY:
		bySecond = nil
	case rrule.SECONDLY:
	default:
		return nil
	}
	if len(byHour) == 0 && len(byMinute) == 0 && len(bySecond) == 0 {
		return nil
	}
	const day = 24 * 3600
	h, m, s := start.Clock()
	first := h*3600 + m*60 + s
	step := max(opt.Interval, 1) % (day / unit) * unit
	named := func(list []int, v int) bool { return len(list) == 0 || slices.Contains(list, v) }
	for at := first; ; {
		if named(byHour, at/3600) && named(byMinute, at/60%60) && named(bySecond, at%60) {
			return nil
		}
		if at = (at + step) % day; at == first {
			return unwalkable("the times of the day it names are never reached at its interval")
		}
	}
}

// inTables refuses the numbers rrule-go looks up past the end of its tables
// of a year, which is a panic: a weekday's sixth or later place in a month,
// and a day too far from Easter to be in Easter's year.
func inTables(opt *rrule.ROption) error {
	if opt.Freq == rrule.MONTHLY || opt.Freq == rrule.YEARLY && len(opt.Bymonth) > 0 {
		for i := range opt.Byweekday {
			if n := opt.Byweekday[i].N(); n < -5 || n > 5 {
				return unwalkable("a month has no weekday more than five times")
			}
		}
	}
	for _, n := range opt.Byeaster {
		if n < -80 || n > 80 {
			return unwalkable("BYEASTER is too far from Easter")
		}
	}
	return nil
}

// infinite says whether the master repeats for ever.
func (o *object) infinite() bool {
	if o.master == nil {
		return false
	}
	p := o.master.Props.Get(ical.PropRecurrenceRule)
	if p == nil {
		return false
	}
	v := strings.ToUpper(p.Value)
	return !strings.Contains(v, "COUNT=") && !strings.Contains(v, "UNTIL=")
}

// overrideKey is how an override and its original occurrence meet: the
// RECURRENCE-ID instant (UTC, to the second).
func (o *object) overrideKey(c *ical.Component) (time.Time, bool) {
	w, ok := o.slot(c)
	return w.Time.UTC(), ok
}

// slot is an override's RECURRENCE-ID as written: a moment or a date.
func (o *object) slot(c *ical.Component) (When, bool) {
	w, err := o.z.at(c.Props.Get(ical.PropRecurrenceID))
	return w, err == nil
}

// Occurrences are the instances that overlap [from, to), at most limit
// (0: maxOccurrences), in start order. A one-off is one occurrence.
func (o *object) Occurrences(from, to time.Time, limit int) []Occurrence {
	if limit <= 0 || limit > maxOccurrences {
		limit = maxOccurrences
	}
	overlaps := func(s, e time.Time) bool {
		if e.Equal(s) {
			// A zero-length occurrence is "in" a range it starts in.
			return !s.Before(from) && s.Before(to)
		}
		return s.Before(to) && e.After(from)
	}
	var out []Occurrence
	add := func(c *ical.Component, slot When, recurring bool) {
		s, e, ok, err := o.z.span(c)
		if err != nil {
			return
		}
		if !ok {
			// A task with no dates is in every range.
			out = append(out, Occurrence{Component: c, RecurrenceID: slot.Time, DaySlot: slot.AllDay, Recurring: recurring})
			return
		}
		if overlaps(s.Time, e.Time) {
			out = append(out, Occurrence{Start: s.Time, End: e.Time, AllDay: s.AllDay, Component: c, RecurrenceID: slot.Time, DaySlot: slot.AllDay, Recurring: recurring})
		}
	}
	over := map[time.Time]*ical.Component{}
	for _, c := range o.overrides {
		if k, ok := o.overrideKey(c); ok {
			over[k] = c
		}
	}
	set, _ := o.rule()
	if o.master == nil || set == nil {
		if o.master != nil {
			// A changed occurrence in its place (its rule is not followed)
			// stands for it.
			if s, _, ok, _ := o.z.span(o.master); !ok || over[s.Time.UTC()] == nil {
				add(o.master, When{}, false)
			}
		}
		// Overrides without a recurring master (an attendee invited to one
		// occurrence) stand on their own.
		for _, c := range o.overrides {
			slot, _ := o.slot(c)
			add(c, slot, true)
		}
		sortOcc(out)
		return trim(out, limit)
	}
	ms, me, _, _ := o.z.span(o.master)
	dur := me.Time.Sub(ms.Time)
	allDayDays := 0
	if ms.AllDay {
		allDayDays = int((dur + 12*time.Hour) / (24 * time.Hour))
	}
	// Occurrences starting before `from` may still overlap it: look back
	// by the event's length. Overrides may move anywhere, so they are
	// checked on their own below.
	it := set.Iterator()
	seen := map[time.Time]bool{}
	for n := 0; n < maxSteps; n++ {
		t, ok := it()
		if !ok {
			break
		}
		end := t.Add(dur)
		if ms.AllDay {
			end = t.AddDate(0, 0, allDayDays)
		}
		if !t.Before(to) {
			break
		}
		key := t.UTC()
		seen[key] = true
		if c, ok := over[key]; ok {
			slot, _ := o.slot(c)
			add(c, slot, true)
			continue
		}
		if end.After(from) || (end.Equal(t) && !t.Before(from)) {
			out = append(out, Occurrence{Start: t, End: end, AllDay: ms.AllDay, Component: o.master, RecurrenceID: t, DaySlot: ms.AllDay, Recurring: true})
		}
		if len(out) >= limit {
			break
		}
	}
	// Overrides whose original occurrence lies outside the loop's reach
	// (moved into the range from elsewhere).
	for k, c := range over {
		if !seen[k] {
			slot, _ := o.slot(c)
			add(c, slot, true)
		}
	}
	sortOcc(out)
	return trim(out, limit)
}

func sortOcc(o []Occurrence) {
	sort.SliceStable(o, func(i, j int) bool { return o[i].Start.Before(o[j].Start) })
}

func trim(o []Occurrence, n int) []Occurrence {
	if len(o) > n {
		return o[:n]
	}
	return o
}

// bounds is the whole span the object covers, for the stored index: nil
// start or end means open on that side.
func (o *object) bounds() (first, last *time.Time) {
	var lo, hi time.Time
	open := false
	consider := func(s, e time.Time) {
		if lo.IsZero() || s.Before(lo) {
			lo = s
		}
		if hi.IsZero() || e.After(hi) {
			hi = e
		}
	}
	for _, c := range append([]*ical.Component{o.master}, o.overrides...) {
		if c == nil {
			continue
		}
		s, e, ok, err := o.z.span(c)
		if err != nil || !ok {
			if c.Name == ical.CompToDo || c.Name == ical.CompJournal {
				open = true // dateless: matches every range
			}
			continue
		}
		consider(s.Time, e.Time)
	}
	if open {
		return nil, nil
	}
	if o.master != nil {
		if set, _ := o.rule(); set != nil {
			if o.infinite() {
				if lo.IsZero() {
					return nil, nil
				}
				l := lo
				return &l, nil
			}
			occ := o.Occurrences(time.Time{}.Add(1), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), maxOccurrences)
			for _, x := range occ {
				if !x.Start.IsZero() {
					consider(x.Start, x.End)
				}
			}
			if len(occ) == maxOccurrences {
				// It goes on past what was counted: open at the end.
				l := lo.Add(-14 * time.Hour)
				return &l, nil
			}
		}
	}
	if lo.IsZero() {
		return nil, nil
	}
	// Floating and all-day times are local wherever the reader is: widen by
	// the largest offsets so no zone's query misses them.
	l, h := lo.Add(-14*time.Hour), hi.Add(14*time.Hour)
	return &l, &h
}

// texts are what search reads for an event or task.
func (o *object) texts() (title, search string) {
	c := o.master
	if c == nil && len(o.overrides) > 0 {
		c = o.overrides[0]
	}
	if c == nil {
		return "", ""
	}
	get := func(n string) string { return text(c, n) }
	title = get(ical.PropSummary)
	parts := []string{title, get(ical.PropLocation), get(ical.PropDescription), get(ical.PropCategories)}
	for _, a := range c.Props[ical.PropAttendee] {
		parts = append(parts, strings.TrimPrefix(strings.ToLower(a.Value), "mailto:"), a.Params.Get(ical.ParamCommonName))
	}
	return title, strings.ToLower(strings.Join(nonEmpty(parts), " "))
}

func nonEmpty(xs []string) []string {
	out := xs[:0]
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			out = append(out, x)
		}
	}
	return out
}
