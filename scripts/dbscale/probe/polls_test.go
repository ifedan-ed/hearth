//go:build dbprobe

package probe

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// The poll writer must touch one revision and the intended participant.
// A disabled SIP installation needs at most one row at each worker wake-up.
func TestProbeDatePollAndDialIn(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 247); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	exec(t, pool, scaleFixture(t, "polls"))
	exec(t, pool, "VACUUM (ANALYZE)")
	r := &probeRead{Pool: pool}
	q := store.New(r)
	tables := []string{"appt_polls", "appt_poll_options", "appt_poll_votes", "fs_entries", "activities", "jobs", "shares"}
	p, err := q.ApptPollByToken(ctx, "poll-1-1")
	if err != nil {
		t.Fatal(err)
	}
	r.measure(t, "ApptPollByToken", tables...)
	page, err := q.ApptPolls(ctx, p.OwnerID)
	if err != nil || len(page) != 50 || page[0].Votes != 20 {
		t.Fatalf("poll list has %d rows: %v", len(page), err)
	}
	r.measure(t, "ApptPolls 50 polls", tables...)
	options, err := q.ApptPollOptions(ctx, p.ID)
	if err != nil || len(options) != 8 {
		t.Fatalf("poll has %d times: %v", len(options), err)
	}
	r.measure(t, "ApptPollOptions", tables...)
	votes, err := q.ApptPollVotes(ctx, p.ID)
	if err != nil || len(votes) != 20 {
		t.Fatalf("poll has %d people: %v", len(votes), err)
	}
	r.measure(t, "ApptPollVotes", tables...)
	chosen := options[0].ID
	answers := []byte(fmt.Sprintf(`{"%d":"maybe"}`, chosen))
	token := sha256.Sum256([]byte("new poll participant"))
	measureWrite(t, r, "ApptCreateVote", -1, tables, func(w *store.Queries) error {
		_, err := w.ApptCreateVote(ctx, store.ApptCreateVoteParams{
			PollID: p.ID, Name: "Guest", Answers: answers, TokenHash: token[:],
		})
		return err
	})
	measureWrite(t, r, "ApptUpdateVote", -1, tables, func(w *store.Queries) error {
		_, err := w.ApptUpdateVote(ctx, store.ApptUpdateVoteParams{
			PollID: p.ID, Name: "Guest", Answers: answers, ID: votes[0].ID,
		})
		return err
	})
	measureWrite(t, r, "ApptDeleteVote", 1, tables, func(w *store.Queries) error {
		_, err := w.ApptDeleteVote(ctx, store.ApptDeleteVoteParams{ID: votes[0].ID, PollID: p.ID, OwnerID: p.OwnerID})
		return err
	})
	measureWrite(t, r, "ApptClosePoll", -1, tables, func(w *store.Queries) error {
		_, err := w.ApptClosePoll(ctx, store.ApptClosePollParams{
			ID: p.ID, OwnerID: p.OwnerID, ChosenOption: &chosen, UpdatedAt: p.UpdatedAt, EventUid: "event",
		})
		return err
	})
	if err := q.TalkSetDialIn(ctx, store.TalkSetDialInParams{Numbers: []byte("[]"), TrunkAddresses: []string{}}); err != nil {
		t.Fatal(err)
	}
	measureWrite(t, r, "TalkDialInForSync", -1, tables, func(w *store.Queries) error {
		_, err := w.TalkDialInForSync(ctx)
		return err
	})
	measureWrite(t, r, "TalkDisableDialIn", 1, tables, func(w *store.Queries) error {
		return w.TalkDisableDialIn(ctx)
	})
	measureWrite(t, r, "TalkDialInCleared", 1, tables, func(w *store.Queries) error {
		return w.TalkDialInCleared(ctx)
	})
}
