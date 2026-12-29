package appointments

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/fault"
)

// The owner's limit on how long meetings last (internal/quota
// meetings.go): a visitor is shown no length, and for a length no way,
// that booking would refuse. A place or a phone call has no limit.
func TestBookingMeetingLimit(t *testing.T) {
	e := newEnv(t)
	m := &fakeMeetings{}
	e.s.SetMeetings(m)
	ada := e.user("ada", "Africa/Lagos")
	limit := func(minutes any) {
		t.Helper()
		if _, err := e.s.pool.Exec(e.ctx, `UPDATE users SET meeting_minutes = $2 WHERE id = $1`, ada.ID, minutes); err != nil {
			t.Fatal(err)
		}
	}
	talkOnly := func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true }
	only := e.page(ada, talkOnly)
	mixed := e.page(ada, func(in *PageInput) {
		in.Rules.Location, in.Rules.Link = "", ""
		in.Rules.Meet = []Way{{Kind: wayTalk}, {Kind: wayPlace, Location: "Room 4"}}
	})
	book := func(p Page, minutes int, at, how string) error {
		_, _, err := e.s.Book(e.ctx, p.Slug, BookInput{Start: lagos(t, at), Minutes: minutes, Name: "Sam", Email: "sam@hearth.test",
			Zone: "Asia/Kolkata", Answers: []string{"The plan"}, How: how})
		return err
	}
	get := func(path string) string {
		t.Helper()
		w := bookingForm(e, path, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, w.Code)
		}
		return w.Body.String()
	}
	tooLong := func(err error) {
		t.Helper()
		if f, ok := fault.As(err); !ok || f.Code != "meeting_too_long" {
			t.Fatalf("not refused as too long: %v", err)
		}
	}
	// Booked for an hour before there was a limit.
	_, hour, err := e.s.Book(e.ctx, only.Slug, BookInput{Start: lagos(t, "2026-11-30 11:00"), Minutes: 60, Name: "Bo", Email: "bo@hearth.test", Answers: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}

	limit(30)
	// Talk alone: 60 minutes is no choice any more, however it is asked.
	for _, path := range []string{"/p/book/" + only.Slug, "/p/book/" + only.Slug + "?len=60"} {
		if text := get(path); strings.Contains(text, "len=60") || !strings.Contains(text, "30 min") {
			t.Fatalf("%s offers an hour:\n%s", path, text)
		}
	}
	tooLong(book(only, 60, "2026-11-30 09:00", ""))
	if err := book(only, 30, "2026-11-30 09:00", ""); err != nil {
		t.Fatal(err)
	}
	// With a place beside it an hour stays, in person alone.
	slot := "/p/book/" + mixed.Slug + "/" + strconv.FormatInt(lagos(t, "2026-11-30 10:00").Unix(), 10)
	if text := get(slot + "?len=30"); !strings.Contains(text, `value="talk"`) {
		t.Fatal("Talk is not offered for half an hour")
	}
	if text := get(slot + "?len=60"); strings.Contains(text, `value="talk"`) || strings.Contains(text, "Hearth Talk") || !strings.Contains(text, "Room 4") {
		t.Fatalf("an hour in person:\n%s", text)
	}
	tooLong(book(mixed, 60, "2026-11-30 10:00", wayTalk))
	if err := book(mixed, 60, "2026-11-30 10:00", wayPlace); err != nil {
		t.Fatal(err)
	}
	// A booking keeps the length it was made with when it moves.
	if _, err := e.s.Reschedule(e.ctx, hour, lagos(t, "2026-12-01 09:00")); err != nil {
		t.Fatalf("moving the hour booked before: %v", err)
	}
	// The owner is told when the page is saved.
	in := PageInput{Title: only.Title, Slug: only.Slug, Active: true, CalendarID: only.CalendarID, Rules: only.Rules}
	_, err = e.s.UpdatePage(e.ctx, ada, only.ID, in)
	tooLong(err)
	in.Rules.Durations = []int{30}
	if _, err := e.s.UpdatePage(e.ctx, ada, only.ID, in); err != nil {
		t.Fatal(err)
	}
	in = PageInput{Title: mixed.Title, Slug: mixed.Slug, Active: true, CalendarID: mixed.CalendarID, Rules: mixed.Rules}
	if _, err := e.s.UpdatePage(e.ctx, ada, mixed.ID, in); err != nil {
		t.Fatalf("a page with a place: %v", err)
	}

	// Shorter than anything the pages offer: Talk alone closes, and the
	// other goes on without it.
	limit(10)
	pages, err := e.s.Pages(e.ctx, ada)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pages {
		if len(p.Unavailable) != 1 || p.Closed != (p.ID == only.ID) {
			t.Fatalf("%+v", p)
		}
	}
	if text := get("/p/book/" + only.Slug); !strings.Contains(text, "Not taking bookings") {
		t.Fatalf("a page nothing can be booked on:\n%s", text)
	}
	limit(-1)
	if err := book(only, 30, "2026-12-02 09:00", ""); err != nil {
		t.Fatalf("own No limit: %v", err)
	}
	if n := len(m.made); n != 3 || m.made[0].end.Sub(m.made[0].start) != time.Hour {
		t.Fatalf("%d meetings made", n)
	}
}
