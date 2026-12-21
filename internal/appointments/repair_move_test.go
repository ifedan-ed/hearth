package appointments

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

type rejectNextMove struct{ fail bool }

func (g *rejectNextMove) BeforeStore(_ context.Context, _ pim.User, _ pim.Collection, old *pim.Object, data []byte, _ string) ([]byte, error) {
	if old != nil && g.fail {
		g.fail = false
		return nil, context.DeadlineExceeded
	}
	return data, nil
}

func failedCalendarMove(t *testing.T, e *env) (pim.User, Booking, string, queued) {
	t.Helper()
	ada := e.user("ada", "Africa/Lagos")
	e.s.SetMeetings(&fakeMeetings{})
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	old := e.eventData(ada, b)
	e.jobs.take(kindMail)
	e.jobs.take(kindReminder)
	e.p.AddGuard(&rejectNextMove{fail: true})
	moved, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 10:00"))
	if err != nil || !moved.Start.Equal(b.Start.Add(time.Hour)) || e.eventData(ada, b) != old {
		t.Fatal("expected a committed move with the old calendar time", err)
	}
	js := e.jobs.take(kindRepairMove)
	if len(js) != 1 || !js[0].at.After(e.now) || len(e.jobs.take(kindMail)) != 1 || len(e.jobs.take(kindReminder)) != 1 {
		t.Fatal("expected one delayed repair, one confirmation and one reminder")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(js[0].payload, &fields); err != nil || len(fields) != 2 {
		t.Fatal("unexpected repair payload", err)
	}
	for _, k := range []string{"id", "revision"} {
		if fields[k] == nil {
			t.Fatalf("missing %s", k)
		}
	}
	return ada, moved, token, js[0]
}

func TestBookingMoveRepair(t *testing.T) {
	e := newEnv(t)
	ada, b, _, j := failedCalendarMove(t, e)
	// A title edit does not choose another time. Keep that edit.
	c := e.calendar(ada)
	obj, err := e.p.Object(e.ctx, ada, c, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(obj.Data, "SUMMARY:Office hours: Sam", "SUMMARY:Review", 1)
	if _, _, err := e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(edited), pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered}); err != nil {
		t.Fatal(err)
	}
	notes := len(e.notes.got)
	// No meeting method is available to the worker.
	e.s.SetMeetings(struct{ Meetings }{})
	e.p.AddGuard(&rejectNextMove{fail: true})
	kind := e.jobs.kinds[kindRepairMove]
	if kind.MaxAttempts != 5 || kind.Timeout != 30*time.Second {
		t.Fatal("unbounded repair")
	}
	if err := kind.Handler(e.ctx, j.payload); !errors.Is(err, context.DeadlineExceeded) || jobs.IsPermanent(err) {
		t.Fatal("temporary calendar failure must be retried", err)
	}
	if err := kind.Handler(e.ctx, j.payload); err != nil {
		t.Fatal(err)
	}
	saved := e.eventData(ada, b)
	occ, ok := pim.FirstOccurrence([]byte(saved), time.UTC)
	before, _ := pim.MeetingOf(obj.Data)
	after, _ := pim.MeetingOf(saved)
	if !ok || !occ.Start.Equal(b.Start) || !occ.End.Equal(b.End) || !strings.Contains(saved, "SEQUENCE:1") ||
		before == "" || before != after || !strings.Contains(saved, "SUMMARY:Review") || !strings.Contains(saved, "LOCATION:Room 4") {
		t.Fatal("repair missed the new slot or changed other event data")
	}
	// A lost job acknowledgement must not cause another sequence bump.
	if err := kind.Handler(e.ctx, j.payload); err != nil || e.eventData(ada, b) != saved {
		t.Fatal("duplicate repair changed the event", err)
	}
	if len(e.jobs.take(kindMail))+len(e.jobs.take(kindReminder))+len(e.jobs.take("pim.imip")) != 0 || len(e.notes.got) != notes {
		t.Fatal("repair sent a second invitation or notification")
	}
}

func TestBookingMoveRepairObsolete(t *testing.T) {
	for _, step := range []string{"cancelled", "moved again", "time edited", "event cancelled", "missing", "replacement", "identical replacement", "during write"} {
		t.Run(step, func(t *testing.T) {
			e := newEnv(t)
			ada, b, token, j := failedCalendarMove(t, e)
			c := e.calendar(ada)
			obj, err := e.p.Object(e.ctx, ada, c, b.EventURI)
			if err != nil {
				t.Fatal(err)
			}
			switch step {
			case "cancelled":
				_, err = e.s.CancelByToken(e.ctx, token)
			case "moved again":
				_, err = e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 11:00"))
			case "time edited", "event cancelled":
				// Stand in for a calendar write before its hook updates the booking.
				data := strings.Replace(obj.Data, "20261130T093000", "20261130T094500", 1)
				if step == "event cancelled" {
					data = strings.Replace(obj.Data, "STATUS:CONFIRMED", "STATUS:CANCELLED", 1)
				}
				_, _, err = e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(data),
					pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered, BookingMove: true})
			case "missing", "replacement", "identical replacement":
				// Remove only the event. The reservation still says booked.
				n, delErr := e.s.q.DeleteObject(e.ctx, store.DeleteObjectParams{CollectionID: c.ID, ID: obj.ID, Uri: obj.URI, PreviousTag: obj.ETag})
				if delErr != nil || n != 1 {
					t.Fatal("removing event", delErr)
				}
				if step != "missing" {
					data := obj.Data
					if step == "replacement" {
						data = strings.ReplaceAll(data, obj.UID, "other-event")
					}
					_, _, err = e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(data),
						pim.Put{IfNoneMatch: true, Origin: sched.OriginDelivered, BookingMove: true})
				}
			case "during write":
				e.p.AddGuard(&duringMove{before: func() {
					if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
						t.Fatal(err)
					}
				}})
			}
			if err != nil {
				t.Fatal(err)
			}
			missing := step == "missing" || step == "cancelled" || step == "during write"
			var expected string
			if !missing {
				expected = e.eventData(ada, b)
			}
			if err := e.s.repairMove(e.ctx, j.payload); err != nil {
				t.Fatal(err)
			}
			got, err := e.p.Object(e.ctx, ada, c, b.EventURI)
			if missing && !errors.Is(err, pim.ErrNotFound) || !missing && (err != nil || got.Data != expected) {
				t.Fatal("repair recreated or replaced an event", err)
			}
		})
	}
}

type repairQueue struct {
	Jobs
	live bool
}

func (q *repairQueue) Enqueue(ctx context.Context, kind, key string, payload any, at time.Time) (int64, error) {
	deadline, ok := ctx.Deadline()
	q.live = kind == kindRepairMove && ctx.Err() == nil && ok && time.Until(deadline) <= 5*time.Second
	return 1, nil
}

func TestBookingMoveRepairDeadline(t *testing.T) {
	queue := &repairQueue{}
	s := Service{jobs: queue, now: time.Now}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.queueMoveRepair(ctx, store.ApptBooking{ID: 1, CalendarMoveRevision: 1})
	if !queue.live {
		t.Fatal("repair needs its own bounded enqueue context")
	}
}

func TestBookingMoveRepairConsecutiveFailures(t *testing.T) {
	for _, step := range []string{"older first", "older last", "older running", "same slot again", "prior calendar edit"} {
		t.Run(step, func(t *testing.T) {
			e := newEnv(t)
			ada, b, token, first := failedCalendarMove(t, e)
			c := e.calendar(ada)
			obj, err := e.p.Object(e.ctx, ada, c, b.EventURI)
			if err != nil {
				t.Fatal(err)
			}
			if step == "prior calendar edit" {
				// A user edit already committed before the second failure.
				// Its hook has not yet changed the reservation.
				data := strings.Replace(obj.Data, "20261130T093000", "20261130T094500", 1)
				obj, _, err = e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(data),
					pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered, BookingMove: true})
				if err != nil {
					t.Fatal(err)
				}
			}
			run := func(j queued) {
				t.Helper()
				if err := e.s.repairMove(e.ctx, j.payload); err != nil {
					t.Fatal(err)
				}
			}
			var last queued
			target := lagos(t, "2026-11-30 11:00")
			fail := func() {
				t.Helper()
				e.p.AddGuard(&rejectNextMove{fail: true})
				if _, err := e.s.Reschedule(e.ctx, token, target); err != nil {
					t.Fatal(err)
				}
				waiting := e.jobs.take(kindRepairMove)
				if len(waiting) != 1 {
					t.Fatalf("got %d new repairs", len(waiting))
				}
				last = waiting[0]
			}
			if step == "older running" {
				// The first job has read both the row and ETag, but does
				// not hold the collection or booking lock yet.
				e.p.AddGuard(&duringMove{before: fail})
				run(first)
			} else {
				fail()
				if step == "same slot again" {
					target = b.Start
					fail()
				}
				if step != "older last" {
					run(first)
				}
			}
			row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || !row.StartsAt.Equal(target) || row.PendingCalendarObjectID == nil || *row.PendingCalendarObjectID != obj.ID ||
				row.PendingCalendarStart == nil || !row.PendingCalendarStart.Equal(b.Start.Add(-time.Hour)) ||
				row.PendingCalendarEnd == nil || !row.PendingCalendarEnd.Equal(b.End.Add(-time.Hour)) || e.eventData(ada, b) != obj.Data {
				t.Fatal("lost the original item or the older job won", err)
			}
			run(last)
			run(first)
			if step == "prior calendar edit" {
				if got := e.eventData(ada, b); got != obj.Data {
					t.Fatal("repair adopted an unrelated calendar edit as its source")
				}
				return
			}
			row, err = e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || row.PendingCalendarStart != nil || row.PendingCalendarEnd != nil || row.PendingCalendarObjectID != nil {
				t.Fatal("commit did not clear pending move", err)
			}
			data := e.eventData(ada, b)
			occ, ok := pim.FirstOccurrence([]byte(data), time.UTC)
			if !ok || !occ.Start.Equal(target) || !occ.End.Equal(target.Add(30*time.Minute)) || !strings.Contains(data, "SEQUENCE:1") {
				t.Fatal("expected a single correction to the latest slot")
			}
		})
	}
}

func TestBookingMoveRepairRollback(t *testing.T) {
	e := newEnv(t)
	ada, b, _, j := failedCalendarMove(t, e)
	c := e.calendar(ada)
	obj, err := e.p.Object(e.ctx, ada, c, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	// A concurrent title edit leaves the same calendar item and times
	// in place. The EVENT update fails its ETag check after the booking
	// claim, and the entire calendar transaction must roll back.
	e.p.AddGuard(&duringMove{before: func() {
		data := strings.Replace(obj.Data, "SUMMARY:Office hours: Sam", "SUMMARY:Updated", 1)
		if _, _, err := e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(data),
			pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered}); err != nil {
			t.Fatal(err)
		}
	}})
	if err := e.s.repairMove(e.ctx, j.payload); !errors.Is(err, pim.ErrPrecondition) {
		t.Fatal("calendar write should lose its ETag race", err)
	}
	row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil || row.PendingCalendarStart == nil || row.PendingCalendarObjectID == nil || *row.PendingCalendarObjectID != obj.ID {
		t.Fatal("rollback lost the pending item", err)
	}
	if err := e.s.repairMove(e.ctx, j.payload); err != nil {
		t.Fatal(err)
	}
	data := e.eventData(ada, b)
	occ, ok := pim.FirstOccurrence([]byte(data), time.UTC)
	if !ok || !occ.Start.Equal(b.Start) || !strings.Contains(data, "SUMMARY:Updated") {
		t.Fatal("the retry lost a concurrent edit")
	}
}

// Show the exact reservation and occurrence against Calendar's wider
// search bounds if either confirmation test fails. Never log the link.
func repairConfirmation(t *testing.T, e *env, b Booking, c pim.Collection, obj pim.Object) string {
	t.Helper()
	data := strings.NewReplacer("20261130T090000", "20261130T100000", "20261130T093000", "20261130T103000").Replace(obj.Data)
	row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	prior, found := pim.FirstOccurrence([]byte(obj.Data), c.Zone(time.UTC))
	next, ok := pim.FirstOccurrence([]byte(data), c.Zone(time.UTC))
	token, cancelled := pim.MeetingOf(data)
	bound := row.PendingCalendarObjectID != nil && *row.PendingCalendarObjectID == obj.ID
	linked := token != "" && row.Meeting != nil && *row.Meeting == token
	t.Logf("earlier occurrence %v to %v, search bounds %v to %v, proposed %v to %v, reserved %v to %v, bound %t, same invitation %t, repeating %t, all day %t",
		prior.Start, prior.End, obj.Start, obj.End, next.Start, next.End, row.StartsAt, row.EndsAt, bound, linked, next.Recurring, next.AllDay)
	if !found || !ok || !bound || !linked || cancelled || next.Recurring || next.AllDay || row.PendingCalendarStart == nil ||
		!prior.Start.Equal(*row.PendingCalendarStart) || row.PendingCalendarEnd == nil || !prior.End.Equal(*row.PendingCalendarEnd) ||
		!next.Start.Equal(row.StartsAt) || !next.End.Equal(row.EndsAt) {
		t.Fatal("the calendar fixture does not confirm the pending reservation")
	}
	return data
}

func TestBookingMoveRepairCalendarConfirmationVersion(t *testing.T) {
	e := newEnv(t)
	owner, b, _, _ := failedCalendarMove(t, e)
	c := e.calendar(owner)
	obj, err := e.p.Object(e.ctx, owner, c, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	data := repairConfirmation(t, e, b, c, obj)
	// A later reservation has the same slot again. The earlier edit
	// cannot retire its pending work, even with a matching ETag.
	_, _, err = e.p.PutObjectWith(e.ctx, owner, c, obj.URI, []byte(data), pim.Put{IfMatch: obj.ETag, Origin: "dav"},
		func(_ *store.Queries, _ string) error {
			_, err := e.s.q.ApptReserveMove(e.ctx, store.ApptReserveMoveParams{ID: b.ID, StartsAt: b.Start, EndsAt: b.End})
			return err
		})
	if !errors.Is(err, pim.ErrPrecondition) || e.eventData(owner, b) != obj.Data {
		t.Fatal("an earlier confirmation overwrote a newer reservation", err)
	}
	row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil || row.PendingCalendarObjectID == nil || *row.PendingCalendarObjectID != obj.ID || row.PendingCalendarStart == nil {
		t.Fatal("lost the newer reservation's repair", err)
	}
}

func TestBookingMoveRepairCalendarConfirmation(t *testing.T) {
	e := newEnv(t)
	ada, b, _, j := failedCalendarMove(t, e)
	c := e.calendar(ada)
	obj, err := e.p.Object(e.ctx, ada, c, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	// A pre-upgrade job lacks a matching revision and cannot claim new work.
	old, err := json.Marshal(map[string]any{"id": b.ID, "oldStart": b.Start.Add(-time.Hour), "oldEnd": b.End.Add(-time.Hour), "start": b.Start, "end": b.End})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.repairMove(e.ctx, old); err != nil || e.eventData(ada, b) != obj.Data {
		t.Fatal("an old job took over the current repair", err)
	}
	// The organiser saved the latest slot from another client.
	data := repairConfirmation(t, e, b, c, obj)
	saved, _, err := e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(data), pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered})
	if err != nil {
		t.Fatal(err)
	}
	row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil || row.PendingCalendarObjectID != nil || row.PendingCalendarStart != nil || row.PendingCalendarEnd != nil {
		t.Fatal("the calendar change left a pending move", err)
	}
	if err := e.s.repairMove(e.ctx, j.payload); err != nil || e.eventData(ada, b) != saved.Data {
		t.Fatal("the worker rewrote a completed move", err)
	}
}
