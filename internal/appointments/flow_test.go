package appointments

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var hiddenField = regexp.MustCompile(`<input type="hidden" name="([a-zA-Z0-9]+)" value="([^"]*)">`)

// hiddens are the hidden fields of a page.
func hiddens(html string) url.Values {
	out := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(html, -1) {
		out.Set(m[1], m[2])
	}
	return out
}

// unescape undoes the page's writing of a plus sign.
var unescape = strings.NewReplacer("&#43;", "+")

func slotPath(p Page, at time.Time) string {
	return "/p/book/" + p.Slug + "/" + strconv.FormatInt(at.Unix(), 10)
}

// Two people hold the form for one time. The second is told it is gone, on
// the day as it is now, with everything they typed carried to the next
// time they pick: with plain forms, as a browser without scripts sends.
func TestTakenTimeKeepsWhatWasTyped(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) {
		in.Rules.Location, in.Rules.Link = "", ""
		in.Rules.Meet = []Way{{Kind: wayPlace, Location: "Room 4"}, {Kind: wayCall}}
	})
	nine, ten := lagos(t, "2026-11-30 09:00"), lagos(t, "2026-11-30 10:00")
	fields := func(name string) url.Values {
		f := renderedRevision(t, e, slotPath(p, nine), "pageRevision")
		f.Set("page", hiddens(bookingForm(e, slotPath(p, nine), nil).Body.String()).Get("page"))
		for k, v := range map[string]string{"name": name, "email": strings.ToLower(name) + "@hearth.test", "how": wayCall, "country": "NG", "phone": "0801 234 5678", "q0": `A "quoted" plan`} {
			f.Set(k, v)
		}
		return f
	}
	sam, bo := fields("Sam"), fields("Bo")
	if w := bookingForm(e, slotPath(p, nine), sam); w.Code != http.StatusSeeOther {
		t.Fatalf("first: %d", w.Code)
	}
	w := bookingForm(e, slotPath(p, nine), bo)
	html := w.Body.String()
	if w.Code != http.StatusConflict || !strings.Contains(html, saidTakenKept) || !strings.Contains(html, ">Monday 30 November</h2>") {
		t.Fatalf("second: %d\n%s", w.Code, html)
	}
	if strings.Contains(html, ">09:00<") || !strings.Contains(html, `class="slot">10:00</button>`) {
		t.Fatal("the day was not read again")
	}
	kept := hiddens(html)
	if kept.Get("keep") != "1" || kept.Get("phone") != "0801 234 5678" || kept.Get("email") != "bo@hearth.test" {
		t.Fatalf("kept: %v", kept)
	}
	kept.Set("q0", `A "quoted" plan`) // as the browser reads it
	// Another month and back, then ten o'clock: still nothing booked.
	for _, path := range []string{"/p/book/" + p.Slug + "?m=2026-12", "/p/book/" + p.Slug + "?d=2026-11-30&t=" + strconv.FormatInt(ten.Unix(), 10)} {
		w = bookingForm(e, path, kept)
		if w.Code != http.StatusOK || hiddens(w.Body.String()).Get("email") != "bo@hearth.test" {
			t.Fatalf("%s: %d lost what was typed", path, w.Code)
		}
	}
	w = bookingForm(e, slotPath(p, ten), kept)
	html = w.Body.String()
	for _, want := range []string{`name="name" required maxlength="200" autocomplete="name" value="Bo"`, `value="bo@hearth.test"`, `value="call" required checked`,
		`<option value="NG" selected>`, `value="0801 234 5678"`, "A &#34;quoted&#34; plan</textarea>"} {
		if !strings.Contains(html, want) {
			t.Fatalf("the form lacks %s:\n%s", want, html)
		}
	}
	if bs, _ := e.s.Bookings(e.ctx, ada); len(bs) != 1 {
		t.Fatalf("carrying what was typed booked something: %d", len(bs))
	}
	bo.Set("pageRevision", hiddens(html).Get("pageRevision"))
	if w = bookingForm(e, slotPath(p, ten), bo); w.Code != http.StatusSeeOther {
		t.Fatalf("booking the other time: %d", w.Code)
	}
	if bs, _ := e.s.Bookings(e.ctx, ada); len(bs) != 2 || bs[1].Answers[1].Answer != "+234 801 234 5678" {
		t.Fatalf("%+v", bs)
	}
	// Typed for the page as it was: not carried over to other questions.
	in := PageInput{Slug: p.Slug, Title: p.Title, Active: true, CalendarID: p.CalendarID, Rules: p.Rules}
	in.Rules.Questions = []Question{{Label: "Your salary?"}}
	if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, in); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/p/book/" + p.Slug, slotPath(p, lagos(t, "2026-11-30 11:00"))} {
		if html := bookingForm(e, path, kept).Body.String(); strings.Contains(html, "bo@hearth") || strings.Contains(html, "quoted") || !strings.Contains(html, "has changed") {
			t.Fatalf("%s reused answers of an older page", path)
		}
	}
}

// The address says the month, the day and the time; a day in the
// visitor's zone can be another day than the owner's.
func TestCalendarAddress(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.Horizon = 60 })
	base := "/p/book/" + p.Slug
	get := func(q, lang string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, base+q, nil)
		r.Header.Set("Accept-Language", lang)
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", q, w.Code)
		}
		return w.Body.String()
	}
	must := func(html string, there bool, parts ...string) {
		t.Helper()
		for _, x := range parts {
			if strings.Contains(html, x) != there {
				t.Fatalf("%q there: %v\n%s", x, !there, html)
			}
		}
	}
	// November has one free day left, and no month before it.
	html := get("", "en-GB")
	must(html, true, ">November 2026</h2>", `id="next"`, `<span class="today" data-day="2026-11-29">29</span>`, `abbr="Monday">Mon</th><th scope="col" abbr="Tuesday"`, `data-times="1796025600=09:00|`)
	must(html, false, `id="prev"`, `class="times"`, ">30 Nov")
	// A time in the address: its day's times, itself with Next.
	nine := lagos(t, "2026-11-30 09:00").Unix()
	html = get("?t="+strconv.FormatInt(nine, 10), "en-US,en;q=0.9")
	must(html, true, `<li class="on" id="chosen"><span class="slot">9:00 am</span><a class="button primary next" href="/p/book/`+p.Slug+"/"+strconv.FormatInt(nine, 10)+"?", `<th scope="col" abbr="Sunday">Sun</th>`, `aria-current="true"`)
	// December, and no further than the page books.
	html = get("?m=2026-12&len=60", "de-DE")
	must(html, true, ">December 2026</h2>", `id="prev"`, `id="next"`, "len=60")
	must(get("?m=2030-01", ""), true, ">January 2027</h2>")
	must(get("?m=2030-01", ""), false, `id="next"`)
	must(get("?m=2020-01", ""), true, ">November 2026</h2>")
	must(get("?d=nonsense&t=x&m=13", ""), true, ">November 2026</h2>")
	// 09:00 in Lagos on Monday is still Sunday evening in Honolulu.
	html = get("?tz=Pacific%2FHonolulu&d=2026-11-29", "en-US")
	must(html, true, ">Sunday 29 November</h2>", ">10:00 pm</a>")
	// A day without times says so, and nothing about why.
	must(get("?d=2026-12-05", ""), true, ">Saturday 5 December</h2>", "No free times")
}

// One visitor reads one clock through every step: the list of times, the
// form, the confirmation, the zones, as their language writes it.
func TestOneClockThroughTheSteps(t *testing.T) {
	for lang, want := range map[string][2]string{"en-US,en;q=0.9": {"9:00 am", "09:00"}, "en-GB": {"09:00", "9:00 am"}, "de-DE": {"09:00", "9:00 am"}, "": {"09:00", "9:00 am"}} {
		e := newEnv(t)
		ada := e.user("ada", "Africa/Lagos")
		p := e.page(ada, nil)
		_, token, err := e.book(p, "2026-11-30 09:00", "Sam")
		if err != nil {
			t.Fatal(err)
		}
		// The next Monday's nine o'clock is still free.
		nine := lagos(t, "2026-12-07 09:00")
		for _, path := range []string{"/p/book/" + p.Slug + "?tz=Africa%2FLagos&d=2026-12-07", slotPath(p, nine) + "?tz=Africa%2FLagos", "/p/booking/" + token + "?tz=Africa%2FLagos"} {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Header.Set("Accept-Language", lang)
			w := httptest.NewRecorder()
			e.mux.ServeHTTP(w, r)
			_, page, _ := strings.Cut(strings.ReplaceAll(w.Body.String(), "\u00a0", " "), "<main")
			if w.Code != http.StatusOK || !strings.Contains(page, want[0]) || strings.Contains(page, want[1]) {
				t.Fatalf("%q at %s: want %s only\n%s", lang, path, want[0], page)
			}
		}
	}
}

// The clocks go back in Berlin on 31 October 2027: a time that comes
// twice is named with its offset, and both days' times are their own.
func TestCalendarClockChange(t *testing.T) {
	e := newEnv(t)
	e.now = time.Date(2027, 10, 30, 6, 0, 0, 0, time.UTC)
	ada := e.user("ada", "Europe/Berlin")
	p := e.page(ada, func(in *PageInput) {
		in.Rules.Zone, in.Rules.Durations = "UTC", []int{30}
		for d := range in.Rules.Weekly {
			in.Rules.Weekly[d] = []Span{{"00:00", "02:00"}}
		}
	})
	html := bookingForm(e, "/p/book/"+p.Slug+"?tz=Europe%2FBerlin&d=2027-10-31", nil).Body.String()
	_, times, _ := strings.Cut(unescape.Replace(html), `class="times"`)
	for _, want := range []string{">02:00 +02:00</a>", ">02:30 +02:00</a>", ">02:00 +01:00</a>", ">02:30 +01:00</a>"} {
		if strings.Count(times, want) != 1 {
			t.Fatalf("%s:\n%s", want, times)
		}
	}
	// The day the hour is missing: from 01:30 straight to 03:00.
	e.now = time.Date(2028, 3, 25, 6, 0, 0, 0, time.UTC)
	html = bookingForm(e, "/p/book/"+p.Slug+"?tz=Europe%2FBerlin&d=2028-03-26", nil).Body.String()
	_, times, _ = strings.Cut(html, `class="times"`)
	if !strings.Contains(times, ">01:30</a>") || strings.Contains(times, ">02:") || !strings.Contains(times, ">03:00</a>") {
		t.Fatalf("spring:\n%s", times)
	}
}

// When this month is full the first month with a free time is shown; a
// page with nothing free anywhere near says so.
func TestCalendarFindsTheFirstFreeMonth(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) {
		in.Rules.Horizon = 365
		in.Rules.Weekly = [7][]Span{}
		in.Rules.Overrides = []Override{{Date: "2027-01-12", Hours: []Span{{"09:00", "10:00"}}}}
	})
	if html := bookingForm(e, "/p/book/"+p.Slug, nil).Body.String(); !strings.Contains(html, ">January 2027</h2>") {
		t.Fatal("did not go to the first free month")
	}
	if html := bookingForm(e, "/p/book/"+p.Slug+"?m=2027-03", nil).Body.String(); !strings.Contains(html, "No free times in March 2027") {
		t.Fatal("a month asked for with nothing free")
	}
}

func TestVisitorReads(t *testing.T) {
	for accept, want := range map[string]struct {
		twelve bool
		week   time.Weekday
		phone  string
	}{
		"":                       {false, time.Monday, ""},
		"en-US,en;q=0.5":         {true, time.Sunday, ""},
		"en-GB":                  {false, time.Monday, "GB"},
		"de":                     {false, time.Monday, ""},
		"de-AT":                  {false, time.Monday, "AT"},
		"pt-BR":                  {false, time.Sunday, "BR"},
		"ar-EG":                  {true, time.Saturday, "EG"},
		"en-AU":                  {true, time.Monday, "AU"},
		"fr-CA":                  {false, time.Sunday, "CA"},
		"not a language at all;": {false, time.Monday, ""},
	} {
		v := visitor{loc: time.UTC}
		v.read(accept)
		if v.twelve != want.twelve || v.weekStart != want.week || v.phoneCountry() != want.phone {
			t.Errorf("%q: twelve %v, week from %v, phone %q", accept, v.twelve, v.weekStart, v.phoneCountry())
		}
	}
	// Where they are says more than their language, once it is known.
	lagosZone, _ := time.LoadLocation("Africa/Lagos")
	v := visitor{loc: lagosZone, fixed: true}
	v.read("en-GB")
	if v.phoneCountry() != "NG" {
		t.Error(v.phoneCountry())
	}
	v.fixed = false // the page's own zone, not theirs
	if v.phoneCountry() != "GB" {
		t.Error(v.phoneCountry())
	}
}

func TestPreview(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := strconv.FormatInt(e.calendar(ada).ID, 10)
	draft := `{"title":"Not saved <b>yet</b>","rules":{"durations":[30],"zone":"Africa/Lagos","weekly":[[],[{"from":"09:00","to":"10:00"}],[],[],[],[],[]],
		"horizon":30,"step":30,"busyCalendars":[` + cal + `],"meet":[{"kind":"call"},{"kind":"conference","provider":"zoom"},{"kind":"link"}],"questions":[{"label":"What about?"}]}}`
	for step, want := range map[string]string{"time": ">Monday 30 November</h2>", "details": "What about?", "done": "Sam Okafor"} {
		html, err := e.s.Preview(e.ctx, ada, draft, step, "en-GB")
		if err != nil {
			t.Fatal(step, err)
		}
		if !strings.Contains(html, want) || !strings.Contains(html, "Not saved &lt;b&gt;yet&lt;/b&gt;") || strings.Contains(html, "<script") || !strings.Contains(html, " inert>") {
			t.Fatalf("%s:\n%s", step, html)
		}
	}
	for _, bad := range []string{"", "{}", `{"rules":{"durations":[30],"zone":"UTC","step":0,"horizon":1}}`} {
		if _, err := e.s.Preview(e.ctx, ada, bad, "time", ""); err == nil {
			t.Errorf("%q drawn", bad)
		}
	}
	if !strings.Contains(PreviewCSP, "style-src 'sha256-") || !strings.HasSuffix(PreviewCSP, "; sandbox allow-same-origin") || strings.Contains(PreviewCSP, "script-src") {
		t.Fatal(PreviewCSP)
	}
	if ps, _ := e.s.Pages(e.ctx, ada); len(ps) != 0 {
		t.Fatal("a preview was saved")
	}
}
