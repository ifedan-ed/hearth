package httpapi_test

import (
	"testing"
	"time"

	"hearth/internal/db/store"
)

// Read an expired invitation while a real reschedule holds the row lock.
// The due list sees the previous committed state. A later locked update
// must see the extension and must leave the calendar's room intact.
func TestMeetingExtendedDuringExpiry(t *testing.T) {
	e := meetingCalendarEnv(t)
	ctx := t.Context()
	member := e.user("expiryowner", false, "user")
	svc := e.app.Talk
	m, err := svc.CreatePlugNmeet(ctx, member.ID, "Moved consultation")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-24 * time.Hour)
	if err := svc.ScheduleMeeting(ctx, member.ID, m.Token, "Old slot", past.Add(-time.Hour), &past, nil); err != nil {
		t.Fatal(err)
	}
	tx, err := e.app.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	future := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	end := future.Add(time.Hour)
	moved, err := store.New(tx).TalkScheduleMeeting(ctx, store.TalkScheduleMeetingParams{
		Token: m.Token, OwnerID: member.ID, StartsAt: future, EndsAt: &end,
		Title: "New slot", Invitees: []int64{}, Grace: 3600, NextRoomID: "1234567890abcdef1234567890abcdef",
	})
	if err != nil || moved.RoomID == nil {
		t.Fatal("reschedule", err)
	}
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := svc.EndDueMeetings(ctx)
		done <- result{n, err}
	}()
	for deadline := time.Now().Add(10 * time.Second); ; {
		var blocked bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked)
		if err != nil || time.Now().After(deadline) {
			t.Fatal("expiry job did not reach the locked meeting", err)
		}
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.n != 0 {
			t.Fatal("premature retirement", r.n, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("expiry job stalled")
	}
	row, err := store.New(e.app.Pool).TalkMeetingByToken(ctx, m.Token)
	if err != nil || row.EndedAt != nil || row.RoomID == nil || *row.RoomID != *moved.RoomID ||
		row.PlugnmeetRoomID == nil || *row.PlugnmeetRoomID != *moved.PlugnmeetRoomID || !row.StartsAt.Equal(future) {
		t.Fatal("expiry job closed or changed the moved room", err)
	}
	if err := svc.EndMeetingOf(ctx, member.ID, m.Token); err != nil {
		t.Fatal("explicit end", err)
	}
	row, err = store.New(e.app.Pool).TalkMeetingByToken(ctx, m.Token)
	if err != nil || row.EndedAt == nil || row.RoomID != nil {
		t.Fatal("explicit end did not close the room", err)
	}
}
