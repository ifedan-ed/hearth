package mailapp

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
	"hearth/internal/pim"
)

// Other contacts from mail sent before Hearth watched the mailbox.
//
// The watcher keeps the recipients of mail as it reaches Sent (others.go,
// arrivals.go), so a mailbox that came to Hearth with years of sent mail
// in it knew nobody its owner had written to: the composer suggested none
// of them. Each mailbox's Sent folder is therefore read once, in a job:
//
//   - Only the Sent folder (the mailbox with the role), and of each
//     message only To, Cc, Bcc and its two dates (sentProps): never a
//     subject, a body or an attachment. TestSentHistoryReadsOnlyRecipients
//     holds the list of what is asked of the mail server.
//   - Who is kept is RecordSent's rule, through the same code
//     (unknownAmong): not the person's own addresses, not people in their
//     contacts or the directory, nothing that is not shaped as an address,
//     and nothing while the person has Other contacts switched off.
//   - Someone found is kept with the name that mail gave them and the date
//     of the latest message to them, so among the suggestions the people
//     written to lately come first, as with mail sent from now on. Someone
//     kept already is not counted again (AddOtherContactsFromHistory).
//   - Newest first, a page a time, the place kept after each page
//     (mail_sent_history): a deploy or a failure goes on from the last
//     page, and a page read twice changes nothing. After sentHistoryTurn
//     the job gives its place in the lane to the next mailbox and goes on
//     later, so one large mailbox never holds the others up.
//
// It is queued when the watcher starts following a mailbox that has not
// had it (watch.go follow): every mailbox there is after a deploy, one
// connected later, one signed in again. A lane one wide: the mail server
// limits the requests at once per mailbox, and nobody waits for this.

const (
	// jobSentHistory reads one mailbox's Sent folder for Other contacts.
	jobSentHistory = "mail.sent_history"
	// sentHistoryLane is its lane (jobs/lanes.go), one mailbox at a time.
	sentHistoryLane = "mail-history"
	// sentHistoryPage is one Email/query and Email/get page, as the
	// index's (mailsrc): within every server's limit of objects per get.
	sentHistoryPage = 100
	// sentHistoryTurn is how long one mailbox reads before it gives its
	// place to the next one waiting.
	sentHistoryTurn = 20 * time.Second
)

// sentProps is everything asked of the mail server about a sent message.
var sentProps = []string{"id", "to", "cc", "bcc", "sentAt", "receivedAt"}

// errSentAnchorGone: the message the next page starts after was deleted.
var errSentAnchorGone = errors.New("mail: the sent history's place is gone")

// SentTo is someone a message was sent to, and when.
type SentTo struct {
	Recipient
	At time.Time
}

// queueSentHistory queues the reading of an account's Sent folder unless
// it was read already. Queued again while waiting, it stays one job.
func (s *Service) queueSentHistory(ctx context.Context, account int64) {
	if s.jobs == nil {
		return
	}
	h, err := store.New(s.pool).SentHistory(ctx, account)
	if err == nil && h.DoneAt != nil {
		return
	}
	if err == nil || errors.Is(err, pgx.ErrNoRows) {
		_, err = s.jobs.EnqueueAt(ctx, jobSentHistory, jobKey(account, jobSentHistory, ""), jobPayload{Account: account}, time.Now(), jobs.PriorityNormal)
	}
	if err != nil && ctx.Err() == nil {
		s.log.WarnContext(ctx, "mail: sent history not queued", "account", account, "err", err)
	}
}

// sentHistory is the job: it reads the account's Sent folder on from
// where the last run stopped.
func (s *Service) sentHistory(ctx context.Context, a MailAccount, _ jobPayload) error {
	if a.NeedsSignIn {
		return nil // queued again when the watcher follows it once signed in
	}
	var done bool
	err := s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		done, err = s.readSentHistory(ctx, a, c, sess.MailAccount(), time.Now().Add(sentHistoryTurn))
		return err
	})
	if errors.Is(err, ErrNeedsSignIn) || errors.Is(err, ErrMailPolicy) {
		return nil // no retry can read it; the watcher queues it when it follows again
	}
	if err == nil && !done {
		return jobs.Yield(jobs.PriorityNormal)
	}
	return err
}

// readSentHistory reads pages of the account's Sent folder until the
// folder ends (true) or the turn does (false), keeping the people found
// and the place after every page.
func (s *Service) readSentHistory(ctx context.Context, a MailAccount, c jmap.Conn, acct string, until time.Time) (bool, error) {
	q := store.New(s.pool)
	h, err := q.SentHistory(ctx, a.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if h.DoneAt != nil {
		return true, nil
	}
	// Switched off: nothing is read, and nothing marked, so switching it
	// on reads the folder then (SetOtherContacts queues it).
	if err := q.EnsureMailPrefs(ctx, a.userID); err != nil {
		return false, err
	}
	if on, err := q.LockOtherContactsSwitch(ctx, a.userID); err != nil || !on {
		return true, err
	}
	box, err := sentMailbox(ctx, c, acct)
	if err != nil {
		return false, err
	}
	started, read := time.Now(), 0
	defer func() {
		s.log.InfoContext(ctx, "mail: sent history read", "account", a.ID, "messages", read, "ms", time.Since(started).Milliseconds())
	}()
	if box == "" {
		// No Sent folder on this server: there is nothing to read, ever.
		return true, q.FinishSentHistory(ctx, store.FinishSentHistoryParams{AccountID: a.ID, Messages: h.Messages})
	}
	for {
		page, err := sentPage(ctx, c, acct, box, h.Anchor)
		if errors.Is(err, errSentAnchorGone) {
			// From the top again: what was kept stays, nobody is counted twice.
			if err := q.SetSentHistory(ctx, store.SetSentHistoryParams{AccountID: a.ID}); err != nil {
				return false, err
			}
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if err := s.RecordSentHistory(ctx, a.userID, sentPeople(page, time.Now())); err != nil {
			return false, err
		}
		read += len(page)
		h.Messages += int32(len(page))
		if len(page) < sentHistoryPage {
			return true, q.FinishSentHistory(ctx, store.FinishSentHistoryParams{AccountID: a.ID, Messages: h.Messages})
		}
		h.Anchor = page[len(page)-1].ID
		if err := q.SetSentHistory(ctx, store.SetSentHistoryParams{AccountID: a.ID, Anchor: h.Anchor, Messages: h.Messages}); err != nil {
			return false, err
		}
		if !time.Now().Before(until) {
			return false, nil
		}
	}
}

// sentMailbox is the id of the account's Sent folder ("" when the server
// names none).
func sentMailbox(ctx context.Context, c jmap.Conn, acct string) (string, error) {
	r, err := jmap.Run(ctx, c, jmap.Using, jmap.Call("Mailbox/get", map[string]any{"accountId": acct, "properties": []string{"id", "role"}}, "m"))
	if err != nil {
		return "", err
	}
	var boxes struct{ List []jmap.Mailbox }
	if err := r.Get("m", &boxes); err != nil {
		return "", err
	}
	return roleIDs(boxes.List)["sent"], nil
}

// sentPage is one page of the Sent folder, newest first, starting right
// after the message `after` ("" for the first page): each message's
// recipients and dates, nothing else. A place, not a position: mail sent
// while the reading goes on arrives at the top and would shift a position.
func sentPage(ctx context.Context, c jmap.Conn, acct, box, after string) ([]jmap.Email, error) {
	query := map[string]any{
		"accountId": acct,
		"filter":    map[string]any{"inMailbox": box},
		"sort":      []map[string]any{{"property": "receivedAt", "isAscending": false}},
		"limit":     sentHistoryPage,
	}
	if after != "" {
		query["anchor"] = after
		query["anchorOffset"] = 1
	}
	r, err := jmap.Run(ctx, c, jmap.Using,
		jmap.Call("Email/query", query, "q"),
		jmap.Call("Email/get", map[string]any{"accountId": acct, "#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": sentProps}, "g"))
	if err != nil {
		return nil, err
	}
	var found struct {
		IDs []string `json:"ids"`
	}
	var me *jmap.MethodError
	if err := r.Get("q", &found); errors.As(err, &me) && me.Type == "anchorNotFound" {
		return nil, errSentAnchorGone
	} else if err != nil {
		return nil, err
	}
	var got struct{ List []jmap.Email }
	if err := r.Get("g", &got); err != nil {
		return nil, err
	}
	// In the query's order (a get may answer in any), so the last one is
	// the place the next page starts after.
	byID := make(map[string]jmap.Email, len(got.List))
	for _, e := range got.List {
		byID[e.ID] = e
	}
	out := make([]jmap.Email, 0, len(found.IDs))
	for _, id := range found.IDs {
		e, ok := byID[id]
		if !ok {
			e = jmap.Email{ID: id} // deleted between the two calls: a place only
		}
		out = append(out, e)
	}
	return out, nil
}

// sentPeople is the recipients of a page of sent messages, each once,
// with the latest date a message to them carries and the name that
// message gave them (a name from an older one when it gave none).
func sentPeople(page []jmap.Email, now time.Time) []SentTo {
	var out []SentTo
	at := map[string]int{}
	for _, e := range page {
		when, ok := sentWhen(e, now)
		if !ok {
			continue
		}
		for _, r := range sentRecipients(e) {
			i, seen := at[r.Email]
			if !seen {
				at[r.Email] = len(out)
				out = append(out, SentTo{Recipient: r, At: when})
				continue
			}
			if when.After(out[i].At) {
				out[i].At = when
				if r.Name != "" {
					out[i].Name = r.Name
				}
			}
			if out[i].Name == "" {
				out[i].Name = r.Name
			}
		}
	}
	return out
}

// sentWhen is when a message was sent: its Date header, else when the
// server stored it; never later than now (a sender's clock can be wrong,
// and a date ahead would keep someone on top for good).
func sentWhen(e jmap.Email, now time.Time) (time.Time, bool) {
	for _, v := range []string{e.SentAt, e.ReceivedAt} {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
		if err != nil || t.IsZero() {
			continue
		}
		if t.After(now) {
			t = now
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}

// RecordSentHistory keeps people found in mail sent in the past, by
// RecordSent's rule for who is kept. Unlike RecordSent it counts nobody:
// someone kept already only moves up when a later message to them is
// found. Recording the same people again changes nothing.
func (s *Service) RecordSentHistory(ctx context.Context, userID int64, people []SentTo) error {
	if len(people) == 0 {
		return nil
	}
	emails := make([]string, len(people))
	byEmail := map[string]SentTo{}
	for i, p := range people {
		emails[i] = pim.FoldAddress(p.Email)
		if _, dup := byEmail[emails[i]]; !dup {
			byEmail[emails[i]] = p
		}
	}
	unknown, _, err := s.unknownAmong(ctx, userID, emails, 0)
	if err != nil || len(unknown) == 0 {
		return err
	}
	names, sent := make([]string, len(unknown)), make([]time.Time, len(unknown))
	for i, e := range unknown {
		names[i], sent[i] = strings.TrimSpace(byEmail[e].Name), byEmail[e].At
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.EnsureMailPrefs(ctx, userID); err != nil {
			return err
		}
		// The switch, held until this commits (switching off waits).
		on, err := q.LockOtherContactsSwitch(ctx, userID)
		if err != nil || !on {
			return err
		}
		return q.AddOtherContactsFromHistory(ctx, store.AddOtherContactsFromHistoryParams{UserID: userID, Emails: unknown, Names: names, Sent: sent})
	})
}
