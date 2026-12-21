package appointments

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// Calendar commits a time change and runs scheduling. Before its
// Appointments hook runs, another client saves a note and adds a guest
// at the new time. The later ETag still represents the very same move.
func TestBookingMoveBeforeNotesHook(t *testing.T) {
	e := newEnv(t)
	owner := e.user("mina", "Africa/Lagos")
	b, token, err := e.book(e.page(owner, nil), "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	cal := e.calendar(owner)
	obj, err := e.p.Object(e.ctx, owner, cal, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	writer := pim.New(pim.Deps{Pool: e.s.pool, Log: e.s.log})
	sched.New(sched.Deps{Pool: e.s.pool, PIM: writer, Mailer: e.mail, Notes: e.notes, Jobs: e.jobs, Log: e.s.log,
		Origin: "https://hearth.test", MasterKey: []byte("0123456789abcdef0123456789abcdef"), Now: e.s.now})
	hold := &duringMove{}
	writer.AddHook(hold)
	next := lagos(t, "2026-11-30 10:00")
	moved := strings.NewReplacer("20261130T090000", "20261130T100000", "20261130T093000", "20261130T103000").Replace(obj.Data)
	first, _, err := writer.PutObject(e.ctx, owner, cal, obj.URI, []byte(moved), pim.Put{Origin: "web", IfMatch: obj.ETag})
	if err != nil || hold.written.New == nil || first.ETag == obj.ETag {
		t.Fatal("missing move hook", err)
	}
	const guest = "guest@outside.test"
	edit := strings.Replace(first.Data, "END:VEVENT", "COMMENT:OwnerOnlyNotes\r\nATTENDEE:mailto:"+guest+"\r\nEND:VEVENT", 1)
	latest, _, err := e.p.PutObject(e.ctx, owner, cal, obj.URI, []byte(edit), pim.Put{Origin: "dav", IfMatch: first.ETag})
	if err != nil || latest.ETag == first.ETag {
		t.Fatal("second client did not save its note", err)
	}
	e.s.Changed(e.ctx, hold.written)
	row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil || !row.StartsAt.Equal(next) || !row.EndsAt.Equal(next.Add(30*time.Minute)) || row.CalendarMoveRevision != 1 {
		t.Fatal("a later note lost or duplicated the pending owner move", err)
	}
	if current := e.eventData(owner, b); current != latest.Data {
		t.Fatal("the late hook replaced the later event")
	}
	if alarms := e.jobs.take(kindReminder); len(alarms) != 1 || !alarms[0].at.Equal(next.Add(-time.Hour)) {
		t.Fatal("the visitor reminder did not follow the move")
	}
	e.jobs.run(t, kindMail)
	e.jobs.run(t, "pim.imip")
	got := e.mail.take()
	counts := map[string]int{}
	for _, m := range got {
		counts[m.To]++
		occ, ok := pim.FirstOccurrence(m.Calendar, time.UTC)
		if !ok || !occ.Start.Equal(next) || m.Method != "REQUEST" || !strings.Contains(string(m.Calendar), "SEQUENCE:2") {
			t.Fatal("a recipient missed the latest event time or sequence")
		}
		raw := m.Text + m.HTML + string(m.Calendar)
		if strings.Contains(raw, "OwnerOnlyNotes") || strings.Contains(raw, "The plan") || strings.Contains(raw, token) != (m.To == b.Email) {
			t.Fatal("the recipient received the wrong booking details")
		}
	}
	if len(got) != 2 || counts[b.Email] != 1 || counts[guest] != 1 {
		t.Fatal("wanted one update for the visitor and one invitation for the added guest")
	}
}
