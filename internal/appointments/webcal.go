package appointments

// A booking as links that open the common web calendars with the event
// filled in, for people whose calendar takes neither the invitation in
// the mail nor the .ics file. Following one gives that calendar the title,
// the time and where to meet: the booker's own choice, so it is never
// followed for them.

import (
	"net/url"
	"strings"
	"time"

	"hearth/internal/db/store"
)

// webCalendars are the links for a booking, joined at join ("" for none)
// or by phone as dial says.
func (s *Service) webCalendars(o offer, b store.ApptBooking, join, dial string) []link {
	return calendarLinks(b.Title+" with "+ownerName(o.owner), o.rules.Location, join, dial, b.StartsAt, b.EndsAt)
}

func calendarLinks(title, where, join, dial string, start, end time.Time) []link {
	var about []string
	if join != "" {
		about = append(about, "Join: "+join)
		if where == "" {
			where = join
		}
	}
	if dial != "" {
		about = append(about, dial)
	}
	body := strings.Join(about, "\n")
	const basic = "20060102T150405Z"
	from, to := start.UTC(), end.UTC()
	google := url.Values{"action": {"TEMPLATE"}, "text": {title}, "dates": {from.Format(basic) + "/" + to.Format(basic)}, "location": {where}, "details": {body}}
	outlook := url.Values{"path": {"/calendar/action/compose"}, "rru": {"addevent"}, "subject": {title},
		"startdt": {from.Format(time.RFC3339)}, "enddt": {to.Format(time.RFC3339)}, "location": {where}, "body": {body}}
	yahoo := url.Values{"v": {"60"}, "title": {title}, "st": {from.Format(basic)}, "et": {to.Format(basic)}, "in_loc": {where}, "desc": {body}}
	return []link{
		{URL: "https://calendar.google.com/calendar/render?" + query(google), Label: "Google Calendar"},
		{URL: "https://outlook.live.com/calendar/0/action/compose?" + query(outlook), Label: "Outlook.com"},
		{URL: "https://outlook.office.com/calendar/action/compose?" + query(outlook), Label: "Microsoft 365"},
		{URL: "https://calendar.yahoo.com/?" + query(yahoo), Label: "Yahoo Calendar"},
	}
}

// query writes spaces as %20: Outlook shows a + as a plus sign.
func query(q url.Values) string { return strings.ReplaceAll(q.Encode(), "+", "%20") }
