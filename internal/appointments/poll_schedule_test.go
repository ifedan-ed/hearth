package appointments

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// Hold the first Schedule after it read the answers and prepared an event,
// before it starts a write transaction. No sleep or lock timing involved.
type pollGate struct {
	held    atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (g *pollGate) BeforeStore(ctx context.Context, _ pim.User, _ pim.Collection, _ *pim.Object, data []byte, origin string) ([]byte, error) {
	if origin == "web" && g.held.CompareAndSwap(false, true) {
		close(g.entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-g.release:
		}
	}
	return data, nil
}

func holdSchedule(t *testing.T, e *env, owner pim.User, p Poll) func() error {
	t.Helper()
	g := &pollGate{entered: make(chan struct{}), release: make(chan struct{})}
	e.p.AddGuard(g)
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		_, err := e.s.Schedule(ctx, owner, p.ID, p.Options[0].ID)
		done <- err
	}()
	select {
	case <-g.entered:
	case err := <-done:
		t.Fatalf("schedule ended before its calendar write: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return func() error {
		close(g.release)
		return <-done
	}
}

func planningPoll(t *testing.T, e *env, owner pim.User, cal pim.Collection) (PollInput, Poll) {
	t.Helper()
	in := PollInput{Title: "Planning", Zone: "Africa/Lagos", CalendarID: cal.ID, Options: []Interval{
		{lagos(t, "2026-12-02 10:00"), lagos(t, "2026-12-02 11:00")},
		{lagos(t, "2026-12-03 15:00"), lagos(t, "2026-12-03 16:00")},
	}}
	p, err := e.s.CreatePoll(e.ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	return in, p
}

// Neither a previously reviewed poll nor a confirmation replayed after
// another tab closed it may write to the calendar.
func TestPollScheduleReviewedRevision(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	bo := e.user("bo", "Africa/Lagos")
	cal := e.calendar(ada)
	in, p := planningPoll(t, e, ada, cal)
	option := p.Options[0].ID
	in.Title = "Updated planning"
	edited, err := e.s.UpdatePoll(e.ctx, ada, p.ID, in)
	if err != nil || p.Revision == "" || edited.Revision == "" || edited.Revision == p.Revision {
		t.Fatalf("revision after edit: %q -> %q, %v", p.Revision, edited.Revision, err)
	}
	if _, err := e.s.ScheduleIfCurrent(e.ctx, ada, p.ID, option, p.Revision); !errors.Is(err, errPollChanged) {
		t.Fatalf("confirmation from before the edit: %v", err)
	}
	if _, err := e.s.Vote(e.ctx, p.Token, "", VoteInput{Name: "Sam", Email: "sam@hearth.test",
		Answers: map[int64]string{option: "yes"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ScheduleIfCurrent(e.ctx, ada, p.ID, option, edited.Revision); !errors.Is(err, errPollChanged) {
		t.Fatalf("confirmation from before the vote: %v", err)
	}
	current, err := e.s.PollFor(e.ctx, ada, p.ID)
	if err != nil || current.Closed || current.Revision == "" || current.Revision == edited.Revision || current.Votes != 1 {
		t.Fatalf("reopened poll: %+v %v", current, err)
	}
	for _, rev := range []string{edited.Revision, current.Revision} {
		if _, err := e.s.ScheduleIfCurrent(e.ctx, bo, p.ID, option, rev); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another owner could distinguish revisions: %v", err)
		}
	}
	if c, err := e.p.Collection(e.ctx, ada, cal.ID); err != nil || c.SyncToken != cal.SyncToken {
		t.Fatalf("stale confirmation advanced calendar sync: %d -> %d, %v", cal.SyncToken, c.SyncToken, err)
	}
	if events, err := e.p.Objects(e.ctx, ada, cal); err != nil || len(events) != 0 || e.jobs.run(t, "pim.imip") != 0 {
		t.Fatalf("calendar write or invitation before review: %+v %v", events, err)
	}
	closed, err := e.s.ScheduleIfCurrent(e.ctx, ada, p.ID, option, current.Revision)
	if err != nil || !closed.Closed || closed.Chosen != option || closed.Revision != "" {
		t.Fatalf("fresh confirmation: %+v %v", closed, err)
	}
	written, err := e.p.Collection(e.ctx, ada, cal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ScheduleIfCurrent(e.ctx, ada, p.ID, p.Options[1].ID, current.Revision); !errors.Is(err, ErrClosed) {
		t.Fatalf("replayed confirmation: %v", err)
	}
	if again, err := e.s.PollFor(e.ctx, ada, p.ID); err != nil || !again.Closed || again.Chosen != option || again.Revision != "" {
		t.Fatalf("reopened decision: %+v %v", again, err)
	}
	if c, err := e.p.Collection(e.ctx, ada, cal.ID); err != nil || c.SyncToken != written.SyncToken {
		t.Fatalf("replay advanced calendar sync: %d -> %d, %v", written.SyncToken, c.SyncToken, err)
	}
	if events, err := e.p.Objects(e.ctx, ada, cal); err != nil || len(events) != 1 || e.jobs.run(t, "pim.imip") != 1 {
		t.Fatalf("expected one event and one invitation: %+v %v", events, err)
	}
}

func TestPollGuestOmitsOwnerRevision(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	_, p := planningPoll(t, e, ada, e.calendar(ada))
	const email = "sam@hearth.test"
	if _, err := e.s.Vote(e.ctx, p.Token, "", VoteInput{Name: "Sam", Email: email,
		Answers: map[int64]string{p.Options[0].ID: "yes"}}); err != nil {
		t.Fatal(err)
	}
	owner, err := e.s.PollFor(e.ctx, ada, p.ID)
	if err != nil || owner.Revision == "" || len(owner.People) != 1 || owner.People[0].Email != email {
		t.Fatalf("owner detail: %+v %v", owner, err)
	}
	if list, err := e.s.Polls(e.ctx, ada); err != nil || len(list) != 1 || list[0].Revision != "" || len(list[0].People) != 0 {
		t.Fatalf("list exposed detail: %+v %v", list, err)
	}
	_, guest, err := e.s.pollByToken(e.ctx, p.Token)
	if err != nil || guest.Revision != "" || guest.CalendarID != 0 || len(guest.People) != 1 ||
		guest.People[0].Email != "" || guest.People[0].ID != 0 || guest.People[0].Name != "Sam" {
		t.Fatalf("guest detail: %+v %v", guest, err)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/poll/"+p.Token+"?tz=Africa%2FLagos", nil))
	html := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(html, "1 yes") || strings.Contains(html, email) || strings.Contains(html, owner.Revision) {
		t.Fatalf("guest page did not keep owner details private: status %d", w.Code)
	}
}

func TestPollScheduleRace(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.calendar(ada)
	in, p := planningPoll(t, e, ada, cal)
	second := p.Options[1].ID
	if _, err := e.s.Vote(e.ctx, p.Token, "", VoteInput{Name: "Sam", Email: "sam@hearth.test",
		Answers: map[int64]string{p.Options[0].ID: "yes", second: "maybe"}}); err != nil {
		t.Fatal(err)
	}
	finish := holdSchedule(t, e, ada, p)
	winner, err := e.s.Schedule(e.ctx, ada, p.ID, second)
	if err != nil || !winner.Closed || winner.Chosen != second {
		t.Fatalf("winning schedule: %+v %v", winner, err)
	}
	if err := finish(); !errors.Is(err, ErrClosed) {
		t.Fatalf("second calendar write: %v", err)
	}
	if _, err := e.s.UpdatePoll(e.ctx, ada, p.ID, in); !errors.Is(err, ErrClosed) {
		t.Fatalf("edited a scheduled poll: %v", err)
	}
	row, err := e.s.q.ApptPoll(e.ctx, store.ApptPollParams{ID: p.ID, OwnerID: ada.ID})
	if err != nil || row.ChosenOption == nil || *row.ChosenOption != second {
		t.Fatalf("stored decision: %v", err)
	}
	events, err := e.p.Objects(e.ctx, ada, cal)
	if err != nil || len(events) != 1 || events[0].UID != row.EventUid {
		t.Fatalf("scheduled events: %+v %v", events, err)
	}
	if n := e.jobs.run(t, "pim.imip"); n != 1 {
		t.Fatalf("sent %d invitations, want one", n)
	}
}

func TestPollScheduleChangedAnswers(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.calendar(ada)
	_, p := planningPoll(t, e, ada, cal)
	v := VoteInput{Name: "Sam", Email: "sam@hearth.test", Answers: map[int64]string{p.Options[0].ID: "yes"}}
	token, err := e.s.Vote(e.ctx, p.Token, "", v)
	if err != nil {
		t.Fatal(err)
	}
	finish := holdSchedule(t, e, ada, p)
	v.Answers[p.Options[0].ID] = "no"
	if _, err := e.s.Vote(e.ctx, p.Token, token, v); err != nil {
		t.Fatal(err)
	}
	if err := finish(); !errors.Is(err, errPollChanged) {
		t.Fatalf("stale invitation: %v", err)
	}
	if c, err := e.p.Collection(e.ctx, ada, cal.ID); err != nil || c.SyncToken != cal.SyncToken {
		t.Fatalf("aborted schedule advanced calendar sync: %d -> %d, %v", cal.SyncToken, c.SyncToken, err)
	}
	if events, err := e.p.Objects(e.ctx, ada, cal); err != nil || len(events) != 0 {
		t.Fatalf("event after stale schedule: %+v %v", events, err)
	}
	if _, err := e.s.Schedule(e.ctx, ada, p.ID, p.Options[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := e.jobs.run(t, "pim.imip"); n != 0 {
		t.Fatalf("invited after a no: %d", n)
	}
}

func TestPollScheduleAddedAndRemovedAnswers(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	bo := e.user("bo", "Africa/Lagos")
	cal := e.calendar(ada)
	_, p := planningPoll(t, e, ada, cal)
	_, other := planningPoll(t, e, ada, cal)
	finish := holdSchedule(t, e, ada, p)
	if _, err := e.s.Vote(e.ctx, p.Token, "", VoteInput{Name: "Sam", Email: "sam@hearth.test",
		Answers: map[int64]string{p.Options[0].ID: "yes"}}); err != nil {
		t.Fatal(err)
	}
	if err := finish(); !errors.Is(err, errPollChanged) {
		t.Fatalf("missed a new guest: %v", err)
	}
	got, err := e.s.PollFor(e.ctx, ada, p.ID)
	if err != nil || len(got.People) != 1 {
		t.Fatalf("read new vote: %+v %v", got, err)
	}
	vote := got.People[0].ID
	if err := e.s.DeleteVote(e.ctx, bo, p.ID, vote); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed another owner's guest: %v", err)
	}
	if err := e.s.DeleteVote(e.ctx, ada, other.ID, vote); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed a guest from a different poll: %v", err)
	}
	finish = holdSchedule(t, e, ada, p)
	if err := e.s.DeleteVote(e.ctx, ada, p.ID, vote); err != nil {
		t.Fatal(err)
	}
	if err := finish(); !errors.Is(err, errPollChanged) {
		t.Fatalf("invited a removed guest: %v", err)
	}
	closed, err := e.s.Schedule(e.ctx, ada, p.ID, p.Options[0].ID)
	if err != nil || !closed.Closed || len(closed.People) != 0 {
		t.Fatalf("retry after guest removal: %+v %v", closed, err)
	}
	if n := e.jobs.run(t, "pim.imip"); n != 0 {
		t.Fatalf("removed guest received %d invitations", n)
	}
}

// A duplicate UID fails the calendar insert after the poll was claimed.
// The poll must remain open and a normal Schedule must still work.
func TestPollScheduleCalendarRollback(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.calendar(ada)
	_, p := planningPoll(t, e, ada, cal)
	row, err := e.s.q.ApptPoll(e.ctx, store.ApptPollParams{ID: p.ID, OwnerID: ada.ID})
	if err != nil {
		t.Fatal(err)
	}
	ev := pim.Event{UID: "same-uid", Title: "Existing", TimeZone: "Africa/Lagos", Start: "2026-12-01T10:00:00", End: "2026-12-01T11:00:00"}
	if _, err := e.p.CreateEvent(e.ctx, ada, cal, ev); err != nil {
		t.Fatal(err)
	}
	claimed := false
	_, err = e.p.CreateEventWith(e.ctx, ada, cal, ev, func(q *store.Queries, uid string) error {
		_, err := q.ApptClosePoll(e.ctx, store.ApptClosePollParams{
			ID: p.ID, OwnerID: ada.ID, ChosenOption: &p.Options[0].ID, EventUid: uid, UpdatedAt: row.UpdatedAt,
		})
		claimed = err == nil
		return err
	})
	if !claimed || !errors.Is(err, pim.ErrUIDConflict) {
		t.Fatalf("claim %t, event error %v", claimed, err)
	}
	if _, err := e.s.Schedule(e.ctx, ada, p.ID, p.Options[1].ID); err != nil {
		t.Fatalf("schedule after failed event insert: %v", err)
	}
}

func TestPollScheduleAddedTime(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	in, p := planningPoll(t, e, ada, e.calendar(ada))
	v := VoteInput{Name: "Sam", Email: "sam@hearth.test", Answers: map[int64]string{p.Options[0].ID: "yes", p.Options[1].ID: "no"}}
	token, err := e.s.Vote(e.ctx, p.Token, "", v)
	if err != nil {
		t.Fatal(err)
	}
	in.Options = append(in.Options, Interval{lagos(t, "2026-12-04 10:00"), lagos(t, "2026-12-04 11:00")})
	edited, err := e.s.UpdatePoll(e.ctx, ada, p.ID, in)
	if err != nil || len(edited.Options) != 3 || edited.Options[0].Yes != 1 {
		t.Fatalf("edited options: %+v %v", edited.Options, err)
	}
	added := edited.Options[2].ID
	// Sam still has the original form with two times. An edit there
	// must not make it look like Sam declined the third.
	v.Answers[p.Options[0].ID] = "maybe"
	if _, err := e.s.Vote(e.ctx, p.Token, token, v); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Vote(e.ctx, p.Token, "", VoteInput{Name: "Pat", Email: "pat@hearth.test", Answers: map[int64]string{added: "maybe"}}); err != nil {
		t.Fatal(err)
	}
	closed, err := e.s.Schedule(e.ctx, ada, p.ID, added)
	if err != nil {
		t.Fatal(err)
	}
	if len(closed.People) != 2 || closed.People[0].Answers[strconv.FormatInt(added, 10)] != "" ||
		closed.People[0].Answers[strconv.FormatInt(p.Options[1].ID, 10)] != "no" {
		t.Fatalf("omitted and declined times: %+v", closed.People)
	}
	e.jobs.run(t, "pim.imip")
	if got := e.mail.take(); len(got) != 1 || got[0].To != "pat@hearth.test" {
		t.Fatalf("invited a person who never answered the added time: %+v", got)
	}
}
