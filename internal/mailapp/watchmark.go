package mailapp

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/jmap"
)

// Where the watcher stands in each mailbox, kept across restarts
// (mail_watch), so mail that arrives while nobody watches (a deploy,
// Hearth stopped, the mailbox signed out) is acted on once somebody does:
// invitations and cancellations reach Calendar, save rules run, and the
// last day's mail is announced (notifiable). Kept only after a check's
// work was queued, so a check cut short is done again, never lost.

// watchMark is that place: the mail server's state every change up to
// which was handled, and the newest Inbox message handled.
type watchMark struct {
	state    string // "" before a mailbox's first check
	newestAt string // its receivedAt, as the mail server wrote it, to the second
	newestID string
}

// missedPage is how many messages missed reads at a time (the fewest a
// JMAP server must hand out in one Email/get, RFC 8620 2, is 500).
const missedPage = 500

// arrivedProps are what a check needs of a new message.
var arrivedProps = []string{"id", "threadId", "mailboxIds", "keywords", "from", "to", "cc", "bcc", "receivedAt", "subject", "preview", "hasAttachment"}

// loadMark reads where an earlier follower of the mailbox stopped; a
// mailbox never watched starts now.
func (s *Service) loadMark(ctx context.Context, account int64) (watchMark, error) {
	row, err := store.New(s.pool).MailWatch(ctx, account)
	if errors.Is(err, pgx.ErrNoRows) {
		return watchMark{newestAt: jmapTime(time.Now())}, nil
	}
	return watchMark{state: row.EmailState, newestAt: row.NewestAt, newestID: row.NewestID}, err
}

// saveMark keeps the watcher's place when it moved. A failure is only
// logged: the next check tries again, and at worst work is done twice.
func (s *Service) saveMark(ctx context.Context, account int64, st *watchState) {
	if st.mark == st.saved {
		return
	}
	err := store.New(s.pool).SetMailWatch(ctx, store.SetMailWatchParams{AccountID: account,
		EmailState: st.mark.state, NewestAt: st.mark.newestAt, NewestID: st.mark.newestID})
	if err != nil {
		s.log.WarnContext(ctx, "mail: watcher's place not kept", "account", account, "err", err)
		return
	}
	st.saved = st.mark
}

// noteNewest moves the mark to the newest Inbox message of a check's new
// ones. One dated in the future is passed over: nothing after it would
// ever look new.
func (m *watchMark) noteNewest(created []jmap.Email, roles map[string]string) {
	now := jmapTime(time.Now())
	for _, e := range created {
		if inRole(e, roles, "inbox") && e.ReceivedAt >= m.newestAt && e.ReceivedAt <= now {
			m.newestAt, m.newestID = e.ReceivedAt, e.ID
		}
	}
}

// stateLost says whether err is the mail server unable to tell what
// changed since the kept state: too long ago, or a state it does not know
// (an IMAP mailbox's connection is a new one, the server was replaced).
func stateLost(err error) bool {
	var me *jmap.MethodError
	return jmap.IsCannotCalculate(err) || errors.As(err, &me) && me.Type == "invalidArguments"
}

// missed reads what arrived in the Inbox since the mark by date, for a
// mail server whose state was lost, and the state to go on from. Another
// message of the mark's own second may come again; none is left out.
func (s *Service) missed(ctx context.Context, a MailAccount, m watchMark, inbox string) (created []jmap.Email, state string, err error) {
	for pos := 0; ; {
		// The state first: mail arriving in between is then seen twice, not never.
		r, _, err := s.run(ctx, a,
			jmap.Call("Email/get", map[string]any{"ids": []string{}}, "s"),
			jmap.Call("Email/query", map[string]any{"filter": map[string]any{"inMailbox": inbox, "after": m.newestAt},
				"sort": []map[string]any{{"property": "receivedAt", "isAscending": true}}, "position": pos, "limit": missedPage}, "q"),
			jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": arrivedProps}, "n"))
		if err != nil {
			return nil, "", err
		}
		var now struct {
			State string `json:"state"`
		}
		var q struct {
			IDs []string `json:"ids"`
		}
		var n struct{ List []jmap.Email }
		if err := errors.Join(r.Get("s", &now), r.Get("q", &q), r.Get("n", &n)); err != nil {
			return nil, "", err
		}
		if pos == 0 {
			state = now.State
		}
		for _, e := range n.List {
			if e.ID != m.newestID {
				created = append(created, e)
			}
		}
		if len(q.IDs) == 0 {
			return created, state, nil
		}
		pos += len(q.IDs)
	}
}

// jmapTime is a moment as JMAP writes one (RFC 8620 1.4, UTCDate); two of
// them compare as text.
func jmapTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }
