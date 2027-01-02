package caldav_test

import (
	"context"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/db/store"
)

// A calendar app deleting a calendar cancels its bookings as the web does,
// and cannot delete the last one.
func TestDeleteCalendarWithBookings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.user("ada", "Ada")
	u := e.pimUser(w)
	if _, err := e.app.PIM.DefaultCalendar(ctx, u); err != nil {
		t.Fatal(err)
	}
	must(t, e.do(w, "MKCALENDAR", "/remote.php/dav/calendars/ada/clinic/", ""), 201)
	cal, _ := e.collAt(w, davRoot+"/calendars/ada/clinic/")
	rules := appointments.Rules{Durations: []int{30}, Zone: "UTC", Horizon: 30, Step: 30}
	for d := range rules.Weekly {
		rules.Weekly[d] = []appointments.Span{{From: "00:00", To: "23:30"}}
	}
	p, err := e.app.Appointments.CreatePage(ctx, u, appointments.PageInput{Title: "Visit", Active: true, CalendarID: cal.ID, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	day := time.Now().UTC().AddDate(0, 0, 3).Truncate(24 * time.Hour)
	b, _, err := e.app.Appointments.Book(ctx, p.Slug, appointments.BookInput{Start: day.Add(10 * time.Hour), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	must(t, e.do(w, "DELETE", "/remote.php/dav/calendars/ada/clinic/", ""), 204)
	if r, err := store.New(e.app.Pool).ApptBookingByID(ctx, b.ID); err != nil || r.Status != "cancelled" {
		t.Fatalf("%s %v", r.Status, err)
	}
	must(t, e.do(w, "DELETE", "/remote.php/dav/calendars/ada/personal/", ""), 409)
}
