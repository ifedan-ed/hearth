package conferences_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	api "hearth/internal/conferenceapi"
	"hearth/internal/conferences"
	"hearth/internal/db/store"
	"hearth/internal/reseal"
)

func TestConferenceLifecycle(t *testing.T) {
	for _, p := range []api.Provider{api.GoogleMeet, api.Zoom, api.Teams, api.Webex} {
		t.Run(string(p), func(t *testing.T) {
			w := setup(t)
			b := w.connect(t, p)
			ref := insert(t, w.deps.Pool, b, false)
			if ref.Revision != 0 {
				t.Fatal("unscheduled placeholder got a revision")
			}
			work(t, w.s, 0)
			ref = w.edit(t, ref, `ends_at=starts_at+interval '1 hour',expires_at=starts_at+interval '2 hours'`)
			if ref.Revision != 1 {
				t.Fatal("missing initial revision")
			}
			state(t, w.s, ref, conferences.Pending)
			work(t, w.s, 1)
			state(t, w.s, ref, conferences.Ready)
			if again := w.edit(t, ref, "title=title,starts_at=starts_at,invitees=invitees"); again != ref {
				t.Fatal("no-op edit queued work")
			}
			work(t, w.s, 0)
			// Several local edits coalesce to the latest wanted version.
			moved := w.edit(t, ref, "title='Revised'")
			moved = w.edit(t, moved, `starts_at=starts_at+interval '1 day',ends_at=ends_at+interval '1 day',expires_at=expires_at+interval '1 day'`)
			if moved.Revision != 3 {
				t.Fatal("a version changed without a revision")
			}
			state(t, w.s, ref, conferences.Unavailable)
			state(t, w.s, moved, conferences.Pending)
			work(t, w.s, 1)
			state(t, w.s, moved, conferences.Ready)
			w.edit(t, moved, "ended_at=now(),room_id=NULL")
			state(t, w.s, moved, conferences.Unavailable)
			var withheld bool
			if err := w.deps.Pool.QueryRow(t.Context(), "SELECT retired AND guest_sealed IS NULL FROM conference_occurrences WHERE meeting_id=$1", ref.MeetingID).Scan(&withheld); err != nil || !withheld {
				t.Fatal("cancellation retained the guest URL")
			}
			work(t, w.s, 1)
			w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", ref.MeetingID)
			work(t, w.s, 0)
			got := w.p.calls()
			want := []string{"create", "update", "delete"}
			if p == api.GoogleMeet {
				want = []string{"create", "end"}
			}
			if len(got) != len(want) {
				t.Fatalf("got %d provider requests, want %d", len(got), len(want))
			}
			for i, cmd := range got {
				if cmd.method != want[i] || cmd.kind != p || (i > 0 && cmd.id != meeting(p).ID) {
					t.Fatalf("wrong provider or resource on request %d", i)
				}
			}
			if p != api.GoogleMeet && (got[1].schedule.Title != "Revised" || !got[1].schedule.StartsAt.After(got[0].schedule.StartsAt) ||
				got[0].schedule.ExternalID == "" || got[1].schedule.ExternalID != got[0].schedule.ExternalID) {
				t.Fatal("the latest schedule was not applied to the original resource")
			}
		})
	}
}

func TestConferenceTransactions(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Zoom)
	ctx := t.Context()
	tx, err := w.deps.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_ = insert(t, tx, b, true)
	work(t, w.s, 0)
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	work(t, w.s, 0)
	ref := insert(t, w.deps.Pool, b, true)
	work(t, w.s, 1)
	tx, err = w.deps.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE talk_meetings SET title='Rollback' WHERE id=$1`, ref.MeetingID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM talk_meetings WHERE id=$1", ref.MeetingID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	work(t, w.s, 0)
	state(t, w.s, ref, conferences.Ready)
	if len(w.p.calls()) != 1 {
		t.Fatal("an uncommitted reservation reached the provider")
	}
	// Cancellation before the first claim is entirely local.
	other := insert(t, w.deps.Pool, b, true)
	w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", other.MeetingID)
	work(t, w.s, 1)
	if len(w.p.calls()) != 1 {
		t.Fatal("cancelled reservation was created")
	}
}

// Extending a live link or changing who may join directly is local.
// In particular a Zoom meeting can no longer be PATCHed after it starts.
func TestConferenceLocalAdmission(t *testing.T) {
	for _, p := range []api.Provider{api.GoogleMeet, api.Zoom, api.Teams, api.Webex} {
		t.Run(string(p), func(t *testing.T) {
			w := setup(t)
			ref := insert(t, w.deps.Pool, w.connect(t, p), true)
			// A policy change can precede even the first dispatch.
			guests := w.edit(t, ref, "invitees=ARRAY[102]::bigint[]")
			state(t, w.s, ref, conferences.Unavailable)
			state(t, w.s, guests, conferences.Pending)
			work(t, w.s, 1)
			state(t, w.s, guests, conferences.Ready)
			extended := w.edit(t, guests, "expires_at=expires_at+interval '1 hour'")
			state(t, w.s, guests, conferences.Unavailable)
			state(t, w.s, extended, conferences.Ready)
			removed := w.edit(t, extended, "invitees='{}'")
			state(t, w.s, extended, conferences.Unavailable)
			state(t, w.s, removed, conferences.Ready)
			open := w.edit(t, removed, "open_door=true")
			state(t, w.s, removed, conferences.Unavailable)
			state(t, w.s, open, conferences.Ready)
			private := w.edit(t, open, "open_door=false")
			state(t, w.s, open, conferences.Unavailable)
			state(t, w.s, private, conferences.Ready)
			work(t, w.s, 0)
			var intact bool
			err := w.deps.Pool.QueryRow(t.Context(), `SELECT revision=$2 AND applied_revision=$2 AND generation=1 AND due_at IS NULL
				FROM conference_occurrences WHERE meeting_id=$1`, ref.MeetingID, ref.Revision).Scan(&intact)
			if err != nil || !intact || len(w.p.calls()) != 1 {
				t.Fatal("local edits invalidated the provider receipt", err)
			}
			// Only the latest schedule can go live. Changing local policy
			// while a real reschedule is queued must not bypass that wait.
			move := w.edit(t, private, "title='Provider-side change'")
			latest := w.edit(t, move, "invitees=ARRAY[103]::bigint[]")
			state(t, w.s, private, conferences.Unavailable)
			state(t, w.s, move, conferences.Unavailable)
			state(t, w.s, latest, conferences.Pending)
			work(t, w.s, 1)
			state(t, w.s, latest, conferences.Ready)
			work(t, w.s, 0)
			calls := w.p.calls()
			if p == api.GoogleMeet {
				if len(calls) != 1 {
					t.Fatal("updated a Meet space's schedule")
				}
			} else if len(calls) != 2 || calls[1].method != "update" || calls[1].id != meeting(p).ID ||
				calls[1].schedule.Title != "Provider-side change" {
				t.Fatal("lost the original resource or latest schedule")
			}
		})
	}
}

func TestConferenceExtendedBeforeDispatch(t *testing.T) {
	w := setup(t)
	ref := insert(t, w.deps.Pool, w.connect(t, api.Zoom), true)
	expired := w.edit(t, ref, "expires_at=now()-interval '1 second'")
	work(t, w.s, 1)
	state(t, w.s, expired, conferences.Unavailable)
	if len(w.p.calls()) != 0 {
		t.Fatal("dispatched an expired meeting")
	}
	extended := w.edit(t, expired, "expires_at=ends_at+interval '1 hour'")
	state(t, w.s, expired, conferences.Unavailable)
	state(t, w.s, extended, conferences.Pending)
	work(t, w.s, 0)
	w.due(t, extended)
	work(t, w.s, 1)
	state(t, w.s, extended, conferences.Ready)
	if len(w.p.calls()) != 1 {
		t.Fatal("retry after extension did not create exactly one meeting")
	}
}

func TestConferenceGrantAndExpiry(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Zoom)
	ref := insert(t, w.deps.Pool, b, true)
	work(t, w.s, 1)
	state(t, w.s, ref, conferences.Ready)
	for _, wrong := range []func(*conferences.Ref){
		func(r *conferences.Ref) { r.Binding.OwnerID++ },
		func(r *conferences.Ref) { r.Binding.Provider = api.Teams },
		func(r *conferences.Ref) { r.Binding.ConnectionID += "x" },
		func(r *conferences.Ref) { r.Revision++ },
	} {
		bad := ref
		wrong(&bad)
		state(t, w.s, bad, conferences.Unavailable)
	}
	for _, set := range []string{"conference_provider='teams'", "conference_connection_id=repeat('a',43)", "plugnmeet_connection_id='elsewhere'"} {
		if _, err := w.deps.Pool.Exec(t.Context(), "UPDATE talk_meetings SET "+set+" WHERE id=$1", ref.MeetingID); err == nil {
			t.Fatal("allowed changing the pinned account")
		}
	}
	w.exec(t, "UPDATE users SET disabled_at=now() WHERE id=$1", b.OwnerID)
	state(t, w.s, ref, conferences.Unavailable)
	w.exec(t, "UPDATE users SET disabled_at=NULL WHERE id=$1", b.OwnerID)
	d := w.deps
	d.Registrations = nil
	disabled, _ := worker(t, d)
	state(t, disabled, ref, conferences.Unavailable)
	expired := insert(t, w.deps.Pool, b, true)
	expired = w.edit(t, expired, `expires_at=now()-interval '1 second'`)
	state(t, w.s, expired, conferences.Unavailable)
	work(t, w.s, 1)
	if err := w.auth.Disconnect(t.Context(), b.OwnerID, b.Provider, b.ConnectionID); err != nil {
		t.Fatal(err)
	}
	state(t, w.s, ref, conferences.Unavailable)
	if replacement := w.connect(t, b.Provider); replacement == b {
		t.Fatal("replacement reused a disconnected grant")
	}
	ref = w.edit(t, ref, "title='No transfer'")
	work(t, w.s, 1)
	state(t, w.s, ref, conferences.Unavailable)
	w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", ref.MeetingID)
	work(t, w.s, 1)
	if len(w.p.calls()) != 1 {
		t.Fatal("used another connection or provisioned an expired invitation")
	}
}

func TestConferenceExpiryBeforeSweep(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	b := w.connect(t, api.GoogleMeet)
	ref := insert(t, w.deps.Pool, b, true)
	work(t, w.s, 1)
	state(t, w.s, ref, conferences.Ready)
	expired := w.edit(t, ref, `expires_at=now()-interval '1 second'`)
	state(t, w.s, ref, conferences.Unavailable)
	state(t, w.s, expired, conferences.Unavailable)
	work(t, w.s, 0)
	q := store.New(w.deps.Pool)
	ids, err := q.TalkMeetingsDue(ctx)
	if err != nil || len(ids) != 1 || ids[0] != ref.MeetingID {
		t.Fatal("sweep missed expired meeting", err)
	}
	if _, err := q.TalkEndMeeting(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	work(t, w.s, 1)
	if got := w.p.calls(); len(got) != 2 || got[1].method != "end" || got[1].id != meeting(api.GoogleMeet).ID {
		t.Fatal("expired Meet conference was not ended")
	}
}

func TestConferenceOwnerRemoval(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Teams)
	ref := insert(t, w.deps.Pool, b, true)
	work(t, w.s, 1)
	w.exec(t, "DELETE FROM users WHERE id=$1", b.OwnerID)
	state(t, w.s, ref, conferences.Unavailable)
	work(t, w.s, 1)
	var retained bool
	err := w.deps.Pool.QueryRow(t.Context(), `SELECT retired AND state='failed' AND guest_sealed IS NULL AND
		remote_id=$2 AND completed_at IS NOT NULL AND due_at IS NULL
		FROM conference_occurrences WHERE meeting_id=$1`, ref.MeetingID, meeting(b.Provider).ID).Scan(&retained)
	if err != nil || !retained || len(w.p.calls()) != 1 {
		t.Fatal("deleted owner lost cleanup record or retained usable credentials")
	}
	w.exec(t, `UPDATE conference_occurrences SET completed_at=now()-interval '31 days' WHERE meeting_id=$1`, ref.MeetingID)
	work(t, w.s, 0)
	if err := w.deps.Pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM conference_occurrences)").Scan(&retained); err != nil || retained {
		t.Fatal("expired receipt was retained")
	}
}

func TestConferenceGuestKeyRotation(t *testing.T) {
	w := setup(t)
	b := w.connect(t, api.Zoom)
	a := insert(t, w.deps.Pool, b, true)
	other := insert(t, w.deps.Pool, b, true)
	work(t, w.s, 2)
	var sealed []byte
	err := w.deps.Pool.QueryRow(t.Context(), "SELECT guest_sealed FROM conference_occurrences WHERE meeting_id=$1", a.MeetingID).Scan(&sealed)
	if err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("visitorPass")) {
		t.Fatal("guest passcode was not sealed")
	}
	// Both fixtures have the same provider ID. Neither can use the
	// other's ciphertext, even with the same grant and revision.
	w.exec(t, "UPDATE conference_occurrences SET guest_sealed=$2 WHERE meeting_id=$1", other.MeetingID, sealed)
	state(t, w.s, other, conferences.Failed)
	w.exec(t, "DELETE FROM talk_meetings WHERE id=$1", other.MeetingID)
	work(t, w.s, 1)
	a = w.edit(t, a, "title='Moving during key rotation'")
	key := bytes.Repeat([]byte{9}, 32)
	counts, err := reseal.Run(t.Context(), w.deps.Pool, reseal.Columns(), w.deps.MasterKey, key)
	if err != nil {
		t.Fatal(err)
	}
	var moved int
	for _, c := range counts {
		if c.Table == "conference_occurrences" && c.Column == "guest_sealed" {
			moved += c.Moved
		}
	}
	if moved != 1 {
		t.Fatalf("resealed %d guest links, want one", moved)
	}
	d := w.deps
	d.MasterKey = key
	rotated, _ := worker(t, d)
	work(t, rotated, 1)
	state(t, rotated, a, conferences.Ready)
	state(t, w.s, a, conferences.Failed)
	if _, err := conferences.New(w.deps.Pool, w.auth, nil); err == nil {
		t.Fatal("accepted missing master key")
	}
}

// A calendar app can change a meeting that has begun (a new title, a later
// end). Zoom and Webex refuse to move it, but its link still works: guests
// keep getting in, and nothing is sent. Moved into the future again, the
// meeting is moved at the provider as usual.
func TestConferenceChangedWhileItRuns(t *testing.T) {
	for _, p := range []api.Provider{api.Zoom, api.Webex} {
		t.Run(string(p), func(t *testing.T) {
			w := setup(t)
			// As the real client, which never sends a start in the past.
			w.p.reply = func(_ context.Context, c command) (api.Meeting, error) {
				if c.method != "delete" && !api.ZoomWindow(c.schedule.StartsAt, c.schedule.EndsAt, time.Now()) {
					return api.Meeting{}, api.ErrInvalid
				}
				return meeting(c.kind), nil
			}
			ref := insert(t, w.deps.Pool, w.connect(t, p), true)
			work(t, w.s, 1)
			state(t, w.s, ref, conferences.Ready)
			begun := w.edit(t, ref, `title='Runs over',starts_at=now()-interval '10 minutes',ends_at=now()+interval '1 hour'`)
			work(t, w.s, 1)
			state(t, w.s, begun, conferences.Ready)
			if got := w.p.calls(); len(got) != 1 {
				t.Fatalf("%d provider requests, want only the create", len(got))
			}
			later := w.edit(t, begun, `starts_at=now()+interval '2 hours',ends_at=now()+interval '3 hours'`)
			work(t, w.s, 1)
			state(t, w.s, later, conferences.Ready)
			if got := w.p.calls(); len(got) != 2 || got[1].method != "update" || got[1].schedule.Title != "Runs over" {
				t.Fatal("the later move was not sent to the provider")
			}
		})
	}
}
