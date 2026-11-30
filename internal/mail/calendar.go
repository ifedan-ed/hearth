package mail

import (
	"bytes"
	htmltemplate "html/template"
	texttemplate "text/template"
)

// Event is what a calendar mail says about an event: an invitation, an
// update, a cancellation, a reply or a reminder.
type Event struct {
	// Kind: "request" (new), "update", "cancel", "reply", "reminder".
	Kind string
	// From is who it is from (the organizer, or the attendee replying);
	// FromEmail becomes Reply-To.
	From      string
	FromEmail string
	Title     string
	// When is the time in words, in the reader's zone where known
	// ("Tuesday 1 December 2026, 09:00 to 10:00 (Europe/Berlin)").
	When        string
	Location    string
	Description string
	// Answer, for a reply: "accepted", "declined", "tentatively accepted".
	Answer string
	// Accept, Tentative and Decline are answer links (external attendees).
	Accept, Tentative, Decline string
	// Link opens the event in Hearth (local readers).
	Link string
	// Calendar is the iCalendar text attached; Method its iTIP method.
	Calendar []byte
	Method   string
}

var eventText = texttemplate.Must(texttemplate.New("t").Parse(`{{if eq .Kind "request"}}{{.From}} invites you to "{{.Title}}".
{{else if eq .Kind "update"}}{{.From}} changed "{{.Title}}".
{{else if eq .Kind "cancel"}}{{.From}} cancelled "{{.Title}}".
{{else if eq .Kind "reply"}}{{.From}} {{.Answer}} "{{.Title}}".
{{else}}Reminder: "{{.Title}}".
{{end}}
When: {{.When}}
{{if .Location}}Where: {{.Location}}
{{end}}{{if .Description}}
{{.Description}}
{{end}}{{if .Accept}}
Accept: {{.Accept}}
Maybe: {{.Tentative}}
Decline: {{.Decline}}
{{end}}{{if .Link}}
Open it: {{.Link}}
{{end}}
--
Sent by Hearth
`))

var eventHTML = htmltemplate.Must(htmltemplate.New("h").Parse(`<!doctype html>
<html><body style="font-family:system-ui,sans-serif;color:#1f1b16;line-height:1.5">
<p>{{if eq .Kind "request"}}{{.From}} invites you to <b>{{.Title}}</b>.{{else if eq .Kind "update"}}{{.From}} changed <b>{{.Title}}</b>.{{else if eq .Kind "cancel"}}{{.From}} cancelled <b>{{.Title}}</b>.{{else if eq .Kind "reply"}}{{.From}} {{.Answer}} <b>{{.Title}}</b>.{{else}}Reminder: <b>{{.Title}}</b>{{end}}</p>
<table style="border-collapse:collapse">
<tr><td style="color:#6d655b;padding:2px 12px 2px 0">When</td><td>{{.When}}</td></tr>
{{if .Location}}<tr><td style="color:#6d655b;padding:2px 12px 2px 0">Where</td><td>{{.Location}}</td></tr>{{end}}
</table>
{{if .Description}}<p style="white-space:pre-wrap;border-left:3px solid #e4dfd7;padding-left:10px">{{.Description}}</p>{{end}}
{{if .Accept}}<p>
<a href="{{.Accept}}" style="display:inline-block;background:#0070ad;color:#fff;padding:9px 14px;border-radius:7px;text-decoration:none">Accept</a>
<a href="{{.Tentative}}" style="display:inline-block;border:1px solid #0070ad;color:#0070ad;padding:8px 14px;border-radius:7px;text-decoration:none">Maybe</a>
<a href="{{.Decline}}" style="display:inline-block;border:1px solid #6d655b;color:#1f1b16;padding:8px 14px;border-radius:7px;text-decoration:none">Decline</a>
</p>{{end}}
{{if .Link}}<p><a href="{{.Link}}">Open it in Hearth</a></p>{{end}}
<p style="color:#6d655b;font-size:13px">Sent by Hearth</p>
</body></html>
`))

// EventMessage writes a calendar mail to to.
func EventMessage(to string, e Event) (Message, error) {
	var t, h bytes.Buffer
	if err := eventText.Execute(&t, e); err != nil {
		return Message{}, err
	}
	if err := eventHTML.Execute(&h, e); err != nil {
		return Message{}, err
	}
	var subject string
	switch e.Kind {
	case "request":
		subject = "Invitation: " + e.Title
	case "update":
		subject = "Changed: " + e.Title
	case "cancel":
		subject = "Cancelled: " + e.Title
	case "reply":
		subject = e.From + " " + e.Answer + ": " + e.Title
	default:
		subject = "Reminder: " + e.Title
	}
	return Message{To: to, Subject: subject, Text: t.String(), HTML: h.String(), ReplyTo: e.FromEmail, Calendar: e.Calendar, Method: e.Method}, nil
}
