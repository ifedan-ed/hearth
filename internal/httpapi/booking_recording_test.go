package httpapi_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/config"
	"hearth/internal/db/store"
)

// A page whose plugNmeet meetings may be recorded says so before anyone
// books: with its one way, and among several on the choice itself. The
// confirmation says it of the meeting that was made, whatever the page
// allows later; a booking by another way is told nothing.
func TestBookingToldOfRecording(t *testing.T) {
	ctx := t.Context()
	e := meetingCalendarEnv(t, func(c *config.PlugNmeet) { c.Recording = true })
	acct := e.user("recordhost", false, "user")
	owner, err := e.app.PIM.UserByID(ctx, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := e.app.PIM.DefaultCalendar(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	var week [7][]appointments.Span
	for d := range week {
		week[d] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	rules := appointments.Rules{Durations: []int{30}, Zone: "UTC", Weekly: week, Horizon: 30, Step: 30, PlugNmeet: true, PlugNmeetRecording: true}
	a, q := e.app.Appointments, store.New(e.app.Pool)
	input := func(r appointments.Rules) appointments.PageInput {
		return appointments.PageInput{Title: "Review", Slug: "review-page", Active: true, CalendarID: cal.ID, Rules: r}
	}
	page, err := a.CreatePage(ctx, owner, input(rules))
	if err != nil {
		t.Fatal(err)
	}
	visitor := e.client()
	visitor.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	start := time.Now().UTC().Truncate(time.Hour).Add(72 * time.Hour)
	slot := func(n int) string {
		return "/p/book/" + page.Slug + "/" + strconv.FormatInt(start.Add(time.Duration(n)*time.Hour).Unix(), 10)
	}
	get := func(path string) string {
		t.Helper()
		r := visitor.do(http.MethodGet, path, nil)
		if r.status != http.StatusOK {
			t.Fatalf("%s: %d", path, r.status)
		}
		return string(r.raw)
	}
	for _, path := range []string{"/p/book/" + page.Slug, slot(0)} {
		if !strings.Contains(get(path), "Video meeting with plugNmeet, which may be recorded") {
			t.Fatalf("%s does not say the meeting may be recorded", path)
		}
	}
	// Among several ways, plugNmeet not the first.
	rules.PlugNmeet, rules.PlugNmeetRecording = false, false
	rules.Meet = []appointments.Way{{Kind: "place", Location: "Room 4"}, {Kind: "plugnmeet", Recording: true}}
	if _, err := a.UpdatePage(ctx, owner, page.ID, input(rules)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(get("/p/book/"+page.Slug), "A plugNmeet meeting may be recorded") || !strings.Contains(get(slot(0)), "with the confirmation. The meeting may be recorded") {
		t.Fatal("the choice does not say the meeting may be recorded")
	}
	book := func(n int, how string) (string, store.ApptBooking) {
		t.Helper()
		html := get(slot(n))
		_, rest, _ := strings.Cut(html, `name="pageRevision" value="`)
		revision, _, _ := strings.Cut(rest, `"`)
		visitor.extra = http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
		r := visitor.do(http.MethodPost, slot(n), []byte(url.Values{"pageRevision": {revision}, "name": {"Sam"}, "email": {"sam@hearth.test"}, "how": {how}}.Encode()))
		visitor.extra = nil
		path, _, _ := strings.Cut(r.header.Get("Location"), "?")
		token, ok := strings.CutPrefix(path, "/p/booking/")
		if r.status != http.StatusSeeOther || !ok {
			t.Fatalf("booking by %s: %d", how, r.status)
		}
		b, _, err := a.BookingByToken(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		row, err := q.ApptBookingByID(ctx, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		return path, row
	}
	const told = "This meeting may be recorded"
	place, _ := book(0, "place")
	video, row := book(1, "plugnmeet")
	if row.Meeting == nil {
		t.Fatal("no meeting")
	}
	if m, err := q.TalkMeetingByToken(ctx, *row.Meeting); err != nil || !m.PlugnmeetRecording {
		t.Fatal("the meeting does not allow recording", err)
	}
	if strings.Contains(get(place), "be recorded") || !strings.Contains(get(video), told) {
		t.Fatal("the confirmations do not follow the way picked")
	}
	rules.Meet[1].Recording = false
	if _, err := a.UpdatePage(ctx, owner, page.ID, input(rules)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(get("/p/book/"+page.Slug), "be recorded") || !strings.Contains(get(video), told) {
		t.Fatal("a change to the page changed what was booked, or did not reach the next visitor")
	}
	token := strings.TrimPrefix(video, "/p/booking/")
	if !strings.Contains(get(slot(2)+"?r="+token), "which may be recorded") {
		t.Fatal("moving the booking does not say it")
	}
}
