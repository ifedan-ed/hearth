package appointments

import (
	"testing"

	"hearth/internal/mail/mailtest"
)

// TestBookerMailsGolden: each of the booker's mails matches its golden
// parts and keeps the mail design's rules.
func TestBookerMailsGolden(t *testing.T) {
	const site = "https://cloud.example.org"
	base := bookerMail{Title: "Office hours", Owner: "Ada Obi", When: "Tuesday 15 December 2026, 09:00 to 09:30 (Africa/Lagos)",
		Location: "Room 4", Link: site + "/talk/m/abc"}
	for name, m := range map[string]bookerMail{
		"booking-booked":    {Booked: true, Manage: site + "/p/booking/tok"},
		"booking-moved":     {Moved: true, Manage: site + "/p/booking/tok"},
		"booking-cancelled": {Cancelled: true, Move: site + "/p/book/ada"},
		"booking-by-owner":  {Cancelled: true, ByOwner: true, Move: site + "/p/book/ada"},
		"booking-reminder":  {Manage: site + "/p/booking/tok"},
	} {
		m.Title, m.Owner, m.When, m.Location, m.Link = base.Title, base.Owner, base.When, base.Location, base.Link
		if m.Cancelled {
			m.Link = ""
		}
		msg, err := m.letter(site).Message("sam@example.org")
		if err != nil {
			t.Fatal(err)
		}
		mailtest.Golden(t, name, msg)
	}
}
