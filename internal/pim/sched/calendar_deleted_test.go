package sched_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// meeting is an event of an hour: lines are its ORGANIZER, ATTENDEEs, RRULE.
func meeting(uid, start string, lines ...string) string {
	return "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//test//EN\nBEGIN:VEVENT\nUID:" + uid + "\nDTSTAMP:20260101T000000Z\nDTSTART:" + start +
		"\nDURATION:PT1H\nSUMMARY:" + uid + "\n" + strings.Join(lines, "\n") + "\nEND:VEVENT\nEND:VCALENDAR\n"
}

const byAda, askBob, askCarol = "ORGANIZER:mailto:ada@example.org", "ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:bob@example.org", "ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:carol@example.net"

func (e *env) calendar(u pim.User, name string) pim.Collection {
	e.t.Helper()
	e.personal(u) // the last calendar cannot go
	c, err := e.p.CreateCollection(e.ctx, u, pim.NewCollection{Name: name, Kind: pim.KindCalendar})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

// stamp is a time as an event writes it, so many days from now.
func stamp(days int) string { return time.Now().UTC().AddDate(0, 0, days).Format("20060102T150405Z") }

// cancels runs the waiting mails and answers "address title" of each
// cancellation, sorted; any other mail fails the test.
func (e *env) cancels() []string {
	e.t.Helper()
	e.jobs.run(e.t, "pim.imip")
	var out []string
	for _, m := range e.mail.take() {
		if m.Method != "CANCEL" {
			e.t.Errorf("a %q mail to %s: %s", m.Method, m.To, m.Subject)
		}
		cal, err := pim.ParseICS(m.Calendar)
		if err != nil {
			e.t.Fatal(err)
		}
		out = append(out, m.To+" "+cal.Children[0].Props.Get("UID").Value)
	}
	slices.Sort(out)
	return out
}

// Deleting a calendar calls off the meetings to come its owner organizes,
// as deleting each would: once each, and nothing else says a word.
func TestCalendarDeletedCancelsMeetings(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	work, home := e.calendar(ada, "Work"), e.personal(ada)
	bobCal, bobTwo := e.personal(bob), e.calendar(bob, "Second")
	put := func(u pim.User, c pim.Collection, data string) {
		t.Helper()
		uid := strings.Split(strings.SplitAfter(data, "\nUID:")[1], "\n")[0]
		if err := e.put(u, c, uid+".ics", data); err != nil {
			t.Fatal(uid, err)
		}
	}
	put(ada, work, meeting("single", stamp(5), byAda, askBob, askCarol))
	put(ada, work, meeting("running-series", stamp(-20), byAda, askCarol, "RRULE:FREQ=WEEKLY"))
	put(ada, work, meeting("long-series", stamp(-20), byAda, askCarol, "RRULE:FREQ=WEEKLY;COUNT=5"))
	put(ada, work, meeting("past", stamp(-5), byAda, askBob, askCarol))
	put(ada, work, meeting("just-over", time.Now().UTC().Add(-2*time.Hour).Format("20060102T150405Z"), byAda, askCarol))
	put(ada, work, meeting("past-series", stamp(-50), byAda, askCarol, "RRULE:FREQ=WEEKLY;COUNT=3"))
	put(ada, work, meeting("called-off", stamp(5), byAda, askCarol, "STATUS:CANCELLED"))
	put(ada, work, meeting("alone", stamp(5)))
	put(ada, work, meeting("client-sends", stamp(5), "ORGANIZER;SCHEDULE-AGENT=CLIENT:mailto:ada@example.org", askCarol))
	put(ada, work, meeting("invited", stamp(5), "ORGANIZER:mailto:zoe@example.net", "ATTENDEE;PARTSTAT=ACCEPTED:mailto:ada@example.org", askCarol))
	put(ada, home, meeting("elsewhere", stamp(5), byAda, askCarol))
	// Kept in both of Ada's calendars: it goes on in the other.
	put(ada, work, meeting("twice", stamp(5), byAda, askCarol))
	put(ada, home, meeting("twice", stamp(5), byAda, askCarol))
	// Bob keeps the single one in two calendars.
	copies, _ := e.p.CopiesOf(e.ctx, bob.ID, "single")
	if len(copies) != 1 {
		t.Fatalf("bob's copies %+v", copies)
	}
	if err := e.put(bob, bobTwo, "again.ics", copies[0].Data); err != nil {
		t.Fatal(err)
	}
	e.jobs.take("pim.imip")
	before := len(e.notes.list())

	if n, err := e.p.Upcoming(e.ctx, ada, work.ID); err != nil || n != (pim.Upcoming{Meetings: 3}) {
		t.Fatalf("%+v to come, %v", n, err)
	}
	if err := e.p.DeleteCollection(e.ctx, ada, work.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := e.cancels(), []string{"carol@example.net long-series", "carol@example.net running-series", "carol@example.net single"}; !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
	for _, c := range []struct {
		cal  pim.Collection
		uri  string
		want bool
	}{{bobCal, copies[0].URI, true}, {bobTwo, "again.ics", true}} {
		p := e.get(bob, c.cal, c.uri).Children[0].Props.Get("STATUS")
		if (p != nil && p.Value == "CANCELLED") != c.want {
			t.Errorf("bob's copy in %s: %v", c.cal.Name, p)
		}
	}
	if past, _ := e.p.CopiesOf(e.ctx, bob.ID, "past"); len(past) != 1 || strings.Contains(past[0].Data, "CANCELLED") {
		t.Errorf("bob's copy of the past one: %+v", past)
	}
	if got := e.notes.list()[before:]; len(got) != 1 || got[0].user != bob.ID || got[0].subject != "Ada cancelled single" {
		t.Errorf("notifications %+v", got)
	}
	if waiting := e.jobs.take("pim.decline_later"); len(waiting) != 0 {
		t.Errorf("a declined answer waits: %+v", waiting)
	}
}

// A delete that fails tells nobody; one person who cannot be told does not
// keep it from the others; a person it is shared with cancels nothing.
func TestCalendarDeletedMeetingFailures(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	work := e.calendar(ada, "Work")
	for i := range 3 {
		uid := fmt.Sprintf("m%d", i)
		if err := e.put(ada, work, uid+".ics", meeting(uid, stamp(3), byAda, askCarol)); err != nil {
			t.Fatal(err)
		}
	}
	e.jobs.take("pim.imip")
	if _, err := e.p.ShareWith(e.ctx, ada, work.ID, "user", bob.ID, true); err != nil {
		t.Fatal(err)
	}
	if n, err := e.p.Upcoming(e.ctx, bob, work.ID); err != nil || n != (pim.Upcoming{}) {
		t.Fatalf("bob would cancel %+v, %v", n, err)
	}
	if err := e.p.DeleteCollection(e.ctx, bob, work.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.cancels(); len(got) != 0 {
		t.Fatalf("leaving it told %q", got)
	}

	if _, err := e.pool.Exec(e.ctx, `CREATE FUNCTION no_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no'; END $$;
		CREATE TRIGGER no_delete BEFORE DELETE ON pim_collections FOR EACH ROW EXECUTE FUNCTION no_delete()`); err != nil {
		t.Fatal(err)
	}
	if err := e.p.DeleteCollection(e.ctx, ada, work.ID); err == nil {
		t.Fatal("deleted")
	}
	if got := e.cancels(); len(got) != 0 {
		t.Fatalf("a failed delete told %q", got)
	}
	if _, err := e.pool.Exec(e.ctx, "DROP FUNCTION no_delete CASCADE"); err != nil {
		t.Fatal(err)
	}

	e.jobs.refuse = func(payload []byte) error {
		var m struct{ Message struct{ Calendar []byte } }
		if json.Unmarshal(payload, &m) == nil && strings.Contains(string(m.Message.Calendar), "UID:m1") {
			return errors.New("no")
		}
		return nil
	}
	if err := e.p.DeleteCollection(e.ctx, ada, work.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := e.cancels(), []string{"carol@example.net m0", "carol@example.net m2"}; !slices.Equal(got, want) {
		t.Fatalf("told %q, want %q", got, want)
	}
}

// A calendar of many years: the events without guests are not read.
func TestCalendarDeletedManyEvents(t *testing.T) {
	e := newEnv(t)
	ada, _ := e.user("ada"), e.user("bob")
	work := e.calendar(ada, "Work")
	fill := func(n int, data string) {
		t.Helper()
		if err := e.put(ada, work, "seed.ics", data); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, first_start, last_end, title, search_text)
			SELECT collection_id, uid || n || '.ics', uid || n, etag, component, replace(data, 'UID:' || uid, 'UID:' || uid || n), size, first_start, last_end, title, search_text
			FROM pim_objects, generate_series(1, $2::int) n WHERE collection_id = $1 AND uri = 'seed.ics'`, work.ID, n); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(e.ctx, "DELETE FROM pim_objects WHERE collection_id = $1 AND uri = 'seed.ics'", work.ID); err != nil {
			t.Fatal(err)
		}
	}
	fill(1950, meeting("plain", stamp(5)))
	fill(50, meeting("guests", stamp(5), byAda, askBob, askCarol))
	e.jobs.take("pim.imip")

	from := time.Now()
	n, err := e.p.Upcoming(e.ctx, ada, work.ID)
	if err != nil || n != (pim.Upcoming{Meetings: 50}) {
		t.Fatalf("%+v to come, %v", n, err)
	}
	counted := time.Since(from)
	from = time.Now()
	if err := e.p.DeleteCollection(e.ctx, ada, work.ID); err != nil {
		t.Fatal(err)
	}
	t.Logf("2000 events, 50 meetings: counted in %v, deleted and told in %v", counted, time.Since(from))
	if got := e.cancels(); len(got) != 50 || len(slices.Compact(got)) != 50 {
		t.Errorf("%d told", len(got))
	}
}
