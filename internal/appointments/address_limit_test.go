package appointments

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// keyLimiter lets n through for each key.
type keyLimiter struct {
	n    int
	seen map[string]int
}

func (k *keyLimiter) Allow(_ context.Context, key string) (bool, error) {
	k.seen[key]++
	return k.seen[key] <= k.n, nil
}

// Visitors can have only so much mailed to one address, over all booking
// pages: past it a booking is refused, and cancelling still works but
// sends the address nothing.
func TestAddressMailLimit(t *testing.T) {
	e := newEnv(t)
	limit := &keyLimiter{n: 3, seen: map[string]int{}}
	e.s.addressLimit = limit
	pages := []Page{e.page(e.user("ada", "Africa/Lagos"), nil), e.page(e.user("ben", "Africa/Lagos"), nil)}
	book := func(page int, at, address string) (int, string) {
		t.Helper()
		path := "/p/book/" + pages[page].Slug + "/" + strconv.FormatInt(lagos(t, at).Unix(), 10)
		fields := renderedRevision(t, e, path, "pageRevision")
		fields.Set("name", "Sam")
		fields.Set("email", address)
		fields.Set("q0", "Plans")
		w := bookingForm(e, path, fields)
		to, _, _ := strings.Cut(w.Header().Get("Location"), "?")
		return w.Code, to
	}
	code, first := book(0, "2026-11-30 09:00", "sam@hearth.test")
	if code != http.StatusSeeOther {
		t.Fatalf("first booking %d", code)
	}
	if code, _ := book(1, "2026-11-30 09:00", "Sam+more@hearth.test"); code != http.StatusSeeOther {
		t.Fatalf("second booking %d", code)
	}
	if w := bookingForm(e, first+"/cancel", renderedRevision(t, e, first+"?cancel=1", "moveRevision")); w.Code != http.StatusSeeOther {
		t.Fatalf("cancel %d", w.Code)
	}
	if n := e.jobs.run(t, kindMail); n != 3 {
		t.Fatalf("%d mails within the limit, want 3", n)
	}
	code, _ = book(1, "2026-11-30 10:00", "SAM@hearth.test")
	if code != http.StatusTooManyRequests {
		t.Fatalf("past the limit: %d", code)
	}
	if code, _ := book(1, "2026-11-30 10:00", "bo@hearth.test"); code != http.StatusSeeOther {
		t.Fatalf("another address: %d", code)
	}
	e.jobs.run(t, kindMail)
	e.mail.take()
	// The second booking cancelled: done, and nothing more goes out to Sam.
	bs, err := e.s.q.ApptBookingByToken(e.ctx, tokenHash(strings.TrimPrefix(first, "/p/booking/")))
	if err != nil || bs.Status != "cancelled" {
		t.Fatalf("first booking: %s, %v", bs.Status, err)
	}
	var uid string
	if err := e.s.pool.QueryRow(e.ctx, `SELECT event_uid FROM appt_bookings WHERE status = 'booked' AND email ILIKE 'sam%'`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	second := "/p/booking/" + e.s.bookingToken(uid)
	if w := bookingForm(e, second+"/cancel", renderedRevision(t, e, second+"?cancel=1", "moveRevision")); w.Code != http.StatusSeeOther {
		t.Fatalf("cancel past the limit %d", w.Code)
	}
	if n := e.jobs.run(t, kindMail); n != 0 {
		t.Fatalf("%d mails past the limit", n)
	}
}
