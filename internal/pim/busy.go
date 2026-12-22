package pim

// What someone may see of an event that is not for them: its time and
// that its owner is busy. A calendar shared with a person shows its
// private and confidential events so, on the web (viewOf, GetEvent) and as
// the text a calendar app or an export is given; a published calendar
// shows its confidential ones so (sched, publish.go).

import (
	"strings"

	"github.com/emersion/go-ical"
)

// busyProps are the properties a busy copy keeps: when, how often and
// under which name (UID). A list of what stays, not of what goes: calendar
// apps write details in properties of their own (X-ALT-DESC, a meeting's
// link), and one nobody thought of must not show.
var busyProps = map[string]bool{
	ical.PropUID: true, ical.PropDateTimeStamp: true, ical.PropCreated: true, ical.PropLastModified: true, ical.PropSequence: true,
	ical.PropDateTimeStart: true, ical.PropDateTimeEnd: true, ical.PropDuration: true, ical.PropDue: true,
	ical.PropRecurrenceRule: true, ical.PropRecurrenceDates: true, ical.PropExceptionDates: true, ical.PropRecurrenceID: true,
	ical.PropStatus: true, ical.PropTransparency: true, ical.PropClass: true,
}

// BusyOnly takes everything out of an event (or a published calendar's
// task) but its time.
func BusyOnly(c *ical.Component) {
	for n := range c.Props {
		if !busyProps[n] {
			delete(c.Props, n)
		}
	}
	c.Children = nil
	c.Props.SetText(ical.PropSummary, "Busy")
}

// foldedLines joins a text's folded lines (RFC 5545, 3.1).
var foldedLines = strings.NewReplacer("\r\n ", "", "\r\n\t", "", "\n ", "", "\n\t", "")

// hidden parses the event o when it is private or confidential in a calendar that is
// not the reader's own; ok says whether it is. cal is nil when its text
// cannot be read, and then nothing of it may show.
func hidden(coll Collection, o Object) (cal *ical.Calendar, ok bool) {
	if coll.Owned || o.Component != CompEvent || !strings.Contains(strings.ToUpper(foldedLines.Replace(o.Data)), "\nCLASS") {
		return nil, false
	}
	cal, err := ParseICS([]byte(o.Data))
	if err != nil {
		return nil, true
	}
	for _, c := range cal.Children {
		switch strings.ToUpper(text(c, ical.PropClass)) {
		case "PRIVATE", "CONFIDENTIAL":
			return cal, true
		}
	}
	return nil, false
}

// Hidden says whether o's details are kept from someone reading coll: they
// may neither write over what they are not shown nor take it elsewhere.
func Hidden(coll Collection, o Object) bool {
	_, ok := hidden(coll, o)
	return ok
}

// Shown is o as someone reading coll is given it: as stored, or its busy
// copy when it is Hidden (every part of a series, whichever is private).
// The ETag stays the stored text's, so a change is still seen.
func Shown(coll Collection, o Object) Object {
	cal, ok := hidden(coll, o)
	if !ok {
		return o
	}
	o.Data, o.Title = "", "Busy"
	if cal != nil {
		for _, c := range cal.Children {
			if c.Name != ical.CompTimezone {
				BusyOnly(c)
			}
		}
		if data, err := EncodeICS(cal); err == nil {
			o.Data = string(data)
		}
	}
	o.Size = int32(len(o.Data))
	return o
}

// ShownAll is Shown for a list.
func ShownAll(coll Collection, objs []Object) []Object {
	for i := range objs {
		objs[i] = Shown(coll, objs[i])
	}
	return objs
}
