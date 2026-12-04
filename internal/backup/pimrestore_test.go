package backup_test

import (
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/backup"
	"hearth/internal/pim"
	"hearth/internal/users"
)

// TestRestoreCalendarsAndContacts: one person's calendars, task lists and
// address books come back from a run's database part as new collections
// beside what they hold now, never over it, each item as it was; the
// restore invites nobody again; a team folder is refused as a source.
func TestRestoreCalendarsAndContacts(t *testing.T) {
	w := newWorld(t)
	person := func(name string) pim.User {
		u, err := w.a.Users.Create(w.ctx, audit.Actor{Name: "test"}, users.NewUser{Username: name, Password: "correct horse battery",
			Email: name + "@example.org"})
		if err != nil {
			t.Fatal(err)
		}
		return pim.User{ID: u.ID, Username: name, Email: name + "@example.org"}
	}
	cara, dan := person("cara"), person("dan")
	cal, err := w.a.PIM.DefaultCalendar(w.ctx, cara)
	if err != nil {
		t.Fatal(err)
	}
	crlf := func(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }
	meeting := crlf("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:plan-1\nDTSTAMP:20261101T000000Z\n" +
		"DTSTART:20301101T090000Z\nDURATION:PT1H\nSUMMARY:Planning\nORGANIZER:mailto:cara@example.org\n" +
		"ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:dan@example.org\nEND:VEVENT\nEND:VCALENDAR\n")
	// Stored as scheduling wrote it (SCHEDULE-STATUS, DTSTAMP): that text
	// is what the restore must bring back.
	stored, _, err := w.a.PIM.PutObject(w.ctx, cara, cal, "plan-1.ics", meeting, pim.Put{IfNoneMatch: true, Origin: "web"})
	if err != nil {
		t.Fatal(err)
	}
	invited, err := w.a.PIM.CopiesOf(w.ctx, dan.ID, "plan-1")
	if err != nil || len(invited) != 1 {
		t.Fatalf("dan's copy of the meeting: %d %v", len(invited), err)
	}
	books, err := w.a.PIM.Collections(w.ctx, cara, pim.KindAddressBook)
	if err != nil || len(books) != 1 {
		t.Fatalf("address books %d %v", len(books), err)
	}
	card := crlf("BEGIN:VCARD\nVERSION:3.0\nUID:card-1\nFN:Ada Lovelace\nN:Lovelace;Ada;;;\nEMAIL:ada@example.net\nEND:VCARD\n")
	if _, _, err := w.a.PIM.PutObject(w.ctx, cara, books[0], "card-1.vcf", card, pim.Put{IfNoneMatch: true, Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	before, err := w.a.PIM.Collections(w.ctx, cara, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
		t.Fatal(err)
	}
	// After the backup: the meeting is deleted.
	o, err := w.a.PIM.ObjectByUID(w.ctx, cara, cal, "plan-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.a.PIM.DeleteObject(w.ctx, cara, cal, o.URI, pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}

	danInbox, _ := w.a.PIM.Inbox(w.ctx, dan)
	danCopies, _ := w.a.PIM.CopiesOf(w.ctx, dan.ID, "plan-1")

	// Team folders hold no calendars.
	if err := w.a.Backup.QueueRestore(w.ctx, w.alice.ID, backup.RestoreAsk{Storage: "tf:1", Into: cara.ID, What: "pim"}); err == nil {
		t.Fatal("a team folder's calendars queued")
	}
	rep, err := w.a.Backup.RestorePieces(w.ctx, &w.alice.ID, backup.RestoreAsk{Storage: "home:" + itoa(cara.ID), Into: cara.ID, What: "pim"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Collections != int64(len(before)) || rep.Items != 2 || len(rep.Errors) != 0 {
		t.Fatalf("restored %d collections, %d items (%d before), errors %v", rep.Collections, rep.Items, len(before), rep.Errors)
	}
	after, err := w.a.PIM.Collections(w.ctx, cara, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2*len(before) {
		t.Fatalf("%d collections after, %d before", len(after), len(before))
	}
	var restoredCal, restoredBook pim.Collection
	for _, c := range after {
		if !strings.Contains(c.Name, "(backup ") {
			continue
		}
		switch {
		case c.Kind == pim.KindCalendar && strings.HasPrefix(c.Name, "Personal "):
			restoredCal = c
		case c.Kind == pim.KindAddressBook:
			restoredBook = c
		}
	}
	if restoredCal.ID == 0 || restoredBook.ID == 0 {
		t.Fatalf("restored collections not found: %+v", after)
	}
	back, err := w.a.PIM.ObjectByUID(w.ctx, cara, restoredCal, "plan-1")
	if err != nil || back.Data != stored.Data {
		t.Fatalf("the restored meeting differs (%v):\n%s", err, back.Data)
	}
	if c, err := w.a.PIM.ObjectByUID(w.ctx, cara, restoredBook, "card-1"); err != nil || c.Data != string(card) {
		t.Fatalf("the restored card differs (%v):\n%s", err, c.Data)
	}
	// The current calendar was not written to.
	if _, err := w.a.PIM.ObjectByUID(w.ctx, cara, cal, "plan-1"); err == nil {
		t.Fatal("the restore wrote into the current calendar")
	}
	// Nobody was invited again: dan's copies and scheduling inbox are as
	// they were before the restore.
	if got, _ := w.a.PIM.CopiesOf(w.ctx, dan.ID, "plan-1"); len(got) != len(danCopies) {
		t.Fatalf("dan has %d copies of the meeting, %d before the restore", len(got), len(danCopies))
	}
	if got, _ := w.a.PIM.Inbox(w.ctx, dan); len(got) != len(danInbox) {
		t.Fatalf("dan's scheduling inbox: %d items, %d before the restore", len(got), len(danInbox))
	}
}
