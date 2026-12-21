package httpapi_test

import (
	"bytes"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// Find a real repeated hour within the booking horizon in either hemisphere.
// Starting half an hour before the transition makes the two local clock
// readings of a one-hour event identical.
func bookingRepeatedStart(t *testing.T) time.Time {
	t.Helper()
	now := time.Now()
	for _, name := range []string{"Europe/Berlin", "America/New_York", "Australia/Sydney"} {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		probe := now.Add(72 * time.Hour).In(loc)
		_, change := probe.ZoneBounds()
		if change.IsZero() || change.Sub(now) > 350*24*time.Hour {
			continue
		}
		_, before := probe.Zone()
		_, after := change.Zone()
		if before-after == 3600 {
			return change.Add(-30 * time.Minute)
		}
	}
	t.Fatal("no upcoming repeated hour within the booking horizon")
	return time.Time{}
}

func TestPlugNmeetBookingRepeatedHour(t *testing.T) {
	ctx := t.Context()
	e := meetingCalendarEnv(t)
	e.user("autumnhost", false, "user")
	acct := e.setProfile("autumnhost", "Autumn Host", "autumnhost@hearth.test")
	owner, err := e.app.PIM.UserByID(ctx, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := e.app.PIM.DefaultCalendar(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	start := bookingRepeatedStart(t)
	zone := start.Location().String()
	var week [7][]appointments.Span
	for d := range week {
		week[d] = []appointments.Span{{From: "00:00", To: "05:00"}}
	}
	a := e.app.Appointments
	page, err := a.CreatePage(ctx, owner, appointments.PageInput{Title: "Repeated hour", Active: true, CalendarID: cal.ID,
		Rules: appointments.Rules{Durations: []int{60}, Zone: zone, Weekly: week, Horizon: 365, Step: 30, PlugNmeet: true}})
	if err != nil {
		t.Fatal(err)
	}
	visitor := e.client()
	visitor.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	slot := "/p/book/" + page.Slug + "/" + strconv.FormatInt(start.Unix(), 10)
	get := visitor.do(http.MethodGet, slot, nil)
	_, hidden, found := strings.Cut(string(get.raw), "<input type=\"hidden\" name=\"pageRevision\" value=\"")
	revision, _, closed := strings.Cut(hidden, "\"")
	if get.status != http.StatusOK || !found || !closed || len(revision) != 43 {
		t.Fatal("expected a booking form for the repeated hour")
	}
	form := url.Values{"pageRevision": {revision}, "name": {"Sam"}, "email": {"sam@hearth.test"}, "tz": {zone}}
	visitor.extra = http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	post := visitor.do(http.MethodPost, slot, []byte(form.Encode()))
	path, _, _ := strings.Cut(post.header.Get("Location"), "?")
	token, ok := strings.CutPrefix(path, "/p/booking/")
	if post.status != http.StatusSeeOther || !ok || token == "" {
		t.Fatalf("public booking failed in %s, status %d", zone, post.status)
	}
	b, movable, err := a.BookingByToken(ctx, token)
	if err != nil || !movable || !b.Start.Equal(start) || !b.End.Equal(start.Add(time.Hour)) {
		t.Fatal("booking did not survive its first calendar write", err)
	}
	q := store.New(e.app.Pool)
	row, err := q.ApptBookingByID(ctx, b.ID)
	if err != nil || row.Meeting == nil {
		t.Fatal("booking has no invitation", err)
	}
	meeting := *row.Meeting
	check := func(want time.Time) string {
		t.Helper()
		obj, err := e.app.PIM.Object(ctx, owner, cal, b.EventURI)
		if err != nil {
			t.Fatal(err)
		}
		if saved, cancelled := pim.MeetingOf(obj.Data); saved != meeting || cancelled {
			t.Fatal("calendar invitation was dropped or cancelled")
		}
		download := visitor.do(http.MethodGet, path+"/event.ics", nil)
		if download.status != http.StatusOK || !bytes.Contains(download.raw, []byte("/meet/"+meeting)) {
			t.Fatal("visitor invitation lost its meeting link")
		}
		for name, data := range map[string][]byte{"calendar": []byte(obj.Data), "download": download.raw} {
			occ, ok := pim.FirstOccurrence(data, time.UTC)
			if !ok || !occ.Start.Equal(want) || !occ.End.Equal(want.Add(time.Hour)) {
				t.Fatalf("%s has wrong occurrence in %s: %v to %v", name, zone, occ.Start, occ.End)
			}
		}
		m, err := q.TalkMeetingByToken(ctx, meeting)
		if err != nil || m.EndedAt != nil || m.PlugnmeetRoomID == nil || !m.StartsAt.Equal(want) || m.EndsAt == nil || !m.EndsAt.Equal(want.Add(time.Hour)) {
			t.Fatal("the meeting link does not match the booking", err)
		}
		view := visitor.do(http.MethodGet, "/api/v1/talk/meet/"+meeting, nil)
		if view.status != http.StatusOK || view.body["provider"] != "plugnmeet" || view.body["calls"] != true || view.body["ended"] != false {
			t.Fatal("visitor cannot use the original meeting invitation")
		}
		return *m.PlugnmeetRoomID
	}
	rooms := map[string]bool{check(start): true}
	for _, next := range []time.Time{start.AddDate(0, 0, 1), start} {
		if _, err := a.Reschedule(ctx, token, next); err != nil {
			t.Fatal(err)
		}
		room := check(next)
		if rooms[room] {
			t.Fatal("booking move reused a retired room")
		}
		rooms[room] = true
	}
	if _, err := a.CancelByToken(ctx, token); err != nil || readMeeting(t, e, meeting).ended == nil {
		t.Fatal("cancellation did not retire the meeting", err)
	}
}
