package httpapi_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/conferenceapi"
	"hearth/internal/conferences"
	"hearth/internal/config"
)

// Bookings says how each booking's meeting with a connected account
// stands: on its way until the service made it, then open to start; or
// refused, which changing the booking's time tries again; or its account
// gone.
func TestBookingMeetingStates(t *testing.T) {
	for p, resource := range map[conferenceapi.Provider]conferenceapi.Meeting{
		conferenceapi.GoogleMeet: {ID: "spaces/Qwerty123", JoinURL: "https://meet.google.com/abc-defg-hij"},
		conferenceapi.Zoom:       {ID: "98765432101", JoinURL: "https://us02web.zoom.us/j/98765432101?pwd=visitorPass"},
		conferenceapi.Teams:      {ID: "Team_Meeting+1=", JoinURL: "https://teams.microsoft.com/meet/1234567890?p=visitorPass"},
	} {
		t.Run(string(p), func(t *testing.T) {
			ctx := t.Context()
			e := newEnv(t, func(c *config.Config) {
				c.Talk.Enabled = true
				c.Conferences = meetingRegistrations()
			})
			host, owner, cal, _ := meetingEditor(t, e)
			vendor := &calendarVendor{provider: p, resource: resource}
			grants, connect := calendarGrant(t, e, owner, vendor)
			worker, err := conferences.New(e.app.Pool, grants, e.cfg.MasterKey)
			if err != nil {
				t.Fatal(err)
			}
			id := connect()
			rules := appointments.Rules{Durations: []int{30}, Zone: "UTC", Horizon: 30, Step: 30, ConferenceProvider: string(p), ConferenceConnectionID: id}
			for d := range rules.Weekly {
				rules.Weekly[d] = []appointments.Span{{From: "00:00", To: "24:00"}}
			}
			a := e.app.Appointments
			page, err := a.CreatePage(ctx, owner, appointments.PageInput{Title: "Clinic", Active: true, CalendarID: cal.ID, Rules: rules})
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now().UTC().AddDate(0, 0, 3).Truncate(time.Hour)
			book := func(at time.Time) string {
				t.Helper()
				_, secret, err := a.Book(ctx, page.Slug, appointments.BookInput{Start: at, Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Zone: "UTC"})
				if err != nil {
					t.Fatal(err)
				}
				return secret
			}
			states := func(want string) {
				t.Helper()
				r := must(t, host.do("GET", "/api/v1/appointments/bookings", nil), 200)
				var got []string
				for _, b := range r.body["bookings"].([]any) {
					b := b.(map[string]any)
					got = append(got, b["joinState"].(string))
					if b["provider"] != string(p) || b["joinUrl"] != e.base+"/join/"+b["meeting"].(string) {
						t.Fatalf("booking %v", b)
					}
				}
				if strings.Join(got, " ") != want || strings.Contains(string(r.raw), resource.JoinURL) {
					t.Fatalf("states %v, want %s", got, want)
				}
			}
			work := func() {
				t.Helper()
				if n, err := worker.Work(ctx, 8); err != nil || n != 1 {
					t.Fatalf("worker handled %d requests: %v", n, err)
				}
			}
			book(at)
			states("preparing")
			work()
			states("open")
			vendor.refuse.Store(true)
			secret := book(at.Add(time.Hour))
			states("open preparing")
			work()
			states("open failed")
			vendor.refuse.Store(false)
			if _, err := a.Reschedule(ctx, secret, at.Add(2*time.Hour)); err != nil {
				t.Fatal(err)
			}
			states("open preparing")
			work()
			states("open open")
			if err := grants.Disconnect(ctx, owner.ID, p, id); err != nil {
				t.Fatal(err)
			}
			states("unavailable unavailable")
		})
	}
}
