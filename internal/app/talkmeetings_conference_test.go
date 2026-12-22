package app

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/bigbluebutton"
	"hearth/internal/db/store"
	"hearth/internal/pim"
	"hearth/internal/talk"
	"hearth/internal/testenv"
)

// An invitee-only change invalidates local delegated admission without
// scheduling a remote update. A title change must still reach a provider
// even if a worker already holds the previous reservation's lease.
func TestTalkMeetingProviderBookingMirror(t *testing.T) {
	for _, provider := range []string{"zoom", "bigbluebutton"} {
		t.Run(provider, func(t *testing.T) { checkBookingMirror(t, provider) })
	}
}

func checkBookingMirror(t *testing.T, provider string) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	q := store.New(pool)
	owner, early, late := calendarHookUser(t, q, "organiser"), calendarHookUser(t, q, "early"), calendarHookUser(t, q, "late")
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	held := &heldMeetingChange{}
	p.AddHook(held)
	cal, err := p.CreateCollection(ctx, owner, pim.NewCollection{Name: "Bookings", Kind: pim.KindCalendar})
	if err != nil {
		t.Fatal(err)
	}
	hook := talkMeetings{t: talk.New(talk.Deps{Pool: pool}), pim: p, log: slog.Default()}
	room, err := q.TalkCreateMeetingRoom(ctx, store.TalkCreateMeetingRoomParams{Name: "Original", CreatedBy: &owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Hour).Add(24 * time.Hour)
	end, expiry := start.Add(time.Hour), start.Add(2*time.Hour)
	params := store.TalkCreateMeetingParams{Token: bigbluebutton.NewRoomID()[:22], RoomID: &room, OwnerID: owner.ID,
		StartsAt: start, EndsAt: &end, ExpiresAt: &expiry, Title: "Original"}
	delegated := provider == "zoom"
	if delegated {
		pin := strings.Repeat("a", 43)
		if n, err := q.ConferenceAttach(ctx, store.ConferenceAttachParams{ID: pin, Provider: provider, Registration: strings.Repeat("b", 43),
			UserID: owner.ID, HostID: "host", OrgID: "org", Email: owner.Email, ExpiresAt: expiry, AccessSealed: []byte{1}, RefreshSealed: []byte{2}}); err != nil || n != 1 {
			t.Fatal("synthetic connection unavailable", err)
		}
		params.ConferenceProvider, params.ConferenceConnectionID = &provider, &pin
	} else {
		pin, id := strings.Repeat("a", 64), bigbluebutton.NewRoomID()
		params.BigbluebuttonConnectionID, params.BigbluebuttonRoomID = &pin, &id
	}
	m, err := q.TalkCreateMeeting(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	save := func(title string, at time.Time, attendee pim.User) {
		t.Helper()
		data := fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:appt-one\r\n"+
			"DTSTAMP:20260101T000000Z\r\nDTSTART:%s\r\nDTEND:%s\r\nSUMMARY:%s\r\nORGANIZER:mailto:%s\r\nATTENDEE:mailto:%s\r\n"+
			"%s:%s\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", at.Format("20060102T150405Z"), at.Add(time.Hour).Format("20060102T150405Z"),
			title, owner.Email, attendee.Email, pim.PropTalkMeeting, m.Token)
		opt := pim.Put{Origin: "scheduling", BookingMove: true}
		if held.last.New == nil {
			opt.IssuedMeeting, opt.IfNoneMatch = &m.Token, true
		} else {
			opt.IfMatch = held.last.New.ETag
		}
		if _, _, err := p.PutObject(ctx, owner, cal, "appt-one.ics", []byte(data), opt); err != nil {
			t.Fatal(err)
		}
		hook.Changed(ctx, held.last)
	}
	check := func(title string, at time.Time, guest, local, scheduled int64, state string) string {
		t.Helper()
		r, err := q.TalkMeetingByToken(ctx, m.Token)
		if err != nil || r.EndedAt != nil || r.Title != title || !r.StartsAt.Equal(at) || !slices.Equal(r.Invitees, []int64{guest}) {
			t.Fatal("meeting did not follow the latest booking metadata", err)
		}
		if !delegated {
			if r.BigbluebuttonRoomID == nil {
				t.Fatal("missing BigBlueButton room")
			}
			return *r.BigbluebuttonRoomID
		}
		o, err := q.ConferenceAccess(ctx, store.ConferenceAccessParams{MeetingID: m.ID, OwnerID: owner.ID, Provider: provider,
			ConnectionID: *m.ConferenceConnectionID, Revision: local})
		if err != nil || o.ScheduleRevision != scheduled || o.State != state {
			t.Fatalf("local revision %d, expected scheduled revision %d (%s), got %d (%s): %v", local, scheduled, state, o.ScheduleRevision, o.State, err)
		}
		return ""
	}
	claim := func(version int64) func() {
		t.Helper()
		if !delegated {
			return func() {}
		}
		jobs, err := q.ConferenceClaim(ctx, 2)
		if err != nil || len(jobs) != 1 || jobs[0].Revision != version || jobs[0].MeetingID != m.ID {
			t.Fatalf("missing single provider update for revision %d: %v", version, err)
		}
		j := jobs[0]
		return func() {
			t.Helper()
			done, err := q.ConferenceComplete(ctx, store.ConferenceCompleteParams{MeetingID: j.MeetingID, OwnerID: j.OwnerID, Provider: provider,
				ConnectionID: j.ConnectionID, Generation: j.Generation, Revision: j.Revision, AppliedRevision: j.Revision,
				Result: "ready", DelaySeconds: -1, RemoteID: "test-room", GuestSealed: []byte{3}})
			if err != nil || done.State == "" {
				t.Fatal("provider receipt lost", err)
			}
		}
	}
	save("Original", start, early)
	first := check("Original", start, early.ID, 2, 1, "pending")
	claim(1)()
	save("Original", start, late)
	second := check("Original", start, late.ID, 3, 1, "ready")
	if !delegated && first == second {
		t.Fatal("changed admission reused the BigBlueButton room")
	}
	hook.Changed(ctx, held.last)
	if check("Original", start, late.ID, 3, 1, "ready") != second {
		t.Fatal("unchanged metadata rotated the provider room")
	}
	if n, err := q.TalkRescheduleConference(ctx, store.TalkRescheduleConferenceParams{Token: m.Token, OwnerID: owner.ID,
		PreviousStart: start, PreviousEnd: end, StartsAt: end, EndsAt: expiry, Grace: talk.MeetingGrace.Seconds(), NextRoomID: bigbluebutton.NewRoomID(),
		BigbluebuttonConnectionID: m.BigbluebuttonConnectionID, ConferenceProvider: m.ConferenceProvider, ConferenceConnectionID: m.ConferenceConnectionID}); err != nil || n != 1 {
		t.Fatal("provider reservation did not move", err)
	}
	complete := claim(4)
	hook.Changed(ctx, held.last)
	moved := check("Original", end, late.ID, 4, 4, "running")
	save("Revised", end, late)
	revised := check("Revised", end, late.ID, 5, 5, "running")
	if !delegated && (moved == second || revised == moved) {
		t.Fatal("new time or title retained the old BigBlueButton room")
	}
	complete()
	check("Revised", end, late.ID, 5, 5, "pending")
	claim(5)()
	hook.Changed(ctx, held.last)
	if check("Revised", end, late.ID, 5, 5, "ready") != revised {
		t.Fatal("duplicate completion rotated the provider room")
	}
	if jobs, err := q.ConferenceClaim(ctx, 2); err != nil || len(jobs) != 0 {
		t.Fatal("unexpected extra provider work", err)
	}
}
