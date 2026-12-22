package appointments

// The iCalendar text of a booking: the copy stored in the owner's
// calendar, and the iMIP message attached to the booker's mail (RFC 6047:
// METHOD:REQUEST to add or move it, CANCEL to take it out), which Gmail,
// Outlook and Apple Mail turn into their own calendar entries.

import (
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// eventParts is what one booking's event says.
type eventParts struct {
	UID        string
	Start, End time.Time
	// Zone is the page's zone. Unambiguous times use it with its
	// VTIMEZONE so the owner's calendar shows the wall times they set.
	Zone                                string
	Summary, Location, Description, URL string
	// Meeting is the booking's Talk meeting's token, on the owner's
	// stored copy only (pim.PropTalkMeeting).
	Meeting                               string
	OrganizerEmail, OrganizerName         string
	AttendeeEmail, AttendeeName, PartStat string
	Sequence                              int
	Cancelled                             bool
	// Alarm rings this many minutes before (0: none); only on the
	// owner's copy, reminders being each person's own.
	Alarm int
	// Method is the iTIP method for mail ("" for the stored copy).
	Method string
}

const prodID = "-//Hearth//Appointments//EN"

func text(c *ical.Component, name, v string) {
	if v != "" {
		c.Props.SetText(name, v)
	}
}

func raw(c *ical.Component, name, v string) *ical.Prop {
	p := ical.NewProp(name)
	p.Value = v
	c.Props.Set(p)
	return p
}

// commonName is a person's name as an iCalendar parameter can hold it: no
// double quote and no line break (RFC 5545, 3.2), which people do type.
func commonName(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, `"`, "'")), " ")
}

// calendar builds the VCALENDAR.
func (e eventParts) calendar(now time.Time) *ical.Calendar {
	cal := ical.NewCalendar()
	raw(cal.Component, ical.PropVersion, "2.0")
	raw(cal.Component, ical.PropProductID, prodID)
	if e.Method != "" {
		raw(cal.Component, ical.PropMethod, e.Method)
	}
	loc := zoneOf(e.Zone)
	// A local DTSTART or DTEND cannot identify which occurrence of a
	// repeated clock time is meant. Keep both instants in UTC so an
	// hour-long meeting never becomes a zero-length event on import.
	if loc != time.UTC && (repeatedClock(e.Start.In(loc)) || repeatedClock(e.End.In(loc))) {
		loc = time.UTC
	}
	if loc != time.UTC {
		cal.Children = append(cal.Children, pim.VTimezone(loc, e.Start.In(loc).Year()))
	}
	ev := ical.NewComponent(ical.CompEvent)
	raw(ev, ical.PropUID, e.UID)
	raw(ev, ical.PropDateTimeStamp, now.UTC().Format("20060102T150405Z"))
	when := func(name string, t time.Time) {
		if loc == time.UTC {
			raw(ev, name, t.UTC().Format("20060102T150405Z"))
			return
		}
		p := raw(ev, name, t.In(loc).Format("20060102T150405"))
		p.Params.Set(ical.ParamTimezoneID, loc.String())
	}
	when(ical.PropDateTimeStart, e.Start)
	when(ical.PropDateTimeEnd, e.End)
	raw(ev, ical.PropSequence, strconv.Itoa(e.Sequence))
	text(ev, ical.PropSummary, e.Summary)
	text(ev, ical.PropLocation, e.Location)
	text(ev, ical.PropDescription, e.Description)
	if e.URL != "" {
		raw(ev, ical.PropURL, e.URL)
	}
	if e.Meeting != "" && e.Method == "" {
		raw(ev, pim.PropTalkMeeting, e.Meeting)
	}
	if e.Cancelled {
		raw(ev, ical.PropStatus, "CANCELLED")
	} else {
		raw(ev, ical.PropStatus, "CONFIRMED")
	}
	if e.OrganizerEmail != "" {
		o := raw(ev, ical.PropOrganizer, "mailto:"+e.OrganizerEmail)
		if e.OrganizerName != "" {
			o.Params.Set(ical.ParamCommonName, commonName(e.OrganizerName))
		}
		a := ical.NewProp(ical.PropAttendee)
		a.Value = "mailto:" + e.AttendeeEmail
		a.Params.Set(ical.ParamCommonName, commonName(e.AttendeeName))
		a.Params.Set(ical.ParamRole, "REQ-PARTICIPANT")
		a.Params.Set(ical.ParamParticipationStatus, e.PartStat)
		ev.Props.Add(a)
	}
	if e.Alarm > 0 && e.Method == "" {
		al := ical.NewComponent(ical.CompAlarm)
		raw(al, ical.PropAction, "DISPLAY")
		raw(al, ical.PropTrigger, "-PT"+strconv.Itoa(e.Alarm)+"M")
		text(al, ical.PropDescription, e.Summary)
		ev.Children = append(ev.Children, al)
	}
	cal.Children = append(cal.Children, ev)
	return cal
}

// encode writes the calendar, or nil when it cannot be written (it is
// built from checked parts, so only a bug could make it fail).
func (e eventParts) encode(now time.Time) []byte {
	data, err := pim.EncodeICS(e.calendar(now))
	if err != nil {
		return nil
	}
	return data
}
