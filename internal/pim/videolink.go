package pim

import (
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-ical"
)

// Links to video meetings held elsewhere, as people paste them into
// events and as other services' invitations carry them. Mail's invitation
// card and the Meetings page know them by one list.

// VideoLink matches the start of a link to a known video meeting service,
// without regard to case. The database knows the same list
// (hearth_video_event, migration 00273, whose index finds such events): a
// service added here needs a migration with a new function and index.
const VideoLink = `https://[\w.-]*(zoom\.us|meet\.google\.com|teams\.microsoft\.com|teams\.live\.com|webex\.com|whereby\.com|meet\.jit\.si)/`

// videoProps are the event properties that hold a link of their own:
// Google's and Microsoft's, and the event's address.
var videoProps = []string{"X-GOOGLE-CONFERENCE", "X-MICROSOFT-SKYPETEAMSMEETINGURL", ical.PropURL}

var videoLinkRe = regexp.MustCompile(`(?i)` + VideoLink + `[^\s<>"]+`)

// VideoLinkIn is the first video meeting link in a text, "" for none.
func VideoLinkIn(s string) string {
	return strings.TrimRight(videoLinkRe.FindString(s), ".,;)>")
}

// OwnVideoLink is the event's link to a video meeting of a known service,
// "" for none: any other address of an event may be a web page.
func OwnVideoLink(c *ical.Component) string {
	for _, name := range append(videoProps, ical.PropLocation, ical.PropDescription) {
		if v := VideoLinkIn(text(c, name)); v != "" {
			return v
		}
	}
	return ""
}

// NextOccurrence is a stored event's occurrence going on at a time or the
// next one after it, within about a year; cancelled ones are passed over.
func NextOccurrence(data string, zone *time.Location, at time.Time) (Occurrence, bool) {
	return pick(data, zone, at, at.AddDate(0, 0, 62), at.AddDate(0, 0, 400))
}

// OccurrenceNear is the occurrence of a stored event held around a time:
// going on then, or starting or ending within two hours of it.
func OccurrenceNear(data string, zone *time.Location, at time.Time) (Occurrence, bool) {
	return pick(data, zone, at.Add(-2*time.Hour), at.Add(2*time.Hour))
}

// pick is the first occurrence not cancelled that overlaps from and one of
// the ends, tried in turn: a long look ahead is only made when needed.
func pick(data string, zone *time.Location, from time.Time, ends ...time.Time) (Occurrence, bool) {
	cal, err := ParseICS([]byte(data))
	if err != nil {
		return Occurrence{}, false
	}
	o, err := readObject(cal, zone)
	if err != nil {
		return Occurrence{}, false
	}
	for _, to := range ends {
		for _, occ := range o.Occurrences(from, to, 0) {
			if !occ.Start.IsZero() && !strings.EqualFold(text(occ.Component, ical.PropStatus), "CANCELLED") {
				return occ, true
			}
		}
	}
	return Occurrence{}, false
}

// People are an event's organiser and attendees as it names them, and how
// me answered: "" when me is not among the attendees.
type People struct {
	Organiser   string
	IOrganise   bool
	Attendees   []string
	MyAnswer    string
	IsOrganised bool
}

// PeopleOf reads them; an address stands for whoever gave no name.
func PeopleOf(c *ical.Component, me User) People {
	name := func(p *ical.Prop) string {
		if n := strings.TrimSpace(p.Params.Get(ical.ParamCommonName)); n != "" {
			return n
		}
		return mailOf(p.Value)
	}
	var out People
	if p := c.Props.Get(ical.PropOrganizer); p != nil {
		out.IsOrganised, out.Organiser, out.IOrganise = true, name(p), me.Is(mailOf(p.Value))
	}
	for i := range c.Props[ical.PropAttendee] {
		p := &c.Props[ical.PropAttendee][i]
		if me.Is(mailOf(p.Value)) {
			if out.MyAnswer = strings.ToUpper(p.Params.Get(ical.ParamParticipationStatus)); out.MyAnswer == "" {
				out.MyAnswer = "NEEDS-ACTION"
			}
			continue
		}
		out.Attendees = append(out.Attendees, name(p))
	}
	return out
}
