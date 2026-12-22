package appointments

import (
	"fmt"
	"strings"
	"testing"

	"hearth/internal/talk"
)

// The owner is told of what a booker does by a notification that opens
// that booking and by a mail with who, when, the answers and the
// meeting's link, for a meeting of the booking's own and for an address
// typed on the page. A cancellation offers no link and opens the past
// list. The page can turn the mails off, never the notifications.
func TestOwnerMail(t *testing.T) {
	for _, kind := range []string{"talk", "typed link", "off"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			// Talk's meetings are kept to the database's own clock.
			day := bookingMonday(e)
			e.s.SetMeetings(talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}}))
			ada := e.user("ada", "Africa/Lagos")
			link := "https://meet.example.net/abc"
			p := e.page(ada, func(in *PageInput) {
				in.Rules.OwnerMailOff = kind == "off"
				if kind == "talk" {
					in.Rules.Link, in.Rules.TalkMeeting = "", true
				}
			})
			b, token, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			if kind == "talk" {
				list, err := e.s.Bookings(e.ctx, ada)
				link = one(t, "booked", list, err).JoinURL
				if !strings.HasPrefix(link, "https://hearth.test/meet/") {
					t.Fatalf("link %q", link)
				}
			}
			at := fmt.Sprintf("/appointments/bookings?booking=%d", b.ID)
			past := strings.Replace(at, "?", "/past?", 1)
			for i, step := range []struct {
				subject, open string
				do            func() error
				joins         bool
			}{
				{"New booking: Office hours, Sam", at, func() error { return nil }, true},
				{"Booking moved: Office hours, Sam", at, func() error {
					_, err := e.s.Reschedule(e.ctx, token, lagos(t, day+" 11:00"))
					return err
				}, true},
				{"Booking cancelled: Office hours, Sam", past, func() error {
					_, err := e.s.CancelByToken(e.ctx, token)
					return err
				}, false},
			} {
				if err := step.do(); err != nil {
					t.Fatal(err)
				}
				if len(e.notes.links) != i+1 || e.notes.links[i] != step.open {
					t.Fatalf("notifications open %v, want %s", e.notes.links, step.open)
				}
				e.jobs.run(t, kindMail)
				mine := 0
				for _, m := range e.mail.take() {
					if m.To != "ada@hearth.test" {
						continue
					}
					mine++
					if m.Subject != step.subject || m.ReplyTo != "sam@hearth.test" || !strings.Contains(m.Text, "sam@hearth.test") ||
						!strings.Contains(m.Text, "The plan") || !strings.Contains(m.Text, "(Africa/Lagos)") ||
						!strings.Contains(m.Text, "https://hearth.test"+step.open) || strings.Contains(m.Text, link) != step.joins ||
						strings.Contains(m.HTML, `href="`+link+`"`) != step.joins || strings.Contains(m.Text, "/p/booking/") {
						t.Fatalf("%s\n%s", m.Subject, m.Text)
					}
				}
				if want := map[bool]int{true: 0, false: 1}[kind == "off"]; mine != want {
					t.Fatalf("%d mails to the owner, want %d", mine, want)
				}
			}
		})
	}
}
