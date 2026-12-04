package caldav_test

import (
	"context"
	"testing"

	"hearth/internal/caldav"
	"hearth/internal/pim"
)

// X-Hearth-Import: true brings a meeting in as a record: stored exactly
// as sent, and nobody hears of it, neither when it is written nor when it
// is deleted. The same write without it invites the attendee here.
func TestImportHeaderIsQuiet(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada", "Ada"), e.user("bob", "Bob")
	meeting := func(uid string) string {
		return ics(uid, "DTSTART:20991201T090000Z\nDURATION:PT1H\nSUMMARY:Planning\nSEQUENCE:4\n"+
			"ORGANIZER:mailto:ada@example.org\nATTENDEE;PARTSTAT=ACCEPTED:mailto:ada@example.org\n"+
			"ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:bob@example.org")
	}
	inbox := func() int {
		t.Helper()
		in, err := e.app.PIM.Inbox(context.Background(), pim.User{ID: bob.id, Username: "bob"})
		if err != nil {
			t.Fatal(err)
		}
		return len(in)
	}
	const path = "/remote.php/dav/calendars/ada/personal/"
	imported := meeting("old-1")
	must(t, e.do(ada, "PUT", path+"old-1.ics", imported, "Content-Type", "text/calendar", caldav.ImportHeader, "true"), 201)
	if got := must(t, e.do(ada, "GET", path+"old-1.ics", ""), 200); got.body != imported {
		t.Errorf("stored as\n%s\nnot as sent\n%s", got.body, imported)
	}
	must(t, e.do(ada, "PUT", path+"old-1.ics", meeting("old-1")+"", "Content-Type", "text/calendar", caldav.ImportHeader, "true"), 204)
	must(t, e.do(ada, "DELETE", path+"old-1.ics", "", caldav.ImportHeader, "true"), 204)
	if n := inbox(); n != 0 {
		t.Fatalf("bob heard of an imported meeting: %d items", n)
	}
	// The control: an ordinary client's write invites him.
	must(t, e.do(ada, "PUT", path+"new-1.ics", meeting("new-1"), "Content-Type", "text/calendar"), 201)
	if n := inbox(); n != 1 {
		t.Fatalf("an ordinary write: %d items in bob's inbox, want 1", n)
	}
}
