package pim

import (
	"net/url"
	"strconv"
)

// Where an event and a task open in the web app, for everything that
// links to one from elsewhere (the Copilot's sources, Home's summary of
// the day).

// EventLink opens one event in Calendar: its day, with the event open
// (Calendar reads ?event=<calendar>/<uri>/<recurrence id>, the last part
// empty for a whole series or a single event).
func EventLink(day string, calendar int64, uri, recurrence string) string {
	return "/calendar/day/" + day + "?event=" + url.QueryEscape(strconv.FormatInt(calendar, 10)+"/"+uri+"/"+recurrence)
}

// TaskLink opens one task in Tasks.
func TaskLink(list int64, uri string) string {
	return "/tasks/t/" + strconv.FormatInt(list, 10) + "/" + url.PathEscape(uri)
}
