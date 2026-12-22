package appointments

// The public pages: booking (/p/book/<slug>), a booking's own page for
// its booker (/p/booking/<token>), polls (/p/poll/<token>) and the zone
// chooser (/p/zones). Server-rendered HTML with the stylesheet and the
// one small script inlined, so a phone paints the page from the first
// response; no sign-in, no web app. The policy is the page's own: nothing
// loads from anywhere, only the inlined style and script (by hash) run.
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
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
)

//go:embed public.html
var publicHTML string

//go:embed public.css
var publicCSS string

//go:embed public.js
var publicJS string

var publicTmpl = template.Must(template.New("p").Parse(publicHTML))

// publicCSP allows the inlined stylesheet and script by their hashes and
// nothing else: no other script, style, frame or connection.
var publicCSP = func() string {
	h := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return "default-src 'none'; style-src " + h(publicCSS) + "; script-src " + h(publicJS) +
		"; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'"
}()

// view is what a public page shows; each page uses its part.
type view struct {
	Title string
	// Zone is the zone times are shown in; Fixed when the address chose it.
	Zone     string
	Fixed    bool
	CSS      template.CSS
	JS       template.JS
	ZonesURL string

	Owner, Heading, Description string
	Facts                       []string

	// The booking page.
	Lengths          []link
	Week, Prev, Next string
	Days             []dayView
	Closed, Moving   string
	// The form.
	When, Error, Back string
	MoveRevision      string
	PageRevision      string
	Taken             bool
	Name, Email       string
	Callback          bool
	Phone             string
	Questions         []Question
	Answers           []string
	// A booking's page.
	Done, Location, Link, LinkHost string
	Cancelled, Confirm             bool
	CancelURL, Self, ICS           string
	Move, AskCancel                string
	Again                          string
	// A poll.
	Chosen  string
	Options []optionView
	// The zone chooser.
	Zones []link
}

type link struct {
	URL, Label string
	On         bool
}

type dayView struct {
	Label string
	Slots []link
}

type optionView struct {
	Label, Tally, Names, Name, Mine string
	Chosen                          bool
}

// visitor is who is looking: their zone and how they read a clock.
type visitor struct {
	loc    *time.Location
	fixed  bool
	twelve bool
}

func visitorOf(r *http.Request, fallback string) visitor {
	v := visitor{loc: zoneOf(fallback)}
	if q := r.URL.Query(); q.Has("tz") {
		v.fixed = true
		if l := pim.LoadZone(q.Get("tz")); l != nil {
			v.loc = l
		}
	}
	// American English reads "3:30 pm"; everyone else "15:30".
	v.twelve = strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "en-us")
	return v
}

// repeatedClock reports whether a second instant has the same local time,
// including in places whose clocks change by half an hour.
func repeatedClock(t time.Time) bool {
	_, here := t.Zone()
	for _, delta := range []time.Duration{-24 * time.Hour, 24 * time.Hour} {
		_, other := t.Add(delta).Zone()
		if here != other {
			_, at := t.Add(time.Duration(here-other) * time.Second).Zone()
			if at == other {
				return true
			}
		}
	}
	return false
}

func (v visitor) clock(t time.Time, offset bool) string {
	t = t.In(v.loc)
	layout := "15:04"
	if v.twelve {
		layout = "3:04 pm"
	}
	if offset {
		layout += " UTC-07:00"
	}
	return t.Format(layout)
}

// The booking page names the zone above the grid. A compact numeric
// offset distinguishes repeated starts without crowding narrow buttons.
func (v visitor) slot(t time.Time) string {
	t = t.In(v.loc)
	label := v.clock(t, false)
	if repeatedClock(t) {
		label += t.Format(" -07:00")
	}
	return label
}

// span is a meeting's time in words, in the visitor's zone.
func (v visitor) span(start, end time.Time) string {
	start, end = start.In(v.loc), end.In(v.loc)
	_, first := start.Zone()
	_, last := end.Zone()
	offset := first != last || repeatedClock(start) || repeatedClock(end)
	const date = "Monday 2 January 2006, "
	endDay := ""
	if start.Year() != end.Year() || start.YearDay() != end.YearDay() {
		endDay = end.Format(date)
	}
	return start.Format(date) + v.clock(start, offset) + " – " + endDay + v.clock(end, offset)
}

// when is span with the zone named, for a page about one meeting.
func (v visitor) when(start, end time.Time) string {
	return v.span(start, end) + " (" + strings.ReplaceAll(v.loc.String(), "_", " ") + ")"
}

// with adds the visitor's zone to a page's address.
func (v visitor) with(path string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("tz", v.loc.String())
	return path + "?" + q.Encode()
}

func (s *Service) render(w http.ResponseWriter, status int, name string, d view, v visitor) {
	d.CSS, d.JS = template.CSS(publicCSS), template.JS(publicJS)
	d.Zone, d.Fixed = v.loc.String(), v.fixed
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", publicCSP)
	w.WriteHeader(status)
	if err := publicTmpl.ExecuteTemplate(w, name, d); err != nil {
		s.log.Warn("appointments page", "page", name, "err", err)
	}
}

func (s *Service) message(w http.ResponseWriter, r *http.Request, status int, heading, msg string) {
	// Messages have no local times. A browser-zone redirect would turn a
	// rejected POST into a fresh GET and hide the reason it failed.
	v := visitorOf(r, "UTC")
	v.fixed = true
	s.render(w, status, "message", view{Title: heading, Heading: heading, Error: msg}, v)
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
	mux.HandleFunc("GET /p/book/{slug}/{start}", s.serveForm)
	mux.HandleFunc("POST /p/book/{slug}/{start}", s.serveForm)
	mux.HandleFunc("GET /p/booking/{token}", s.serveBooking)
	mux.HandleFunc("POST /p/booking/{token}/cancel", s.serveCancel)
	mux.HandleFunc("GET /p/booking/{token}/event.ics", s.serveICS)
	mux.HandleFunc("GET /p/poll/{token}", s.servePoll)
	mux.HandleFunc("POST /p/poll/{token}", s.servePoll)
	mux.HandleFunc("GET /p/zones", s.serveZones)
}

// facts are a page's lines under its title: length, place, link.
func facts(o offer, minutes int) []string {
	var out []string
	if minutes > 0 {
		out = append(out, durationText(minutes))
	}
	if o.rules.Callback {
		out = append(out, "Phone call — the organiser will call you")
	} else if o.rules.Location != "" {
		out = append(out, o.rules.Location)
	}
	switch {
	case o.rules.PlugNmeet && o.rules.PlugNmeetRecording:
		// Bookers learn before booking that the meeting may be recorded.
		out = append(out, "Video meeting with plugNmeet, which may be recorded")
	case o.rules.PlugNmeet:
		out = append(out, "Video meeting with plugNmeet")
	case o.rules.ConferenceProvider == "google_meet":
		out = append(out, "Video meeting with Google Meet")
	case o.rules.ConferenceProvider == "zoom":
		out = append(out, "Video meeting with Zoom")
	case o.rules.ConferenceProvider == "teams":
		out = append(out, "Video meeting with Microsoft Teams")
	case o.rules.ConferenceProvider == bigBlueButton:
		out = append(out, "Video meeting with BigBlueButton")
	case o.rules.TalkMeeting:
		out = append(out, "Video meeting with Hearth Talk")
	case o.rules.Link != "":
		out = append(out, "Video meeting")
	}
	return out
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
	return &b, tok, nil
}

// minutesOf is the length asked for, when the page offers it, else the
// page's first.
func minutesOf(r *http.Request, o offer, moving *store.ApptBooking) int {
	if moving != nil {
		return int(moving.EndsAt.Sub(moving.StartsAt) / time.Minute)
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("len")); err == nil && o.rules.offers(n) {
		return n
	}
	return o.rules.Durations[0]
}

// serveBook is the page's free times, a week at a time.
func (s *Service) serveBook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug := r.PathValue("slug")
	o, err := s.offerBySlug(ctx, slug)
	if err != nil {
		s.message(w, r, http.StatusNotFound, "Not found", "This booking page does not exist.")
		return
	}
	v := visitorOf(r, o.rules.Zone)
	mv, tok, err := s.moving(ctx, r, o)
	if err != nil {
		s.message(w, r, statusOf(err), "Cannot change booking", errorText(err))
		return
	}
	if mv != nil {
		o = o.forBooking(*mv)
	}
	minutes := minutesOf(r, o, mv)
	base := "/p/book/" + slug
	d := view{Title: o.page.Title, Owner: ownerName(o.owner), Heading: o.page.Title, Description: o.rules.Description,
		Facts: facts(o, minutes), ZonesURL: "/p/zones?to=" + url.QueryEscape(r.URL.RequestURI())}
	keep := func(extra url.Values) url.Values {
		q := url.Values{}
		if len(o.rules.Durations) > 1 && mv == nil {
			q.Set("len", strconv.Itoa(minutes))
		}
		if tok != "" {
			q.Set("r", tok)
		}
		for k, vs := range extra {
			q[k] = vs
		}
		return q
	}
	if mv != nil {
		d.Moving = "Now: " + v.span(mv.StartsAt, mv.EndsAt)
	}
	if !o.bookable() || !s.meetingAvailable(ctx, o, mv) {
		d.Closed = "Not taking bookings"
		s.render(w, http.StatusOK, "book", d, v)
		return
	}
	if mv == nil {
		for _, m := range o.rules.Durations {
			d.Lengths = append(d.Lengths, link{URL: v.with(base, url.Values{"len": {strconv.Itoa(m)}}), Label: durationText(m), On: m == minutes})
		}
	}
	slots, err := s.slots(ctx, o, minutes, mv)
	if err != nil {
		s.log.WarnContext(ctx, "booking page's free times", "page", o.page.ID, "err", err)
		s.message(w, r, http.StatusInternalServerError, o.page.Title, errorText(err))
		return
	}
	// The week shown: from the date asked for, else from the first free
	// day (today when there is none).
	now := s.now().In(v.loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, v.loc)
	first := today
	if day, err := time.ParseInLocation(time.DateOnly, r.URL.Query().Get("d"), v.loc); err == nil && !day.Before(today) {
		first = day
	} else if len(slots) > 0 {
		t := slots[0].In(v.loc)
		first = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, v.loc)
	}
	last := first.AddDate(0, 0, 7)
	d.Week = weekText(first, last.AddDate(0, 0, -1))
	if first.After(today) {
		prev := first.AddDate(0, 0, -7)
		if prev.Before(today) {
			prev = today
		}
		d.Prev = v.with(base, keep(url.Values{"d": {prev.Format(time.DateOnly)}}))
	}
	for _, t := range slots {
		lt := t.In(v.loc)
		if lt.Before(first) {
			continue
		}
		if !lt.Before(last) {
			d.Next = v.with(base, keep(url.Values{"d": {lt.Format(time.DateOnly)}}))
			break
		}
		label := lt.Format("Monday 2 January")
		if n := len(d.Days); n == 0 || d.Days[n-1].Label != label {
			d.Days = append(d.Days, dayView{Label: label})
		}
		d.Days[len(d.Days)-1].Slots = append(d.Days[len(d.Days)-1].Slots,
			link{URL: v.with(base+"/"+strconv.FormatInt(t.Unix(), 10), keep(nil)), Label: v.slot(lt)})
	}
	s.render(w, http.StatusOK, "book", d, v)
}

// weekText is "30 November – 6 December 2026".
func weekText(a, b time.Time) string {
	switch {
	case a.Year() != b.Year():
		return a.Format("2 January 2006") + " – " + b.Format("2 January 2006")
	case a.Month() != b.Month():
		return a.Format("2 January") + " – " + b.Format("2 January 2006")
	}
	return a.Format("2") + " – " + b.Format("2 January 2006")
}

// serveForm is one time chosen: the booker's details, and booking it (or
// moving their booking to it).
func (s *Service) serveForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug := r.PathValue("slug")
	o, err := s.offerBySlug(ctx, slug)
	if err != nil {
		s.message(w, r, http.StatusNotFound, "Not found", "This booking page does not exist.")
		return
	}
	unix, err := strconv.ParseInt(r.PathValue("start"), 10, 64)
	if err != nil {
		s.message(w, r, http.StatusNotFound, "Not found", "This time does not exist.")
		return
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			s.message(w, r, http.StatusBadRequest, o.page.Title, "The form could not be read.")
			return
		}
	}
	start := time.Unix(unix, 0)
	v := visitorOf(r, o.rules.Zone)
	if z := pim.LoadZone(r.PostFormValue("tz")); z != nil {
		v.loc = z
	}
	mv, tok, err := s.moving(ctx, r, o)
	if err != nil {
		s.message(w, r, statusOf(err), "Cannot change booking", errorText(err))
		return
	}
	if mv != nil {
		o = o.forBooking(*mv)
	}
	minutes := minutesOf(r, o, mv)
	length := time.Duration(minutes) * time.Minute
	back := url.Values{}
	if len(o.rules.Durations) > 1 && mv == nil {
		back.Set("len", strconv.Itoa(minutes))
	}
	if tok != "" {
		back.Set("r", tok)
	}
	d := view{Title: o.page.Title, Owner: ownerName(o.owner), Heading: o.page.Title, Facts: facts(o, minutes),
		When: v.when(start, start.Add(length)), Back: v.with("/p/book/"+slug, back), Questions: o.rules.Questions,
		Answers: make([]string, len(o.rules.Questions)), Callback: o.rules.Callback}
	if mv != nil {
		d.Moving = "move"
		d.MoveRevision = moveRevision(*mv)
	} else {
		d.PageRevision = pageRevision(o.page, start, minutes)
		if r.Method == http.MethodPost && (len(r.PostForm["pageRevision"]) != 1 || r.PostForm.Get("pageRevision") != d.PageRevision) {
			d.Taken, d.Error = true, "This booking page has changed. Check the details before booking again."
			s.render(w, http.StatusConflict, "form", d, v)
			return
		}
	}
	if r.Method == http.MethodGet {
		if !o.bookable() || !s.meetingAvailable(ctx, o, mv) || !s.stillFree(ctx, o, start, length, mv) {
			d.Taken, d.Error = true, "This time is no longer free."
			s.render(w, http.StatusOK, "form", d, v)
			return
		}
		s.render(w, http.StatusOK, "form", d, v)
		return
	}
	if !s.allowed(ctx, "book:"+slug) {
		d.Error = ErrBusy.Message
		s.render(w, http.StatusTooManyRequests, "form", d, v)
		return
	}
	if mv != nil {
		if _, err := s.rescheduleBooking(ctx, tok, *mv, start); err != nil {
			// A visitor can be holding the form when the organiser
			// ends the meeting. Return to the unchanged booking and
			// its cancellation link instead of offering a futile retry.
			if errors.Is(err, ErrMeetingUnavailable) {
				if _, closed, _ := s.bookingInvitation(ctx, s.q, *mv); closed {
					http.Redirect(w, r, v.with("/p/booking/"+tok, nil), http.StatusSeeOther)
					return
				}
			}
			d.Error, d.Taken = errorText(err), errors.Is(err, ErrSlotTaken) || errors.Is(err, ErrBookingChanged)
			s.render(w, statusOf(err), "form", d, v)
			return
		}
		http.Redirect(w, r, v.with("/p/booking/"+tok, url.Values{"done": {"moved"}}), http.StatusSeeOther)
		return
	}
	in := BookInput{Start: start, Minutes: minutes, Name: r.PostFormValue("name"), Email: r.PostFormValue("email"), Zone: v.loc.String()}
	in.Phone = r.PostFormValue("phone")
	for i := range o.rules.Questions {
		in.Answers = append(in.Answers, r.PostFormValue("q"+strconv.Itoa(i)))
	}
	_, token, err := s.bookOffer(ctx, o, in)
	if err != nil {
		if errors.Is(err, ErrBookingChanged) {
			// The visitor has no confirmation link. Do not offer to
			// submit the same reservation again while its status is unclear.
			s.message(w, r, http.StatusConflict, "Booking not confirmed",
				"This booking changed while it was being saved. Contact the organiser to check its status.")
			return
		}
		d.Error, d.Taken = errorText(err), errors.Is(err, ErrSlotTaken) || errors.Is(err, ErrUnavailable)
		d.Name, d.Email, d.Answers = in.Name, in.Email, in.Answers
		d.Phone = in.Phone
		s.render(w, statusOf(err), "form", d, v)
		return
	}
	http.Redirect(w, r, v.with("/p/booking/"+token, url.Values{"done": {"booked"}}), http.StatusSeeOther)
}

// stillFree says whether a time is still offered (for the form, before
// the booker types anything; booking checks again under the lock).
func (s *Service) stillFree(ctx context.Context, o offer, start time.Time, length time.Duration, mv *store.ApptBooking) bool {
	w, err := s.window(ctx, s.q, o, length, start, start.Add(time.Second), mv)
	return err == nil && o.rules.Free(w, start)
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
	v := visitorOf(r, b.Zone)
	self := "/p/booking/" + tok
	d := view{Title: b.Title, Owner: ownerName(o.owner), Heading: b.Title, Facts: []string{durationText(int(b.EndsAt.Sub(b.StartsAt) / time.Minute))},
		When: v.when(b.StartsAt, b.EndsAt), Location: o.rules.Location, Link: s.joinLink(o, b), Name: b.Name, Email: b.Email,
		Done: doneWords[r.URL.Query().Get("done")], Cancelled: b.Status != "booked", Self: v.with(self, nil),
		ICS: self + "/event.ics", CancelURL: v.with(self+"/cancel", nil), AskCancel: v.with(self, url.Values{"cancel": {"1"}}),
		Confirm: r.URL.Query().Get("cancel") == "1", MoveRevision: moveRevision(b), ZonesURL: "/p/zones?to=" + url.QueryEscape(r.URL.RequestURI())}
	if d.Cancelled {
		d.Done = "Cancelled"
		d.Link = ""
	} else if o.rules.Callback {
		d.Facts = append(d.Facts, "Phone call — the organiser will call you")
	} else if d.Link != "" {
		if u, err := url.Parse(d.Link); err == nil {
			d.LinkHost = u.Host
		}
	}
	if d.Cancelled && o.bookable() {
		d.Again = v.with("/p/book/"+o.page.Slug, nil)
	}
	if !d.Cancelled {
		m, closed, err := s.bookingInvitation(ctx, s.q, b)
		if closed {
			d.Link, d.LinkHost = "", ""
			d.Facts = append(d.Facts, "The video invitation is closed. You can still cancel this booking.")
		} else if err == nil && o.bookable() && s.canMoveInvitation(ctx, s.q, b, m) {
			d.Move = v.with("/p/book/"+o.page.Slug, url.Values{"r": {tok}})
		}
	}
	s.render(w, http.StatusOK, "booking", d, v)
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
	if o.rules.Callback {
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
	if err != nil {
		s.message(w, r, http.StatusInternalServerError, p.Title, errorText(err))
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
		d.Facts = []string{p.Location}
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
	s.render(w, status, "poll", d, v)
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
	for _, z := range pim.CommonZones() {
		q.Set("tz", z)
		d.Zones = append(d.Zones, link{URL: to.Path + "?" + q.Encode(), Label: strings.ReplaceAll(z, "_", " ")})
	}
	s.render(w, http.StatusOK, "zones", d, v)
}
