package sched

// The few public pages this package serves itself (answering an
// invitation, a published calendar): plain server-rendered HTML with one
// stylesheet from Hearth, so they work under the strict content policy
// (no inline script or style) and without the web app.

import (
	"context"
	_ "embed"
	"html/template"
	"net/http"
)

//go:embed pages.css
var pagesCSS []byte

var pageTmpl = template.Must(template.New("p").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · Hearth Suite</title><link rel="stylesheet" href="/p/sched.css"><meta name="robots" content="noindex"></head>
<body><main>
<p class="brand">{{.Site}}</p>
<h1>{{.Title}}</h1>
{{if .When}}<dl><dt>When</dt><dd>{{.When}}</dd>{{if .Location}}<dt>Where</dt><dd>{{.Location}}</dd>{{end}}{{if .Organizer}}<dt>From</dt><dd>{{.Organizer}}</dd>{{end}}</dl>{{end}}
{{if .Message}}<p class="msg">{{.Message}}</p>{{end}}
{{if and .Action (not .Done)}}{{if .Current}}<p>Your answer so far: <b>{{.Current}}</b></p>{{end}}
<form method="post" action="{{.Action}}">
<button name="answer" value="accept"{{if eq .Pick "accept"}} class="primary" autofocus{{end}}>Accept</button>
<button name="answer" value="tentative"{{if eq .Pick "tentative"}} class="primary" autofocus{{end}}>Maybe</button>
<button name="answer" value="decline"{{if eq .Pick "decline"}} class="primary" autofocus{{end}}>Decline</button>
</form>{{end}}
{{if .Events}}<p class="sub"><a class="button primary" href="{{.Webcal}}">Subscribe</a> <a class="button" href="{{.ICS}}">Download</a></p>
{{with .Zone}}<p class="muted">Times in {{.}}</p>{{end}}
{{range .Events}}<section class="day"><h2>{{.Day}}</h2><ul>{{range .Items}}<li><span class="time">{{.Time}}</span> <span>{{.Title}}{{if .Location}}<span class="where"> · {{.Location}}</span>{{end}}</span></li>{{end}}</ul></section>{{end}}
{{else if .Webcal}}<p class="sub"><a class="button primary" href="{{.Webcal}}">Subscribe</a> <a class="button" href="{{.ICS}}">Download</a></p><p class="muted">Nothing in the next three months.</p>{{end}}
</main></body></html>
`))

// pageData is what a page shows.
type pageData struct {
	// Site is the instance's name.
	Site                                      string
	Title, When, Location, Organizer, Message string
	// Answer pages: the form's address, the answer so far, the one the
	// link suggested, and whether it was just given.
	Action, Current, Pick string
	Done                  bool
	// Published calendars.
	Events []dayGroup
	// Zone names the time zone of the events' times.
	Zone string
	// Webcal is built here from the server's own address (html/template
	// would otherwise refuse the webcal: scheme).
	Webcal template.URL
	ICS    string
}

type dayGroup struct {
	Day   string
	Items []dayItem
}

type dayItem struct{ Time, Title, Location string }

func (s *Service) page(ctx context.Context, w http.ResponseWriter, status int, d pageData) {
	d.Site = s.look.Of(ctx).Name
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := pageTmpl.Execute(w, d); err != nil {
		s.log.Warn("calendar page", "err", err)
	}
}

// Mount puts the public pages on mux.
func (s *Service) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /p/sched.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(append([]byte(s.look.Of(r.Context()).CSS), pagesCSS...))
	})
	mux.HandleFunc("GET /p/answer/{token}", s.serveAnswer)
	mux.HandleFunc("POST /p/answer/{token}", s.serveAnswer)
	mux.HandleFunc("GET /p/calendar/{token}", s.servePublished)
}
