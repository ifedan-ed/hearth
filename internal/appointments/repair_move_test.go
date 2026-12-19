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
	if err := json.Unmarshal(js[0].payload, &fields); err != nil || len(fields) != 5 {
		t.Fatal("unexpected repair payload", err)
	}
	for _, k := range []string{"id", "oldStart", "oldEnd", "start", "end"} {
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
	for _, step := range []string{"cancelled", "moved again", "time edited", "event cancelled", "missing", "replacement", "during write"} {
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
			case "missing", "replacement":
				// Remove only the event. The reservation still says booked.
				n, delErr := e.s.q.DeleteObject(e.ctx, store.DeleteObjectParams{CollectionID: c.ID, ID: obj.ID, Uri: obj.URI, PreviousTag: obj.ETag})
				if delErr != nil || n != 1 {
					t.Fatal("removing event", delErr)
				}
				if step == "replacement" {
					data := strings.ReplaceAll(obj.Data, obj.UID, "other-event")
					_, _, err = e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(data), pim.Put{IfNoneMatch: true, Origin: sched.OriginDelivered})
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
	s.queueMoveRepair(ctx, store.ApptBooking{}, store.ApptBooking{})
	if !queue.live {
		t.Fatal("repair needs its own bounded enqueue context")
	}
}
