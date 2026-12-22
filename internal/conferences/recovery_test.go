package conferences_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	api "hearth/internal/conferenceapi"
	"hearth/internal/conferences"
	"hearth/internal/db/store"
)

func TestConferenceNoBlindCreate(t *testing.T) {
	for _, kind := range []api.Provider{api.GoogleMeet, api.Zoom} {
		t.Run(string(kind), func(t *testing.T) {
			w := setup(t)
			b := w.connect(t, kind)
			ref := insert(t, w.deps.Pool, b, true)
			w.p.reply = func(context.Context, command) (api.Meeting, error) {
				return api.Meeting{}, api.ErrAmbiguous
			}
			work(t, w.s, 1)
			state(t, w.s, ref, conferences.Uncertain)
			ref = w.edit(t, ref, "title='Revised'")
			work(t, w.s, 0)
			state(t, w.s, ref, conferences.Uncertain)
			w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", ref.MeetingID)
			work(t, w.s, 0)
			// A second meeting's worker disappears after its durable
			// claim. Taking the expired lease cannot repeat a POST.
			lost := insert(t, w.deps.Pool, b, true)
			q := store.New(w.deps.Pool)
			claimed, err := q.ConferenceClaim(t.Context(), 1)
			if err != nil || len(claimed) != 1 || claimed[0].MeetingID != lost.MeetingID {
				t.Fatal("missing durable claim")
			}
			w.due(t, lost)
			work(t, w.s, 1)
			state(t, w.s, lost, conferences.Uncertain)
			w.edit(t, lost, "title='One more edit'")
			work(t, w.s, 0)
			if len(w.p.calls()) != 1 {
				t.Fatal("replayed a possibly committed create")
			}
		})
	}
}

// Stop the worker just after the provider rotates the credential. The
// replacement must survive shutdown, but no meeting has been requested.
type stopAfterRefresh struct {
	*provider
	cancel context.CancelFunc
}

func (p stopAfterRefresh) Refresh(ctx context.Context, cfg api.OAuthConfig, _ string) (api.Tokens, error) {
	p.cancel()
	return p.Exchange(ctx, cfg, "", "")
}

func TestConferenceRetryBeforeCreate(t *testing.T) {
	for _, kind := range []api.Provider{api.Zoom, api.GoogleMeet, api.Teams} {
		t.Run(string(kind), func(t *testing.T) {
			w := setup(t)
			b := w.connect(t, kind)
			ref := insert(t, w.deps.Pool, b, true)
			w.exec(t, "UPDATE conference_connections SET expires_at=now()-interval '1 minute' WHERE id=$1", b.ConnectionID)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := w.deps
			d.Client = stopAfterRefresh{w.p, cancel}
			stopping, _ := worker(t, d)
			if n, err := stopping.Work(ctx, 1); n != 1 || !errors.Is(err, context.Canceled) || len(w.p.calls()) != 0 {
				t.Fatalf("expected shutdown before meeting dispatch: %d, %v", n, err)
			}
			var pending bool
			err := w.deps.Pool.QueryRow(t.Context(), `SELECT state='pending' AND due_at IS NOT NULL
				AND attempts=1 AND remote_id='' FROM conference_occurrences WHERE meeting_id=$1`, ref.MeetingID).Scan(&pending)
			if err != nil || !pending {
				t.Fatal("unsent create lost its retry", err)
			}
			w.due(t, ref)
			work(t, w.s, 1)
			state(t, w.s, ref, conferences.Ready)
			if got := w.p.calls(); len(got) != 1 || got[0].method != "create" {
				t.Fatal("expected one create after restarting")
			}
		})
	}
}

func TestConferenceRejectsZoomHostLink(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Zoom)
	ref := insert(t, w.deps.Pool, b, true)
	w.p.reply = func(_ context.Context, c command) (api.Meeting, error) {
		m := meeting(c.kind)
		m.JoinURL = "https://zoom.us/s/" + m.ID + "?zak=host-only"
		return m, nil
	}
	work(t, w.s, 1)
	state(t, w.s, ref, conferences.Uncertain)
	w.edit(t, ref, "title='Revised'")
	work(t, w.s, 0)
	var withheld bool
	if err := w.deps.Pool.QueryRow(t.Context(), "SELECT guest_sealed IS NULL FROM conference_occurrences WHERE meeting_id=$1", ref.MeetingID).Scan(&withheld); err != nil || !withheld {
		t.Fatal("unsafe link retained")
	}
	w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", ref.MeetingID)
	work(t, w.s, 1)
	cmd := w.p.calls()
	if len(cmd) != 2 || cmd[1].method != "delete" || cmd[1].id != meeting(b.Provider).ID {
		t.Fatal("lost the remote ID needed for cleanup")
	}
}

func TestConferenceTeamsReconcile(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Teams)
	ref := insert(t, w.deps.Pool, b, true)
	var creates, patches atomic.Int32
	w.p.reply = func(_ context.Context, c command) (api.Meeting, error) {
		m := meeting(c.kind)
		if c.method == "create" {
			if creates.Add(1) == 1 {
				return api.Meeting{}, api.ErrAmbiguous
			}
			m.Existing = true
			return m, nil
		}
		if patches.Add(1) == 1 {
			return api.Meeting{}, api.ErrAmbiguous
		}
		return m, nil
	}
	work(t, w.s, 1)
	state(t, w.s, ref, conferences.Uncertain)
	ref = w.edit(t, ref, "title='After the interruption'")
	w.due(t, ref)
	work(t, w.s, 1)
	// createOrGet found a conference, but the latest schedule has
	// not been confirmed. Its valid guest URL cannot be handed out.
	state(t, w.s, ref, conferences.Pending)
	w.due(t, ref)
	work(t, w.s, 1)
	state(t, w.s, ref, conferences.Ready)
	got := w.p.calls()
	if len(got) != 4 || creates.Load() != 2 || patches.Load() != 2 || got[0].schedule.ExternalID == "" {
		t.Fatal("wrong reconciliation sequence")
	}
	for i, c := range got {
		if c.schedule.ExternalID != got[0].schedule.ExternalID || (i > 0 && c.schedule.Title != "After the interruption") ||
			(i > 1 && (c.method != "update" || c.id != meeting(b.Provider).ID)) {
			t.Fatalf("wrong resource or schedule at step %d", i)
		}
	}
}

func TestConferenceRetryBudget(t *testing.T) {
	w := setup(t)
	ref := insert(t, w.deps.Pool, w.connect(t, api.Zoom), true)
	w.p.reply = func(context.Context, command) (api.Meeting, error) { return api.Meeting{}, api.ErrRateLimited }
	for attempt := 1; attempt <= 8; attempt++ {
		if attempt > 1 {
			w.due(t, ref)
		}
		work(t, w.s, 1)
		// An explicit throttle permits a retry, never on this wake.
		work(t, w.s, 0)
	}
	state(t, w.s, ref, conferences.Failed)
	if len(w.p.calls()) != 8 {
		t.Fatal("unbounded retry")
	}
}

func TestConferenceBackoffSurvivesEdits(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.Teams)
	ref := insert(t, w.deps.Pool, b, true)
	q := store.New(w.deps.Pool)
	lease, err := q.ConferenceClaim(ctx, 1)
	if err != nil || len(lease) != 1 {
		t.Fatal("missing lease", err)
	}
	moved := w.edit(t, ref, "title='Changed during request'")
	// A definitive 429 arrives with an hour's backoff for the original
	// version. A second edit follows the worker's acknowledgement.
	done, err := q.ConferenceComplete(ctx, store.ConferenceCompleteParams{
		MeetingID: ref.MeetingID, OwnerID: b.OwnerID, Provider: string(b.Provider), ConnectionID: b.ConnectionID,
		Revision: ref.Revision, Generation: lease[0].Generation, DelaySeconds: 3600, Result: "pending",
	})
	if err != nil || done.State != "pending" {
		t.Fatal("acknowledging the earlier revision", err)
	}
	moved = w.edit(t, moved, "title='Changed after response'")
	var delayed bool
	err = w.deps.Pool.QueryRow(ctx, `SELECT due_at > now()+interval '59 minutes' AND revision=$2
		FROM conference_occurrences WHERE meeting_id=$1`, moved.MeetingID, moved.Revision).Scan(&delayed)
	if err != nil || !delayed {
		t.Fatal("editing bypassed provider backoff", err)
	}
	work(t, w.s, 0)
	w.due(t, moved)
	work(t, w.s, 1)
	state(t, w.s, moved, conferences.Ready)
	if got := w.p.calls(); len(got) != 1 || got[0].schedule.Title != "Changed after response" {
		t.Fatal("failed to apply the latest draft after backoff")
	}
	abandoned := insert(t, w.deps.Pool, b, true)
	w.exec(t, `UPDATE conference_occurrences SET state='running', attempts=8, due_at=now()-interval '1 second'
		WHERE meeting_id=$1`, abandoned.MeetingID)
	work(t, w.s, 1)
	state(t, w.s, abandoned, conferences.Uncertain)
	if len(w.p.calls()) != 1 {
		t.Fatal("repeated crashes defeated the retry budget")
	}
}

func TestConferenceCheckingGrantRecovery(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Zoom)
	ref := insert(t, w.deps.Pool, b, true)
	work(t, w.s, 1)
	check := func(status string, availability conferences.State) {
		t.Helper()
		rows, err := w.auth.List(t.Context(), b.OwnerID)
		if err != nil || len(rows) != 1 || rows[0].ID != b.ConnectionID || rows[0].Status != status {
			t.Fatalf("settings did not offer %s on the original connection", status)
		}
		state(t, w.s, ref, availability)
	}
	check("ready", conferences.Ready)
	w.exec(t, "UPDATE conference_connections SET status='checking',updated_at=now() WHERE id=$1", b.ConnectionID)
	check("checking", conferences.Pending)
	w.exec(t, "UPDATE conference_connections SET updated_at=now()-interval '2 minutes' WHERE id=$1", b.ConnectionID)
	check("reconnect", conferences.Unavailable)
	if renewed := w.connect(t, b.Provider); renewed != b {
		t.Fatal("renewing a stalled verification displaced an existing conference")
	}
	check("ready", conferences.Ready)
	ref = w.edit(t, ref, "title='Rescheduled after reconnect'")
	work(t, w.s, 1)
	check("ready", conferences.Ready)
	w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", ref.MeetingID)
	work(t, w.s, 1)
	got := w.p.calls()
	if len(got) != 3 || got[0].method != "create" || got[1].method != "update" || got[2].method != "delete" ||
		got[1].id != meeting(b.Provider).ID || got[2].id != got[1].id {
		t.Fatal("reconnection duplicated a meeting or lost control of its cancellation")
	}
}

func TestConferenceConcurrentRevision(t *testing.T) {
	for _, tc := range []struct{ during, action string }{
		{"create", "move"}, {"create", "policy"}, {"create", "expire"}, {"create", "cancel"}, {"create", "shutdown"},
		{"update", "policy"}, {"update", "expire"}, {"update", "cancel"},
	} {
		t.Run(tc.during+"/"+tc.action, func(t *testing.T) {
			action := tc.action
			w := setup(t)
			b := w.connect(t, api.Zoom)
			ref := insert(t, w.deps.Pool, b, true)
			other, _ := worker(t, w.deps)
			sent := 1
			if tc.during == "update" {
				work(t, w.s, 1)
				state(t, other, ref, conferences.Ready)
				old := ref
				ref = w.edit(t, old, "title='Rescheduled'")
				state(t, other, old, conferences.Unavailable)
				sent++
			}
			entered, release := make(chan struct{}), make(chan struct{})
			var dispatched atomic.Int32
			w.p.reply = func(ctx context.Context, c command) (api.Meeting, error) {
				if c.method == tc.during && dispatched.Add(1) == 1 {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return api.Meeting{}, ctx.Err()
					}
				}
				reply := meeting(c.kind)
				if c.method == "update" {
					reply.JoinURL = "" // Zoom PATCH returns no new URL.
				}
				return reply, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := w.s.Work(ctx, 1)
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("provider never reached: %v", err)
			case <-ctx.Done():
				t.Fatal("claim was blocked")
			}
			work(t, other, 0)
			state(t, other, ref, conferences.Pending)
			latest := ref
			switch action {
			case "move":
				latest = w.edit(t, ref, "title='Moved during create'")
			case "policy":
				latest = w.edit(t, ref, "invitees=ARRAY[123]::bigint[],expires_at=expires_at+interval '1 hour'")
				state(t, other, latest, conferences.Pending)
			case "expire":
				latest = w.edit(t, ref, "expires_at=now()-interval '1 second'")
				state(t, other, latest, conferences.Unavailable)
			case "cancel":
				latest = w.edit(t, ref, "invitees=ARRAY[123]::bigint[]")
				w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", ref.MeetingID)
				state(t, other, latest, conferences.Unavailable)
			case "shutdown":
				cancel()
			}
			// No overlapping claim even after a new revision arrives.
			work(t, other, 0)
			if action != "shutdown" {
				close(release)
			}
			err := <-done
			if action == "shutdown" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("shutdown: %v", err)
				}
				state(t, other, ref, conferences.Uncertain)
				work(t, other, 0)
				if dispatched.Load() != 1 {
					t.Fatal("shutdown repeated a create")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			state(t, other, ref, conferences.Unavailable)
			switch action {
			case "move":
				state(t, other, latest, conferences.Pending)
			case "policy", "expire":
				work(t, other, 0)
				if got := w.p.calls(); len(got) != sent || got[sent-1].method != tc.during || dispatched.Load() != 1 {
					t.Fatal("local changes replayed the in-flight provider request")
				}
				if action == "policy" {
					state(t, other, latest, conferences.Ready)
					return
				}
				state(t, other, latest, conferences.Unavailable)
				latest = w.edit(t, latest, "ended_at=now(),room_id=NULL")
				state(t, other, latest, conferences.Unavailable)
			case "cancel":
				state(t, other, latest, conferences.Unavailable)
			}
			if action != "move" {
				var purged bool
				err := w.deps.Pool.QueryRow(t.Context(), `SELECT retired AND guest_sealed IS NULL
					FROM conference_occurrences WHERE meeting_id=$1`, ref.MeetingID).Scan(&purged)
				if err != nil || !purged {
					t.Fatal("late receipt retained a cancelled invitation's guest URL", err)
				}
			}
			work(t, other, 1)
			work(t, w.s, 0)
			got := w.p.calls()
			if len(got) != sent+1 || got[sent].id != meeting(b.Provider).ID || dispatched.Load() != 1 {
				t.Fatal("lost or duplicated an outstanding provider request")
			}
			if action == "move" {
				if got[sent].method != "update" || got[sent].schedule.Title != "Moved during create" {
					t.Fatal("late create superseded a newer revision")
				}
				state(t, other, latest, conferences.Ready)
			} else if got[sent].method != "delete" {
				t.Fatal("late provider reply survived cancellation")
			}
		})
	}
}

func TestConferenceSlowProvider(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Teams)
	for range 5 {
		insert(t, w.deps.Pool, b, true)
	}
	var entered atomic.Int32
	last := make(chan struct{})
	w.p.reply = func(ctx context.Context, c command) (api.Meeting, error) {
		switch entered.Add(1) {
		case 1:
			select {
			case <-last:
			case <-ctx.Done():
				return api.Meeting{}, ctx.Err()
			}
		case 5:
			close(last)
		}
		return meeting(c.kind), nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if n, err := w.s.Work(ctx, 5); err != nil || n != 5 || entered.Load() != 5 {
		t.Fatalf("one call blocked unrelated work: %d %v", n, err)
	}
}
