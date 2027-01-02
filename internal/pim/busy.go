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

// Values of CLASS that keep an event from others (RFC 5545, 3.8.1.3).
const (
	ClassPrivate      = "PRIVATE"
	ClassConfidential = "CONFIDENTIAL"
)

// ClassOf is the strictest CLASS of a resource's parts: PRIVATE, else
// CONFIDENTIAL, else "". Never ask one part alone: a series made private
// keeps the changed occurrences it had, each with the CLASS of its day.
func ClassOf(cal *ical.Calendar) string {
	class := ""
	for _, c := range cal.Children {
		switch strings.ToUpper(text(c, ical.PropClass)) {
		case ClassPrivate:
			return ClassPrivate
		case ClassConfidential:
			class = ClassConfidential
		}
	}
	return class
}

// classOf is ClassOf for a stored resource, with its calendar when it has
// a class. cal is nil when its text cannot be read, and then nothing of it
// may show.
func classOf(o Object) (cal *ical.Calendar, class string) {
	if !strings.Contains(strings.ToUpper(foldedLines.Replace(o.Data)), "\nCLASS") {
		return nil, ""
	}
	cal, err := ParseICS([]byte(o.Data))
	if err != nil {
		return nil, ClassPrivate
	}
	return cal, ClassOf(cal)
}

// Class is ClassOf for a stored resource.
func (o Object) Class() string {
	_, class := classOf(o)
	return class
}

// hidden is the class of the event o when it is private or confidential in
// a calendar that is not the reader's own, else "".
func hidden(coll Collection, o Object) (cal *ical.Calendar, class string) {
	if coll.Owned || o.Component != CompEvent {
		return nil, ""
	}
	return classOf(o)
}

// Hidden says whether o's details are kept from someone reading coll: they
// may neither write over what they are not shown, nor delete it, nor take it
// elsewhere.
func Hidden(coll Collection, o Object) bool {
	_, class := hidden(coll, o)
	return class != ""
}

// Shown is o as someone reading coll is given it: as stored, or its busy
// copy when it is Hidden (every part of a series, whichever is private).
// The ETag stays the stored text's, so a change is still seen.
func Shown(coll Collection, o Object) Object {
	cal, class := hidden(coll, o)
	if class == "" {
		return o
	}
	o.Data, o.Title = "", "Busy"
	if cal != nil {
		normalize(cal)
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
