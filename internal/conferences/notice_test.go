package conferences_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	api "hearth/internal/conferenceapi"
	"hearth/internal/conferences"
	"hearth/internal/db/store"
)

// notices records what the organiser was told.
type notices struct {
	mu   sync.Mutex
	sent []string
}

func (n *notices) notify(_ context.Context, owner int64, subject, link string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, subject+" @"+link)
	return nil
}

func (n *notices) take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.sent
	n.sent = nil
	return out
}

// A meeting the provider refuses for good, or may or may not have made,
// is told to the organiser once with a way to fix the account. A retry
// still due, and the cleanup of a cancelled meeting, say nothing.
func TestConferenceFailureTold(t *testing.T) {
	w := setup(t)
	var told notices
	w.s.SetNotices(nil, told.notify)
	b := w.connect(t, api.Zoom)

	refused := insert(t, w.deps.Pool, b, true)
	w.p.reply = func(context.Context, command) (api.Meeting, error) { return api.Meeting{}, api.ErrForbidden }
	work(t, w.s, 1)
	state(t, w.s, refused, conferences.Failed)
	got := told.take()
	if len(got) != 1 || !strings.Contains(got[0], "Zoom could not set up the meeting for “Review”") || !strings.HasSuffix(got[0], "@/settings/meetings") {
		t.Fatalf("refusal not told once: %q", got)
	}

	throttled := insert(t, w.deps.Pool, b, true)
	w.p.reply = func(context.Context, command) (api.Meeting, error) { return api.Meeting{}, api.ErrRateLimited }
	work(t, w.s, 1)
	state(t, w.s, throttled, conferences.Pending)
	if got := told.take(); len(got) != 0 {
		t.Fatalf("a retry still due was told: %q", got)
	}

	unsure := insert(t, w.deps.Pool, b, true)
	w.exec(t, "UPDATE conference_occurrences SET due_at=now()+interval '1 hour' WHERE meeting_id=$1", throttled.MeetingID)
	w.p.reply = func(context.Context, command) (api.Meeting, error) { return api.Meeting{}, api.ErrAmbiguous }
	work(t, w.s, 1)
	state(t, w.s, unsure, conferences.Uncertain)
	if got := told.take(); len(got) != 1 || !strings.Contains(got[0], "may not have set up the meeting") {
		t.Fatalf("uncertain create not told: %q", got)
	}

	// Teams can be asked again for the same meeting: nothing is told while
	// a try is still to come.
	again := insert(t, w.deps.Pool, w.connect(t, api.Teams), true)
	work(t, w.s, 1)
	state(t, w.s, again, conferences.Uncertain)
	if got := told.take(); len(got) != 0 {
		t.Fatalf("a retry still due was told: %q", got)
	}
	w.p.reply = nil
	w.due(t, again)
	work(t, w.s, 1)
	state(t, w.s, again, conferences.Ready)

	// Removing the meetings retires them; their cleanup is silent.
	w.p.reply = nil
	w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", refused.MeetingID)
	w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", unsure.MeetingID)
	if _, err := w.s.Work(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	if got := told.take(); len(got) != 0 {
		t.Fatalf("cleanup was told: %q", got)
	}
}

// An edit while the provider refuses leaves the row pending for the new
// revision: nobody is told, and the new revision's meeting is made.
func TestConferenceFailureSupersededSilent(t *testing.T) {
	w := setup(t)
	var told notices
	w.s.SetNotices(nil, told.notify)
	b := w.connect(t, api.Zoom)
	ref := insert(t, w.deps.Pool, b, true)
	var edited conferences.Ref
	w.p.reply = func(context.Context, command) (api.Meeting, error) {
		edited = w.edit(t, ref, "title='Edited during the request'")
		w.p.reply = nil
		return api.Meeting{}, api.ErrForbidden
	}
	work(t, w.s, 1)
	if got := told.take(); len(got) != 0 {
		t.Fatalf("a superseded refusal was told: %q", got)
	}
	state(t, w.s, edited, conferences.Pending)
	w.due(t, edited)
	work(t, w.s, 1)
	state(t, w.s, edited, conferences.Ready)
	if got := told.take(); len(got) != 0 {
		t.Fatalf("told after success: %q", got)
	}
}

// Retries given up without a provider error (a link that stayed expired,
// so nothing was ever sent) are told once, like a refusal.
func TestConferenceGivenUpTold(t *testing.T) {
	w := setup(t)
	var told notices
	w.s.SetNotices(nil, told.notify)
	ref := insert(t, w.deps.Pool, w.connect(t, api.Zoom), true)
	expired := w.edit(t, ref, "expires_at=now()-interval '1 second'")
	// The last attempt of its budget.
	w.exec(t, "UPDATE conference_occurrences SET attempts=7 WHERE meeting_id=$1", expired.MeetingID)
	work(t, w.s, 1)
	var st string
	if err := w.deps.Pool.QueryRow(t.Context(), "SELECT state FROM conference_occurrences WHERE meeting_id=$1", expired.MeetingID).Scan(&st); err != nil || st != "failed" {
		t.Fatalf("state %q after the last attempt: %v", st, err)
	}
	if got := told.take(); len(got) != 1 || !strings.Contains(got[0], "could not set up the meeting for “Review”") {
		t.Fatalf("given-up retries not told once: %q", got)
	}
	if len(w.p.calls()) != 0 {
		t.Fatal("dispatched an expired meeting")
	}
	work(t, w.s, 0)
	if got := told.take(); len(got) != 0 {
		t.Fatalf("told twice: %q", got)
	}
}

// A create whose worker was lost after its claim is parked as uncertain
// by the next claim; the organiser is told once.
func TestConferenceParkedCreateTold(t *testing.T) {
	w := setup(t)
	var told notices
	w.s.SetNotices(nil, told.notify)
	lost := insert(t, w.deps.Pool, w.connect(t, api.Zoom), true)
	claimed, err := store.New(w.deps.Pool).ConferenceClaim(t.Context(), 1)
	if err != nil || len(claimed) != 1 || claimed[0].MeetingID != lost.MeetingID {
		t.Fatal("missing durable claim", err)
	}
	w.due(t, lost)
	work(t, w.s, 1)
	state(t, w.s, lost, conferences.Uncertain)
	if got := told.take(); len(got) != 1 || !strings.Contains(got[0], "may not have set up the meeting") {
		t.Fatalf("parked create not told once: %q", got)
	}
	work(t, w.s, 0)
	if got := told.take(); len(got) != 0 || len(w.p.calls()) != 0 {
		t.Fatalf("told twice or dispatched: %q", got)
	}
}
