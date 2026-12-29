package appointments

// The steps of booking a time: the calendar (/p/book/<slug>), the details
// (/p/book/<slug>/<start>) and, once booked, the booking's own page
// (public.go). Moving a booking (?r=<its token>) goes through the same
// steps, with nothing to fill in.
//
// What someone typed is never lost to a step back or to a time taken by
// someone else: the form posts it to the calendar, which carries it in
// hidden fields to the next form. Those posts book nothing (the field
// keep says so) and store nothing. Only the button Book books.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
)

// typed is what a booker typed.
type typed struct {
	Name, First, Last, Email string
	How, Country, Phone      string
	Answers                  []string
}

// typedOf reads the form, for a page with this many questions.
func typedOf(form url.Values, questions int) typed {
	t := typed{Name: form.Get("name"), First: form.Get("first"), Last: form.Get("last"), Email: form.Get("email"),
		How: form.Get("how"), Country: form.Get("country"), Phone: form.Get("phone")}
	for i := range questions {
		t.Answers = append(t.Answers, form.Get("q"+strconv.Itoa(i)))
	}
	return t
}

// fields are what was typed as hidden fields; page is the pageKeep of the
// page it was typed for.
func (t typed) fields(page string) []field {
	out := []field{{"keep", "1"}, {"page", page}}
	add := func(name, value string) {
		if value != "" {
			out = append(out, field{name, value})
		}
	}
	add("name", t.Name)
	add("first", t.First)
	add("last", t.Last)
	add("email", t.Email)
	add("how", t.How)
	add("country", t.Country)
	add("phone", t.Phone)
	for i, a := range t.Answers {
		add("q"+strconv.Itoa(i), a)
	}
	return out
}

// fullName is the one name kept, from one field or two.
func (t typed) fullName(split bool) string {
	if split {
		return strings.Join(strings.Fields(t.First+" "+t.Last), " ")
	}
	return t.Name
}

// What the calendar says when it comes back in place of an answer.
const (
	saidTaken     = "This time is no longer free. Choose another time."
	saidTakenKept = "This time is no longer free. Choose another time: what you typed is kept."
	saidChanged   = "This booking page has changed. Choose another time and check the details before booking."
)

// visit is one request to a booking page.
type visit struct {
	o   offer
	v   visitor
	mv  *store.ApptBooking // the booking being moved, or nil
	tok string             // its token
	// minutes is the length, open whether the page can be booked.
	minutes int
	open    bool
	// going back: the form's fields come only to be kept.
	keep bool
	kept typed
	// stale: they were typed for the page as it was before a change.
	stale bool
}

// visitOf reads what a request to a booking page is about. It answers the
// request itself (ok false) when it is about nothing.
func (s *Service) visitOf(w http.ResponseWriter, r *http.Request) (x visit, ok bool) {
	ctx := r.Context()
	o, err := s.offerBySlug(ctx, r.PathValue("slug"))
	if err != nil {
		s.message(w, r, http.StatusNotFound, "Not found", "This booking page does not exist.")
		return x, false
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			s.message(w, r, http.StatusBadRequest, o.page.Title, "The form could not be read.")
			return x, false
		}
	}
	x.v = visitorOf(r, o.rules.Zone)
	if z := pim.LoadZone(r.PostForm.Get("tz")); z != nil {
		x.v.loc = z
	}
	if x.mv, x.tok, err = s.moving(ctx, r, o); err != nil {
		s.message(w, r, statusOf(err), "Cannot change booking", errorText(err))
		return x, false
	}
	if x.mv != nil {
		o = s.asMeeting(ctx, o.forBooking(*x.mv), *x.mv)
		x.open = s.meetingAvailable(ctx, o, x.mv)
		x.minutes = minutesOf(r, o, x.mv)
	} else {
		// Nobody is shown a length, or a way for a length, that booking
		// would then refuse.
		var ways []Way
		var longest time.Duration
		ways, longest, x.open = s.openWays(ctx, o)
		if x.open {
			o.rules.Durations = o.rules.lengths(ways, longest)
		}
		x.minutes = minutesOf(r, o, nil)
		if len(o.rules.Meet) > 0 {
			o.rules.Meet = slices.DeleteFunc(ways, func(w Way) bool { return !w.fits(x.minutes, longest) })
		}
	}
	x.o, x.open = o, x.open && o.bookable()
	if r.Method == http.MethodPost && x.mv == nil {
		x.kept = typedOf(r.PostForm, len(o.rules.Questions))
		if x.keep = r.PostForm.Has("keep"); x.keep && r.PostForm.Get("page") != pageKeep(o.page) {
			x.stale, x.kept = true, typedOf(nil, len(o.rules.Questions))
		}
	}
	return x, true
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

// params are what every address of this visit carries.
func (x visit) params() url.Values {
	q := url.Values{}
	if len(x.o.rules.Durations) > 1 && x.mv == nil {
		q.Set("len", strconv.Itoa(x.minutes))
	}
	if x.tok != "" {
		q.Set("r", x.tok)
	}
	return q
}

// about is the pane that stays through the steps: who, what, how long and
// how they meet.
func (x visit) about(step string) view {
	d := view{Title: x.o.page.Title, Owner: ownerName(x.o.owner), Heading: x.o.page.Title, Description: x.o.rules.Description, Step: step,
		Facts: append([]fact{{"clock", durationText(x.minutes)}}, wayFacts(x.o.rules)...)}
	if x.mv != nil {
		d.Moving = "Now: " + x.v.span(x.mv.StartsAt, x.mv.EndsAt)
	}
	return d
}

// wayFacts are how a page's meetings are held, as lines under its title.
// One way is said in full; of several, the names, as the booker will pick.
func wayFacts(r Rules) []fact {
	ways := r.Ways()
	if len(ways) > 1 {
		var names []string
		for i, w := range ways {
			n := w.name()
			if w.Kind != wayTalk && w.Kind != wayPlugNmeet && w.Kind != wayConference && i > 0 {
				n = strings.ToLower(n)
			}
			if !slices.ContainsFunc(names, func(x string) bool { return strings.EqualFold(x, n) }) {
				names = append(names, n)
			}
		}
		text, last := names[0], len(names)-1
		if last > 0 {
			text = strings.Join(names[:last], ", ") + " or " + names[last]
		}
		out := []fact{{ways[0].icon(), text}}
		for _, w := range ways {
			if w.Recording {
				out = append(out, fact{"video", "A " + w.name() + " meeting may be recorded"})
			}
		}
		return out
	}
	if len(ways) == 0 {
		return nil
	}
	w := ways[0]
	switch w.Kind {
	case wayPlace:
		return []fact{{"pin", w.Location}}
	case wayCall:
		return []fact{{"phone", "Phone call — the organiser will call you"}}
	case wayCallMe:
		return []fact{{"phone", "Phone call — you call the organiser"}}
	}
	text := "Video meeting"
	if n := serviceNames[w.key()]; n != "" {
		text += " with " + n
	}
	if w.Recording {
		// Bookers learn before booking that the meeting may be recorded.
		text += ", which may be recorded"
	}
	out := []fact{{"video", text}}
	if r.VisitorsWait {
		out = append(out, fact{"clock", "You wait at the link until the organiser lets you in"})
	}
	if w.Location != "" {
		out = append(out, fact{"pin", w.Location})
	}
	return out
}

// calendarStep is the first step's page.
func (s *Service) calendarStep(ctx context.Context, x visit, p picked) (view, error) {
	d := x.about("time")
	d.Clock = x.v.clock(s.now(), false)
	if !x.open {
		d.Closed = "Not taking bookings"
		return d, nil
	}
	keep := x.params()
	if x.keep {
		d.Kept = x.kept.fields(pageKeep(x.o.page))
	} else if x.mv == nil && len(x.o.rules.Durations) > 1 {
		for _, m := range x.o.rules.Durations {
			d.Lengths = append(d.Lengths, link{URL: x.v.with("/p/book/"+x.o.page.Slug, url.Values{"len": {strconv.Itoa(m)}}), Label: durationText(m), On: m == x.minutes})
		}
	}
	err := s.calendar(ctx, &d, x.o, x.v, x.minutes, p, x.mv, keep)
	return d, err
}

// showCalendar answers with the calendar, saying said above it.
func (s *Service) showCalendar(w http.ResponseWriter, r *http.Request, x visit, p picked, status int, said string) {
	d, err := s.calendarStep(r.Context(), x, p)
	if err != nil {
		s.log.WarnContext(r.Context(), "booking page's free times", "page", x.o.page.ID, "err", err)
		s.message(w, r, http.StatusInternalServerError, x.o.page.Title, errorText(err))
		return
	}
	d.Error = said
	// The zone chooser comes back to the calendar as it stands, also when
	// the calendar stands in for a form.
	back := x.params()
	switch {
	case !p.day.IsZero():
		back.Set("d", p.day.Format(time.DateOnly))
	case !p.start.IsZero():
		back.Set("d", p.start.Format(time.DateOnly))
	case !p.month.IsZero():
		back.Set("m", p.month.Format("2006-01"))
	}
	d.ZonesURL = "/p/zones?to=" + url.QueryEscape(x.v.with("/p/book/"+x.o.page.Slug, back))
	s.render(r.Context(), w, status, "book", d, x.v)
}

// serveBook is the page's calendar. A POST is the same page carrying what
// was typed in the form.
func (s *Service) serveBook(w http.ResponseWriter, r *http.Request) {
	x, ok := s.visitOf(w, r)
	if !ok {
		return
	}
	said := ""
	if x.stale {
		said = saidChanged
	}
	p := pickedOf(r.URL.Query(), x.v)
	s.showCalendar(w, r, x, p, http.StatusOK, said)
}

// formStep is the second step's page for a meeting at start.
func (x visit) formStep(start time.Time) view {
	d := x.about("details")
	end := start.Add(time.Duration(x.minutes) * time.Minute)
	d.When = x.v.shown(start, end)
	back := x.params()
	back.Set("d", start.In(x.v.loc).Format(time.DateOnly))
	back.Set("t", strconv.FormatInt(start.Unix(), 10))
	d.Back = x.v.with("/p/book/"+x.o.page.Slug, back) + "#chosen"
	if x.mv != nil {
		d.MoveRevision = moveRevision(*x.mv)
		return d
	}
	rules := x.o.rules
	d.PageRevision, d.PageKeep = pageRevision(x.o.page, start, x.minutes), pageKeep(x.o.page)
	d.typed, d.SplitName, d.Questions = x.kept, rules.SplitName, rules.Questions
	if len(d.Answers) != len(d.Questions) {
		d.Answers = make([]string, len(d.Questions))
	}
	ways := rules.Ways()
	for _, w := range ways {
		d.AskPhone = d.AskPhone || w.Kind == wayCall
		if len(ways) > 1 {
			d.Ways = append(d.Ways, wayView{Key: w.key(), Icon: w.icon(), Name: w.choice(d.Owner), Note: w.note(d.Owner, rules.VisitorsWait), On: d.How == w.key(), Phone: w.Kind == wayCall})
		}
	}
	if d.AskPhone {
		d.Countries = countries
		if d.Country == "" && d.Phone == "" {
			d.Country = x.v.phoneCountry()
		}
	}
	return d
}

// refused puts a refusal on the form, at the field it is about.
func (d *view) refused(err error) {
	d.Error = errorText(err)
	if f, ok := fault.As(err); ok {
		switch f.Code {
		case "name", "email", "phone", "how":
			d.Bad = f.Code
		}
	}
}

// serveForm is one time chosen: the booker's details, and booking it (or
// moving their booking to it).
func (s *Service) serveForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	unix, err := strconv.ParseInt(r.PathValue("start"), 10, 64)
	if err != nil {
		s.message(w, r, http.StatusNotFound, "Not found", "This time does not exist.")
		return
	}
	x, ok := s.visitOf(w, r)
	if !ok {
		return
	}
	start := time.Unix(unix, 0)
	at := picked{day: x.v.midnight(start.In(x.v.loc).Date())}
	length := time.Duration(x.minutes) * time.Minute
	if r.Method == http.MethodGet || x.keep {
		switch {
		case !x.open:
			s.showCalendar(w, r, x, at, http.StatusOK, "")
		case !s.stillFree(ctx, x.o, start, length, x.mv):
			said := saidTaken
			if x.keep {
				said = saidTakenKept
			}
			s.showCalendar(w, r, x, at, http.StatusOK, said)
		default:
			d := x.formStep(start)
			if x.stale {
				d.Error = "This booking page has changed. Check the details before booking."
			}
			s.render(r.Context(), w, http.StatusOK, "form", d, x.v)
		}
		return
	}
	d := x.formStep(start)
	if x.mv == nil && (len(r.PostForm["pageRevision"]) != 1 || r.PostForm.Get("pageRevision") != d.PageRevision) {
		// Answers to other questions, or to another owner: not kept.
		s.showCalendar(w, r, x, at, http.StatusConflict, saidChanged)
		return
	}
	to := x.kept.Email
	if x.mv != nil {
		to = x.mv.Email
	}
	var refused error
	if !s.allowed(ctx, "book:"+r.PathValue("slug")) {
		refused = ErrBusy
	} else if !s.addressAllowed(ctx, to) {
		refused = ErrAddressBusy
	}
	if refused != nil {
		d.Error = errorText(refused)
		s.render(r.Context(), w, http.StatusTooManyRequests, "form", d, x.v)
		return
	}
	if x.mv != nil {
		s.move(w, r, x, start, at, d)
		return
	}
	in := BookInput{Start: start, Minutes: x.minutes, Name: x.kept.fullName(x.o.rules.SplitName), Email: x.kept.Email, Zone: x.v.loc.String(),
		How: x.kept.How, Phone: x.kept.Phone, Country: x.kept.Country, Answers: append([]string(nil), x.kept.Answers...)}
	_, token, err := s.bookOffer(ctx, x.o, in)
	switch {
	case err == nil:
		http.Redirect(w, r, x.v.with("/p/booking/"+token, url.Values{"done": {"booked"}}), http.StatusSeeOther)
	case errors.Is(err, ErrBookingChanged):
		// The visitor has no confirmation link. Do not offer to
		// submit the same reservation again while its status is unclear.
		s.message(w, r, http.StatusConflict, "Booking not confirmed",
			"This booking changed while it was being saved. Contact the organiser to check its status.")
	case errors.Is(err, ErrSlotTaken):
		// Someone was quicker: the day as it is now, with everything typed.
		x.keep = true
		s.showCalendar(w, r, x, at, http.StatusConflict, saidTakenKept)
	case errors.Is(err, ErrUnavailable):
		// The page changed or closed while the form was open.
		if again, ok := s.visitOf(w, r); ok {
			again.keep = false
			s.showCalendar(w, r, again, at, http.StatusConflict, saidChanged)
		}
	default:
		d.refused(err)
		s.render(r.Context(), w, statusOf(err), "form", d, x.v)
	}
}

// move is Move here: the booking of the link goes to start.
func (s *Service) move(w http.ResponseWriter, r *http.Request, x visit, start time.Time, at picked, d view) {
	ctx := r.Context()
	_, err := s.rescheduleBooking(ctx, x.tok, *x.mv, start)
	switch {
	case err == nil:
		http.Redirect(w, r, x.v.with("/p/booking/"+x.tok, url.Values{"done": {"moved"}}), http.StatusSeeOther)
	case errors.Is(err, ErrSlotTaken):
		s.showCalendar(w, r, x, at, http.StatusConflict, saidTaken)
	case errors.Is(err, ErrBookingChanged), errors.Is(err, ErrUnavailable):
		s.message(w, r, statusOf(err), "Cannot change booking", errorText(err))
	default:
		// A visitor can be holding the form when the organiser
		// ends the meeting. Return to the unchanged booking and
		// its cancellation link instead of offering a futile retry.
		if errors.Is(err, ErrMeetingUnavailable) {
			if _, closed, _ := s.bookingInvitation(ctx, s.q, *x.mv); closed {
				http.Redirect(w, r, x.v.with("/p/booking/"+x.tok, nil), http.StatusSeeOther)
				return
			}
		}
		d.refused(err)
		s.render(r.Context(), w, statusOf(err), "form", d, x.v)
	}
}

// stillFree says whether a time is still offered (for the form, before
// the booker types anything; booking checks again under the lock).
func (s *Service) stillFree(ctx context.Context, o offer, start time.Time, length time.Duration, mv *store.ApptBooking) bool {
	w, err := s.window(ctx, s.q, o, length, start, start.Add(time.Second), mv)
	return err == nil && o.rules.Free(w, start)
}
