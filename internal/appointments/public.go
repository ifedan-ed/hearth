package appointments

// The public pages: booking (/p/book/<slug>), a booking's own page for
// its booker (/p/booking/<token>), polls (/p/poll/<token>) and the zone
// chooser (/p/zones). Server-rendered HTML with the stylesheet and the
// one small script inlined, so a phone paints the page from the first
// response; no sign-in, no web app. The policy is the page's own: nothing
// loads from anywhere, only the inlined style and script (by hash) run.
//
// Booking is steps of one card: a day and a time (public_book.go), the
// details, the confirmation. Each step is a page with an address of its
// own, so it works with no script, and Back, reload and a sent link all do
// what they say; the script (public.js) only puts the next step's page in
// place without a blank screen, and shows a day's times, which the month
// already carries, at once.
//
// Times are shown in the visitor's zone: the address's tz, else the
// page's (the script asks again with the browser's zone before painting).
// Links carry the zone on, so every later page is already right.
//
// Forms answer with a redirect (303) to a page that shows the result, so
// a reload never sends anything twice. Only buttons (POST) change
// anything: mail scanners open links on their own.

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
	"hearth/internal/talk"
	"hearth/internal/theming"
)

//go:embed public.html
var publicHTML string

//go:embed public.css
var cssSource string

//go:embed public.js
var jsSource string

// The stylesheet and the script go out with every page, so their comments
// and indentation stay here.
var publicCSS, publicJS = squeeze(cssSource), squeeze(jsSource)

var blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// squeeze drops block comments, lines that are a comment, and
// indentation.
func squeeze(src string) string {
	var b strings.Builder
	for line := range strings.Lines(blockComment.ReplaceAllString(src, "")) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "//") {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

var publicTmpl = template.Must(template.New("p").Parse(publicHTML))

// publicCSP allows the inlined stylesheet and script by their hashes and
// nothing else: no other script, style or frame, and connections to
// Hearth alone (the script fetches the next step's page).
func publicCSP(css template.CSS) string {
	return "default-src 'none'; style-src " + hashOf(string(css)) + "; script-src " + hashOf(publicJS) +
		"; connect-src 'self'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'"
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// view is what a public page shows; each page uses its part.
type view struct {
	Title string
	// Zone is the zone times are shown in; Fixed when the address chose it.
	Zone     string
	ZoneName string
	Fixed    bool
	// CSS is the instance's colours (theming.PageLook) and the page's own;
	// Site its name, at the foot.
	CSS      template.CSS
	JS       template.JS
	Site     string
	ZonesURL string
	// Clock is the time now in the zone; Twelve how it is written, for
	// the script that keeps it right.
	Clock  string
	Twelve bool
	// Preview: the owner's look at the page from its editor. Nothing in
	// it can be pressed and no script runs.
	Preview bool

	Owner, Heading, Description string
	Facts                       []fact

	// The booking page's steps: time, details, done. Wide when a day's
	// times stand beside the calendar.
	Step string
	Wide bool
	// The calendar (calendar.go).
	calendarView
	Lengths        []link
	Closed, Moving string
	// Kept is what the booker typed before their time was taken or they
	// went back a step: the calendar carries it, as hidden fields, to the
	// next form (typed).
	Kept []field
	// The form.
	When, Error, Back string
	// Bad names the field Error is about, "" for the whole form.
	Bad          string
	MoveRevision string
	PageRevision string
	// PageKeep is the page's version without a time, for Kept.
	PageKeep string
	typed
	SplitName bool
	Ways      []wayView
	// AskPhone: a number to call them on is asked for; Countries is what
	// its list offers.
	AskPhone  bool
	Countries []country
	Questions []Question
	// A booking's page.
	Done, Location, Link, LinkHost, LinkNote string
	// Call is the number to call, or who calls it; CallURL its tel:
	// address, made here from digits alone.
	Call               string
	CallURL            template.URL
	MailedTo           string
	Calendars          []link
	Cancelled, Confirm bool
	// Over: its time has passed, so nothing about it can change.
	Over bool
	// Recorded: the booked meeting may be recorded.
	Recorded bool
	// Waits: the booker waits at the link until the owner lets them in.
	Waits                bool
	CancelURL, Self, ICS string
	Move, AskCancel      string
	Again                string
	// A poll.
	Chosen  string
	Options []optionView
	// The zone chooser.
	Zones []zoneGroup
}

// fact is one line about the meeting: a drawing (public.html, "i") and
// its words.
type fact struct{ Icon, Text string }

// field is one hidden field.
type field struct{ Name, Value string }

// wayView is one way to meet in the form.
type wayView struct {
	Key, Icon, Name, Note string
	On, Phone             bool
}

// zoneGroup is one part of the world's zones.
type zoneGroup struct {
	Name  string
	Open  bool
	Zones []link
}

// link is a choice that is an address. Note is said beside it.
type link struct {
	URL, Label, Note string
	On               bool
}

type optionView struct {
	Label, Tally, Names, Name, Mine string
	Chosen                          bool
}

func (s *Service) render(ctx context.Context, w http.ResponseWriter, status int, name string, d view, v visitor) {
	d.dress(v, s.look.Of(ctx))
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", publicCSP(d.CSS))
	w.WriteHeader(status)
	if err := publicTmpl.ExecuteTemplate(w, name, d); err != nil {
		s.log.Warn("appointments page", "page", name, "err", err)
	}
}

// dress puts in what every page has: the style, the script and the zone.
func (d *view) dress(v visitor, look theming.PageLook) {
	d.CSS, d.JS, d.Site = template.CSS(look.CSS+publicCSS), template.JS(publicJS), look.Name
	d.Zone, d.ZoneName, d.Fixed, d.Twelve = v.loc.String(), v.zoneName(), v.fixed, v.twelve
}

func (s *Service) message(w http.ResponseWriter, r *http.Request, status int, heading, msg string) {
	// Messages have no local times. A browser-zone redirect would turn a
	// rejected POST into a fresh GET and hide the reason it failed.
	v := visitorOf(r, "UTC")
	v.fixed = true
	s.render(r.Context(), w, status, "message", view{Title: heading, Heading: heading, Error: msg}, v)
}

// errorText is an error as the visitor reads it.
func errorText(err error) string {
	if f, ok := fault.As(err); ok {
		return f.Message
	}
	return "Something went wrong. Try again in a moment."
}

func statusOf(err error) int {
	if f, ok := fault.As(err); ok {
		return f.Status
	}
	return http.StatusInternalServerError
}

// Mount puts the public pages on mux.
func (s *Service) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /p/book/{slug}", s.serveBook)
	// The calendar again with what was typed: it books nothing.
	mux.HandleFunc("POST /p/book/{slug}", s.serveBook)
	mux.HandleFunc("GET /p/book/{slug}/{start}", s.serveForm)
	mux.HandleFunc("POST /p/book/{slug}/{start}", s.serveForm)
	mux.HandleFunc("GET /p/booking/{token}", s.serveBooking)
	mux.HandleFunc("POST /p/booking/{token}/cancel", s.serveCancel)
	mux.HandleFunc("GET /p/booking/{token}/event.ics", s.serveICS)
	mux.HandleFunc("GET /p/poll/{token}", s.servePoll)
	mux.HandleFunc("POST /p/poll/{token}", s.servePoll)
	mux.HandleFunc("GET /p/zones", s.serveZones)
}

func durationText(m int) string {
	switch {
	case m%60 == 0 && m >= 60:
		if m == 60 {
			return "1 hour"
		}
		return strconv.Itoa(m/60) + " hours"
	case m > 60:
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
	return strconv.Itoa(m) + " min"
}

// pageRevision ties the answers to the page, owner and slot shown.
// An address can be used again after its first owner gives it up.
// The reservation transaction checks this same page under lock.
func pageRevision(p store.ApptPage, start time.Time, minutes int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%d/%d", p.ID, p.OwnerID, p.UpdatedAt.UnixMicro(), start.Unix(), minutes)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// pageKeep ties what was typed to the page it was typed for, whatever the
// time: answers never move to other questions or to another owner.
func pageKeep(p store.ApptPage) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("keep/%d/%d/%d", p.ID, p.OwnerID, p.UpdatedAt.UnixMicro())))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// moveRevision detects a form left open across a change to the original
// slot. It carries no contact details, connection or booking token and
// grants no access. The booking link still authenticates every request.
func moveRevision(b store.ApptBooking) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%d", b.ID, b.StartsAt.UnixMicro(), b.EndsAt.UnixMicro(), b.CalendarMoveRevision)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// A stale or wrong-page change link must never turn into a new booking.
// Older forms have no revision and still check the booking under lock.
func (s *Service) moving(ctx context.Context, r *http.Request, o offer) (*store.ApptBooking, string, error) {
	query, form := r.URL.Query(), r.PostForm
	if !query.Has("r") && !form.Has("r") && !form.Has("moveRevision") {
		return nil, "", nil
	}
	tok := query.Get("r")
	if tok == "" {
		tok = form.Get("r")
	}
	if tok == "" || len(query["r"]) > 1 || len(form["r"]) > 1 || form.Has("r") && form.Get("r") != tok {
		return nil, "", ErrBookingChanged
	}
	b, err := s.q.ApptBookingByToken(ctx, tokenHash(tok))
	if err != nil && !errors.Is(err, errNoRows) {
		return nil, "", err
	}
	if err != nil || b.Status != "booked" || b.PageID == nil || *b.PageID != o.page.ID || b.CalendarID == nil ||
		b.OwnerID != o.owner.ID || form.Has("moveRevision") && (len(form["moveRevision"]) != 1 || form.Get("moveRevision") != moveRevision(b)) {
		return nil, "", ErrBookingChanged
	}
	if !b.EndsAt.After(s.now()) {
		return nil, "", ErrOver
	}
	return &b, tok, nil
}

// bookingPage reads a booking by its secret with its page and owner.
func (s *Service) bookingPage(ctx context.Context, token string) (store.ApptBooking, offer, error) {
	b, err := s.q.ApptBookingByToken(ctx, tokenHash(token))
	if err != nil {
		return b, offer{}, notFound(err)
	}
	owner, err := s.pim.UserByID(ctx, b.OwnerID)
	if err != nil {
		return b, offer{}, err
	}
	o := offer{owner: owner, rules: Rules{Zone: b.Zone}}
	if b.PageID != nil {
		if p, err := s.q.ApptPageByID(ctx, *b.PageID); err == nil {
			if po, err := s.offerOf(ctx, p); err == nil {
				o = po
			}
		}
	}
	return b, o.forBooking(b), nil
}

// A completion link may be reopened after the booking changes. Only
// the stored status can mark it cancelled, even on an earlier link.
var doneWords = map[string]string{"booked": "Booked", "moved": "Moved"}

// serveBooking is a booking's own page for its booker.
func (s *Service) serveBooking(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tok := r.PathValue("token")
	b, o, err := s.bookingPage(ctx, tok)
	if err != nil {
		s.message(w, r, http.StatusNotFound, "Not found", "This booking link is not valid.")
		return
	}
	o = s.asMeeting(ctx, o, b)
	v := visitorOf(r, b.Zone)
	self := "/p/booking/" + tok
	d := s.bookingView(ctx, o, b, v)
	d.Done = doneWords[r.URL.Query().Get("done")]
	d.Self, d.ICS, d.CancelURL = v.with(self, nil), self+"/event.ics", v.with(self+"/cancel", nil)
	d.Over = !b.EndsAt.After(s.now())
	d.AskCancel, d.Confirm = v.with(self, url.Values{"cancel": {"1"}}), !d.Over && r.URL.Query().Get("cancel") == "1"
	d.MoveRevision, d.ZonesURL = moveRevision(b), "/p/zones?to="+url.QueryEscape(r.URL.RequestURI())
	if d.Cancelled {
		d.Done = "Cancelled"
	} else if d.Done == "Booked" && s.mailOn() {
		d.MailedTo = b.Email
	}
	if d.Cancelled && o.bookable() {
		d.Again = v.with("/p/book/"+o.page.Slug, nil)
	}
	if !d.Cancelled {
		m, closed, err := s.bookingInvitation(ctx, s.q, b)
		if closed {
			d.Link, d.LinkHost, d.Calendars = "", "", s.webCalendars(o, b, "", "")
			d.Recorded, d.Waits = false, false
			d.LinkNote = "The video invitation is closed."
			if !d.Over {
				d.LinkNote += " You can still cancel this booking."
			}
		} else if err == nil && !d.Over && o.bookable() && s.canMoveInvitation(ctx, s.q, b, m) {
			d.Move = v.with("/p/book/"+o.page.Slug, url.Values{"r": {tok}})
		}
	}
	s.render(r.Context(), w, http.StatusOK, "booking", d, v)
}

// bookingView is a booking as its page tells it: when, how they meet and
// what to join or call.
func (s *Service) bookingView(ctx context.Context, o offer, b store.ApptBooking, v visitor) view {
	d := view{Title: b.Title, Owner: ownerName(o.owner), Heading: b.Title, Step: "done", When: v.shown(b.StartsAt, b.EndsAt),
		Facts:    append([]fact{{"clock", durationText(int(b.EndsAt.Sub(b.StartsAt) / time.Minute))}}, wayFacts(o.rules)...),
		Location: o.rules.Location, Link: s.joinLink(o, b), Cancelled: b.Status != "booked"}
	d.Name, d.Email, d.Recorded, d.Waits = b.Name, b.Email, o.rules.PlugNmeetRecording, o.rules.VisitorsWait
	if d.Cancelled {
		d.Link = ""
		return d
	}
	d.Calendars = s.webCalendars(o, b, d.Link, s.meetingDial(ctx, b))
	var answers []Answer
	_ = json.Unmarshal(b.Answers, &answers)
	for _, a := range answers {
		if a.Callback {
			d.Location, d.Call = "", d.Owner+" calls you on "+a.Answer
		}
		if a.CallMe {
			d.Location, d.Call, d.CallURL = "", a.Answer, template.URL(telURL(a.Answer))
		}
	}
	if d.Link == "" {
		return d
	}
	if u, err := url.Parse(d.Link); err == nil {
		d.LinkHost = u.Host
	}
	if m, ok := s.meetings.(meetingStates); ok && b.Meeting != nil {
		states, err := m.MeetingStates(ctx, b.OwnerID, []string{*b.Meeting}, s.now())
		if err != nil {
			s.log.WarnContext(ctx, "booking's meeting not read", "booking", b.ID, "err", err)
			return d
		}
		switch states[*b.Meeting].State {
		case talk.MeetingPreparing:
			d.LinkNote = "The meeting is on its way. This link opens it as soon as it is ready."
		case talk.MeetingFailed, talk.MeetingUncertain:
			d.LinkNote = "The meeting is not ready yet. Its details follow at this link."
		case talk.MeetingUnavailable:
			d.LinkNote = "The video service for this meeting is not available. Ask " + d.Owner + " how to meet."
		}
	}
	return d
}

// serveCancel is the booker's cancel button.
func (s *Service) serveCancel(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil || len(r.PostForm["moveRevision"]) != 1 {
		s.message(w, r, http.StatusConflict, "Not cancelled", errorText(ErrBookingChanged))
		return
	}
	revision := r.PostForm.Get("moveRevision")
	if _, err := s.cancelByToken(r.Context(), tok, &revision); err != nil {
		s.message(w, r, statusOf(err), "Not cancelled", errorText(err))
		return
	}
	v := visitorOf(r, "UTC")
	q := url.Values{"done": {"cancelled"}}
	if v.fixed {
		http.Redirect(w, r, v.with("/p/booking/"+tok, q), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/p/booking/"+tok+"?"+q.Encode(), http.StatusSeeOther)
}

// serveICS is the booking as a file to add to any calendar.
func (s *Service) serveICS(w http.ResponseWriter, r *http.Request) {
	b, o, err := s.bookingPage(r.Context(), r.PathValue("token"))
	if err != nil || b.Status != "booked" {
		http.NotFound(w, r)
		return
	}
	_, closed, err := s.bookingInvitation(r.Context(), s.q, b)
	if err != nil {
		s.message(w, r, http.StatusServiceUnavailable, "Calendar unavailable", "The invitation could not be checked. Try again.")
		return
	}
	parts := s.ownerCopy(r.Context(), o, b, 0)
	if o.rules.Callback || o.rules.callMe != "" {
		parts.Location = o.rules.Location
	}
	parts.Summary = b.Title + " with " + ownerName(o.owner)
	parts.Description, parts.Alarm, parts.Meeting = "", 0, ""
	if closed {
		// Calendar also uses the join address as a fallback location.
		parts.URL, parts.Location = "", o.rules.Location
		parts.Description = "The video invitation is closed. Contact the organiser."
	}
	if o.rules.Zone == "" {
		parts.Zone = b.Zone
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="booking.ics"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(parts.encode(s.now()))
}

// voteCookie keeps a participant's secret for one poll, so coming back
// shows (and changes) their own answers.
func voteCookie(pollToken string) string { return "appt_vote_" + pollToken[:min(len(pollToken), 12)] }

// servePoll is a poll for its participants, and their answers.
func (s *Service) servePoll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tok := r.PathValue("token")
	row, p, err := s.pollByToken(ctx, tok)
	if err != nil {
		s.message(w, r, http.StatusNotFound, "Not found", "This poll does not exist.")
		return
	}
	owner, err := s.pim.UserByID(ctx, row.OwnerID)
	here := false
	if err == nil {
		here, err = s.q.TalkMeetingHostEnabled(ctx, row.OwnerID)
	}
	if err != nil {
		s.message(w, r, http.StatusInternalServerError, p.Title, errorText(err))
		return
	}
	if !here { // a disabled account's poll is closed, as its booking page is
		s.message(w, r, http.StatusNotFound, "Not found", "This poll does not exist.")
		return
	}
	v := visitorOf(r, p.Zone)
	mine := ""
	if c, err := r.Cookie(voteCookie(tok)); err == nil {
		mine = c.Value
	}
	d := view{Title: p.Title, Owner: ownerName(owner), Heading: p.Title, Description: p.Description,
		ZonesURL: "/p/zones?to=" + url.QueryEscape(r.URL.RequestURI())}
	if p.Location != "" {
		d.Facts = []fact{{"pin", p.Location}}
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if z := pim.LoadZone(r.PostFormValue("tz")); z != nil {
			v.loc = z
		}
		in := VoteInput{Name: r.PostFormValue("name"), Email: r.PostFormValue("email"), Answers: map[int64]string{}}
		for _, o := range p.Options {
			in.Answers[o.ID] = r.PostFormValue("o" + strconv.FormatInt(o.ID, 10))
		}
		if !s.allowed(ctx, "poll:"+tok) {
			err = ErrBusy
		} else {
			var voted string
			if voted, err = s.Vote(ctx, tok, mine, in); err == nil {
				http.SetCookie(w, &http.Cookie{Name: voteCookie(tok), Value: voted, Path: "/p/poll/" + tok, MaxAge: 400 * 24 * 3600,
					HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(s.origin, "https://")})
				http.Redirect(w, r, v.with("/p/poll/"+tok, url.Values{"done": {"1"}}), http.StatusSeeOther)
				return
			}
		}
		d.Error, status = errorText(err), statusOf(err)
		d.Name, d.Email = in.Name, in.Email
	}
	answers := map[string]string{}
	if r.Method == http.MethodGet {
		if vote, ok := s.myVote(ctx, row.ID, mine); ok {
			d.Name, d.Email = vote.Name, vote.Email
			answers = voteAnswers(vote)
			// A repeat submission keeps the previous redirect's query.
			// Only confirm a saved answer on the participant's return.
			if r.URL.Query().Get("done") == "1" {
				d.Done = "Saved"
			}
		}
	}
	d.Closed = map[bool]string{true: "closed"}[p.Closed]
	for _, o := range p.Options {
		id := strconv.FormatInt(o.ID, 10)
		ov := optionView{Label: v.span(o.Start, o.End), Name: "o" + id, Mine: answers[id], Chosen: p.Chosen == o.ID}
		if ov.Mine == "" {
			ov.Mine = "no"
			if r.Method == http.MethodPost {
				ov.Mine = r.PostFormValue("o" + id)
			}
		}
		ov.Tally = fmt.Sprintf("%d yes · %d maybe", o.Yes, o.Maybe)
		var names []string
		for _, pv := range p.People {
			switch pv.Answers[id] {
			case "yes":
				names = append(names, pv.Name)
			case "maybe":
				names = append(names, pv.Name+" (maybe)")
			}
		}
		ov.Names = strings.Join(names, ", ")
		if ov.Chosen {
			d.Chosen = "Chosen: " + ov.Label
		}
		d.Options = append(d.Options, ov)
	}
	s.render(r.Context(), w, status, "poll", d, v)
}

// serveZones is the zone chooser: every common zone as a link back to the
// page it came from with that zone.
func (s *Service) serveZones(w http.ResponseWriter, r *http.Request) {
	to, err := url.Parse(r.URL.Query().Get("to"))
	// Only back to a public page of this site: never an open redirect.
	if err != nil || to.IsAbs() || to.Host != "" || !strings.HasPrefix(to.Path, "/p/") || strings.HasPrefix(to.Path, "//") {
		s.message(w, r, http.StatusNotFound, "Not found", "")
		return
	}
	v := visitorOf(r, "UTC")
	q := to.Query()
	if z := pim.LoadZone(q.Get("tz")); z != nil {
		v.loc = z
	}
	d := view{Title: "Time zone", Back: to.RequestURI()}
	// The common zones and the one in use, by part of the world, each
	// with its time now: people know what time it is where they are.
	zones := pim.CommonZones()
	if here := v.loc.String(); !slices.Contains(zones, here) {
		zones = append(zones, here)
		slices.Sort(zones)
	}
	now := s.now()
	for _, z := range zones {
		part, place, ok := strings.Cut(z, "/")
		if !ok {
			part, place = "Other", z
		}
		i := slices.IndexFunc(d.Zones, func(g zoneGroup) bool { return g.Name == part })
		if i < 0 {
			i = len(d.Zones)
			d.Zones = append(d.Zones, zoneGroup{Name: part})
		}
		q.Set("tz", z)
		there, on := visitor{loc: zoneOf(z), twelve: v.twelve}, z == v.loc.String()
		d.Zones[i].Open = d.Zones[i].Open || on
		d.Zones[i].Zones = append(d.Zones[i].Zones, link{URL: to.Path + "?" + q.Encode(), On: on, Note: there.clock(now, false),
			Label: strings.ReplaceAll(strings.ReplaceAll(place, "/", ", "), "_", " ")})
	}
	s.render(r.Context(), w, http.StatusOK, "zones", d, v)
}
