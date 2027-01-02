package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
)

// Timed work on mail, on Hearth's scheduler (internal/jobs), so it
// happens to the second with every browser closed:
//
//   - snooze: a conversation waits in Snoozed, then comes back to the
//     Inbox unread and on top;
//   - remind: if nobody but the sender wrote in the conversation by then,
//     the sent message comes back to the Inbox marked $remind;
//   - send: a message waiting in Scheduled is submitted at its time;
//   - saverule: a new message's attachments are saved into the folder a
//     rule names for its sender (saverules.go), due at once.
//
// "On top": JMAP emails are immutable and lists are by receivedAt, so the
// newest message is imported again from its own blob with receivedAt now,
// and the old copy destroyed by its exact id. Message-ID and threading
// stay the same.
//
// Jobs are keyed "acct:<account>:<kind>:<email id>", so setting one again
// moves it, and an account's jobs are found (and removed with it) by
// prefix.

const (
	jobSnooze = "mail.snooze"
	jobRemind = "mail.remind"
	jobSend   = "mail.send"
	// jobItip acts on an invitation, cancellation or answer that arrived
	// (arrivals.go).
	jobItip = "mail.itip"
	// maxAhead bounds how far ahead anything can be set.
	maxAhead = 366 * 24 * time.Hour
	// Keywords the jobs set: the web app shows "No reply yet" for $remind.
	kwRemind  = "$remind"
	kwSnoozed = "$snoozed"
)

// jobKinds are every kind of an account's work, cancelled with it
// (forgetJobs); timedKinds the ones the person set a time for and sees
// waiting (Timed). An arrival's work (itip, saverule) is due at once and
// is not the person's to list or bring forward.
var (
	jobKinds   = []string{jobSnooze, jobRemind, jobSend, jobItip, jobSaveRule}
	timedKinds = []string{jobSnooze, jobRemind, jobSend}
)

func jobPrefix(account int64) string { return fmt.Sprintf("acct:%d:", account) }

func jobKey(account int64, kind, emailID string) string {
	return fmt.Sprintf("acct:%d:%s:%s", account, strings.TrimPrefix(kind, "mail."), emailID)
}

// jobPayload is every mail job's data; each kind uses its part.
type jobPayload struct {
	Account   int64    `json:"account"`
	EmailIDs  []string `json:"emailIds,omitempty"`
	SnoozedID string   `json:"snoozedId,omitempty"`
	// MessageIDs name the job's messages in an IMAP mailbox, where moving
	// them (a snooze to Snoozed, a sent message to Sent) gives them new ids
	// (snoozed, sentMessage).
	MessageIDs []string   `json:"messageIds,omitempty"`
	EmailID    string     `json:"emailId,omitempty"`
	IdentityID string     `json:"identityId,omitempty"`
	RemindAt   *time.Time `json:"remindAt,omitempty"`
	Subject    string     `json:"subject,omitempty"`
	// Again: an arrived cancellation found nothing to cancel, and this is
	// its second look (itipArrived).
	Again bool `json:"again,omitempty"`
	// Rule is a save rule's id (mail_save_rules).
	Rule int64 `json:"rule,omitempty"`
}

// Timed is one waiting piece of timed work, for the web app ("Snoozed
// until", "Sends at", "Cancel send").
type Timed struct {
	Kind     string    `json:"kind" enum:"snooze,remind,send"`
	Key      string    `json:"key"`
	At       time.Time `json:"at"`
	EmailIDs []string  `json:"emailIds"`
}

// Timed lists an account's waiting work.
func (s *Service) Timed(ctx context.Context, u User, account int64) ([]Timed, error) {
	if _, err := s.Account(ctx, u, account); err != nil {
		return nil, err
	}
	list, err := s.jobs.WaitingByPrefix(ctx, jobPrefix(account), timedKinds...)
	if err != nil {
		return nil, err
	}
	out := make([]Timed, 0, len(list))
	for _, j := range list {
		var p jobPayload
		_ = json.Unmarshal(j.Payload, &p)
		ids := p.EmailIDs
		if p.EmailID != "" {
			ids = []string{p.EmailID}
		}
		out = append(out, Timed{Kind: strings.TrimPrefix(j.Kind, "mail."), Key: j.Key, At: j.RunAt, EmailIDs: ids})
	}
	return out, nil
}

func checkWhen(at time.Time) error {
	if at.Before(time.Now().Add(-time.Minute)) || at.After(time.Now().Add(maxAhead)) {
		return fault.New(400, "bad_time", "Choose a time in the future, within a year")
	}
	return nil
}

// Snooze sets a conversation's return; the web app has already moved its
// messages to Snoozed (or does so right after: the job first, so that
// nothing moves without a way back).
func (s *Service) Snooze(ctx context.Context, u User, account int64, emailIDs []string, snoozedID string, until time.Time, subject string) (string, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return "", err
	}
	if err := checkWhen(until); err != nil {
		return "", err
	}
	if len(emailIDs) == 0 || snoozedID == "" {
		return "", fault.New(400, "bad_snooze", "Nothing to snooze")
	}
	msgs, err := s.messageIDs(ctx, a, emailIDs)
	if err != nil {
		return "", err
	}
	key := jobKey(account, jobSnooze, emailIDs[0])
	_, err = s.jobs.Enqueue(ctx, jobSnooze, key, jobPayload{Account: account, EmailIDs: emailIDs, MessageIDs: msgs, SnoozedID: snoozedID, Subject: subject}, until)
	return key, err
}

// messageIDs are the Message-IDs of an IMAP mailbox's messages; none for a
// JMAP one, whose messages keep their ids for good.
func (s *Service) messageIDs(ctx context.Context, a MailAccount, emailIDs []string) ([]string, error) {
	if a.Kind != KindIMAP {
		return nil, nil
	}
	r, _, err := s.run(ctx, a, jmap.Call("Email/get", map[string]any{"ids": emailIDs, "properties": []string{"messageId"}}, "e"))
	if err != nil {
		return nil, err
	}
	var got struct{ List []jmap.Email }
	if err := r.Get("e", &got); err != nil {
		return nil, err
	}
	var out []string
	for _, e := range got.List {
		out = append(out, e.MessageID...)
	}
	return out, nil
}

// snoozedProps are what wake needs of a message.
var snoozedProps = []string{"id", "mailboxIds", "keywords", "blobId", "receivedAt", "subject", "messageId"}

// snoozed finds a snooze's messages that are still in the Snoozed folder:
// by their ids, and in an IMAP mailbox by their Message-IDs, as the move
// there gave them new ids (found by the old ones only, a conversation
// snoozed in Gmail or any IMAP mailbox never came back).
func (s *Service) snoozed(ctx context.Context, a MailAccount, p jobPayload) ([]jmap.Email, error) {
	calls := []jmap.Invocation{jmap.Call("Email/get", map[string]any{"ids": p.EmailIDs, "properties": snoozedProps}, "e")}
	if len(p.MessageIDs) > 0 {
		calls = append(calls,
			jmap.Call("Email/query", map[string]any{"filter": map[string]any{"inMailbox": p.SnoozedID}}, "q"),
			jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": snoozedProps}, "m"))
	}
	r, _, err := s.run(ctx, a, calls...)
	if err != nil {
		return nil, err
	}
	var got, moved struct{ List []jmap.Email }
	if err := r.Get("e", &got); err != nil {
		return nil, err
	}
	if len(p.MessageIDs) > 0 {
		if err := r.Get("m", &moved); err != nil {
			return nil, err
		}
	}
	var here []jmap.Email
	seen := map[string]bool{}
	take := func(e jmap.Email) {
		if e.MailboxIDs[p.SnoozedID] && !seen[e.ID] {
			seen[e.ID] = true
			here = append(here, e)
		}
	}
	for _, e := range got.List {
		take(e)
	}
	for _, e := range moved.List {
		if slices.ContainsFunc(e.MessageID, func(id string) bool { return slices.Contains(p.MessageIDs, id) }) {
			take(e)
		}
	}
	return here, nil
}

// Remind sets "remind me if no reply" on a sent message. messageID is its
// Message-ID where the sender was told it (an IMAP mailbox: emailID is the
// draft's, and the message in Sent has another by now); "" otherwise.
func (s *Service) Remind(ctx context.Context, u User, account int64, emailID, messageID string, at time.Time, subject string) (string, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return "", err
	}
	if err := checkWhen(at); err != nil {
		return "", err
	}
	msgs := []string{messageID}
	if messageID == "" {
		if msgs, err = s.messageIDs(ctx, a, []string{emailID}); err != nil {
			return "", err
		}
	}
	key := jobKey(account, jobRemind, emailID)
	_, err = s.jobs.Enqueue(ctx, jobRemind, key, jobPayload{Account: account, EmailID: emailID, MessageIDs: msgs, Subject: subject}, at)
	return key, err
}

// remindProps are what remindDue needs of the sent message.
var remindProps = []string{"id", "threadId", "mailboxIds", "keywords", "blobId", "receivedAt", "subject", "messageId"}

// sentMessage finds a reminder's message: by its id, or in Sent by its
// Message-ID (an IMAP mailbox gave it a new id there, and by the old one
// alone no reminder ever fired). ok is false when it is gone.
func (s *Service) sentMessage(ctx context.Context, a MailAccount, p jobPayload, sentBox string) (e jmap.Email, ok bool, err error) {
	var got struct{ List []jmap.Email }
	r, _, err := s.run(ctx, a, jmap.Call("Email/get", map[string]any{"ids": []string{p.EmailID}, "properties": remindProps}, "e"))
	if err != nil {
		return e, false, err
	}
	if err := r.Get("e", &got); err != nil {
		return e, false, err
	}
	if len(got.List) == 0 && len(p.MessageIDs) > 0 && sentBox != "" {
		r, _, err := s.run(ctx, a,
			jmap.Call("Email/query", map[string]any{"filter": map[string]any{"inMailbox": sentBox, "header": []string{"Message-ID", p.MessageIDs[0]}}}, "q"),
			jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": remindProps}, "e"))
		if err != nil {
			return e, false, err
		}
		if err := r.Get("e", &got); err != nil {
			return e, false, err
		}
	}
	if len(got.List) == 0 {
		return e, false, nil
	}
	return got.List[0], true, nil
}

// SendLater submits a message waiting in Scheduled at its time, then
// sets its reminder if one was asked for.
func (s *Service) SendLater(ctx context.Context, u User, account int64, emailID, identityID string, at time.Time, remindAt *time.Time, subject string) (string, error) {
	if _, err := s.Account(ctx, u, account); err != nil {
		return "", err
	}
	if err := checkWhen(at); err != nil {
		return "", err
	}
	if remindAt != nil && !remindAt.After(at) {
		return "", fault.New(400, "bad_time", "The reminder must come after the sending")
	}
	key := jobKey(account, jobSend, emailID)
	_, err := s.jobs.Enqueue(ctx, jobSend, key, jobPayload{Account: account, EmailID: emailID, IdentityID: identityID, RemindAt: remindAt, Subject: subject}, at)
	return key, err
}

// ownKey checks that a job key belongs to the person's account.
func (s *Service) ownKey(ctx context.Context, u User, account int64, kind, key string) (string, error) {
	if _, err := s.Account(ctx, u, account); err != nil {
		return "", err
	}
	name := "mail." + kind
	if !strings.HasPrefix(key, jobPrefix(account)) || !strings.HasPrefix(key[len(jobPrefix(account)):], kind+":") {
		return "", fault.NotFound
	}
	return name, nil
}

// CancelTimed removes waiting work ("Cancel send", a reminder no longer
// wanted); false when it ran already.
func (s *Service) CancelTimed(ctx context.Context, u User, account int64, kind, key string) (bool, error) {
	name, err := s.ownKey(ctx, u, account, kind, key)
	if err != nil {
		return false, err
	}
	return s.jobs.Cancel(ctx, name, key)
}

// RunTimedNow makes waiting work due now ("Unsnooze").
func (s *Service) RunTimedNow(ctx context.Context, u User, account int64, kind, key string) (bool, error) {
	name, err := s.ownKey(ctx, u, account, kind, key)
	if err != nil {
		return false, err
	}
	return s.jobs.RunNow(ctx, name, key)
}

// forgetJobs removes an account's timed work (it was removed).
func (s *Service) forgetJobs(ctx context.Context, account int64) {
	list, err := s.jobs.WaitingByPrefix(ctx, jobPrefix(account), jobKinds...)
	if err != nil {
		s.log.WarnContext(ctx, "mail: jobs of a removed account not listed", "account", account, "err", err)
		return
	}
	for _, j := range list {
		if _, err := s.jobs.Cancel(ctx, j.Kind, j.Key); err != nil {
			s.log.WarnContext(ctx, "mail: job of a removed account not cancelled", "account", account, "err", err)
		}
	}
}

// RegisterJobs gives the scheduler the mail kinds.
func (s *Service) RegisterJobs() {
	handle := func(fn func(context.Context, MailAccount, jobPayload) error) jobs.Handler {
		return func(ctx context.Context, raw json.RawMessage) error {
			var p jobPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				return jobs.Permanent(err)
			}
			a, err := s.accountByID(ctx, p.Account)
			if errors.Is(err, ErrNoAccount) {
				return nil // the account went; so did its work
			}
			if err != nil {
				return err
			}
			return fn(ctx, a, p)
		}
	}
	s.jobs.Register(jobs.Kind{Name: jobSnooze, Handler: handle(s.wake), MaxAttempts: 12})
	s.jobs.Register(jobs.Kind{Name: jobRemind, Handler: handle(s.remindDue), MaxAttempts: 12})
	// Forget: an arrival's record is the calendar it changed.
	s.jobs.Register(jobs.Kind{Name: jobItip, Handler: handle(s.itipArrived), MaxAttempts: 5, Timeout: time.Minute, Forget: true})
	// One mailbox's Sent folder read at a time (senthistory.go). Forget:
	// its record is mail_sent_history.
	s.jobs.AddLane(jobs.Lane{Name: sentHistoryLane, Width: 1})
	s.jobs.Register(jobs.Kind{Name: jobSentHistory, Handler: handle(s.sentHistory), Lane: sentHistoryLane, MaxAttempts: 8, Timeout: 2 * time.Minute, Forget: true})
	// A rule's copies: a few retries for a mail server or store that is
	// briefly away; saveParts skips what an earlier try saved.
	s.jobs.Register(jobs.Kind{Name: jobSaveRule, Handler: handle(s.saveDue), MaxAttempts: 5, Timeout: 15 * time.Minute, OnFail: s.saveFailed})
	s.jobs.Register(jobs.Kind{Name: jobSend, Handler: handle(s.sendDue), MaxAttempts: jobs.MailAttempts,
		OnFail: func(ctx context.Context, raw json.RawMessage, err error) {
			var p jobPayload
			_ = json.Unmarshal(raw, &p)
			if a, aerr := s.accountByID(ctx, p.Account); aerr == nil {
				s.notify(ctx, a, "Not sent: "+subjectOr(p.Subject)+" ("+err.Error()+")", "")
			}
		}})
}

func subjectOr(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(no subject)"
	}
	return s
}

// notify puts a line under the person's bell; link opens a message.
func (s *Service) notify(ctx context.Context, a MailAccount, subject, emailID string) {
	link := "/mail"
	if emailID != "" {
		link = "/mail?open=" + a.Ref() + ":" + emailID
	}
	announce, err := s.notes.Notify(ctx, nil, a.userID, notifications.KindMail, subject, link)
	if err != nil {
		s.log.WarnContext(ctx, "mail: notification not stored", "err", err)
		return
	}
	announce()
}

// roleIDs maps roles to mailbox ids. Snoozed and Scheduled may be plain
// folders of those names on servers that do not know the roles (the web
// app makes them so, mail/mailboxes.ts), at the top or under the Inbox,
// where some servers keep every folder.
func roleIDs(list []jmap.Mailbox) map[string]string {
	out := map[string]string{}
	for _, m := range list {
		if m.Role != "" {
			out[m.Role] = m.ID
		}
	}
	for _, parent := range []string{"", out["inbox"]} {
		for _, m := range list {
			n := strings.ToLower(m.Name)
			if m.Role == "" && m.ParentID == parent && (n == "snoozed" || n == "scheduled") {
				if _, ok := out[n]; !ok {
					out[n] = m.ID
				}
			}
		}
	}
	return out
}

var mailboxProps = []string{"id", "name", "role", "parentId"}

// wake brings a snoozed conversation back. Messages moved out of Snoozed
// meanwhile stay where they are.
func (s *Service) wake(ctx context.Context, a MailAccount, p jobPayload) error {
	r, _, err := s.run(ctx, a, jmap.Call("Mailbox/get", map[string]any{"properties": mailboxProps}, "m"))
	if err != nil {
		return err
	}
	var boxes struct{ List []jmap.Mailbox }
	if err := r.Get("m", &boxes); err != nil {
		return err
	}
	inbox := roleIDs(boxes.List)["inbox"]
	here, err := s.snoozed(ctx, a, p)
	if err != nil {
		return err
	}
	if inbox == "" || len(here) == 0 {
		return nil
	}
	newest := here[0]
	for _, e := range here[1:] {
		if e.ReceivedAt > newest.ReceivedAt {
			newest = e
		}
	}
	update := map[string]any{}
	for _, e := range here {
		if e.ID != newest.ID {
			update[e.ID] = map[string]any{"mailboxIds/" + p.SnoozedID: nil, "mailboxIds/" + inbox: true, "keywords/" + kwSnoozed: nil}
		}
	}
	boxesNow := map[string]bool{inbox: true}
	for id, in := range newest.MailboxIDs {
		if in && id != p.SnoozedID {
			boxesNow[id] = true
		}
	}
	kws := map[string]bool{}
	for k, v := range newest.Keywords {
		if v && k != "$seen" && k != kwSnoozed {
			kws[k] = true
		}
	}
	id, err := s.bringToTop(ctx, a, newest, boxesNow, kws, update)
	if err != nil {
		return err
	}
	s.notify(ctx, a, "Back from snooze: "+subjectOr(newest.Subject), id)
	return nil
}

// remindDue checks for an answer and, without one, brings the sent
// message back. Any message in the conversation from someone else, newer
// than the sent one, counts as an answer.
func (s *Service) remindDue(ctx context.Context, a MailAccount, p jobPayload) error {
	r, _, err := s.run(ctx, a,
		jmap.Call("Mailbox/get", map[string]any{"properties": mailboxProps}, "m"),
		jmap.Call("Identity/get", map[string]any{"properties": []string{"email"}}, "i"))
	if err != nil {
		return err
	}
	var boxes struct{ List []jmap.Mailbox }
	var ids struct{ List []jmap.Identity }
	if err := r.Get("m", &boxes); err != nil {
		return err
	}
	_ = r.Get("i", &ids)
	roles := roleIDs(boxes.List)
	sent, ok, err := s.sentMessage(ctx, a, p, roles["sent"])
	if err != nil {
		return err
	}
	if !ok || roles["inbox"] == "" {
		return nil // the message is gone
	}
	if sched := roles["scheduled"]; sched != "" && sent.MailboxIDs[sched] {
		// Not sent yet (a send later moved): look again in a quarter hour.
		_, err := s.jobs.Enqueue(ctx, jobRemind, jobKey(a.ID, jobRemind, p.EmailID), p, time.Now().Add(15*time.Minute))
		return err
	}
	own := map[string]bool{strings.ToLower(a.Username): true}
	for _, i := range ids.List {
		own[strings.ToLower(i.Email)] = true
	}
	t, _, err := s.run(ctx, a,
		jmap.Call("Email/query", map[string]any{"filter": map[string]any{"inThread": sent.ThreadID}, "limit": 200}, "q"),
		jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": []string{"id", "from", "receivedAt"}}, "g"))
	if err != nil {
		return err
	}
	var thread struct{ List []jmap.Email }
	if err := t.Get("g", &thread); err != nil {
		return err
	}
	for _, e := range thread.List {
		if e.ID != sent.ID && len(e.From) > 0 && !own[strings.ToLower(e.From[0].Email)] && e.ReceivedAt > sent.ReceivedAt {
			return nil // answered
		}
	}
	boxesNow := map[string]bool{roles["inbox"]: true}
	for id, in := range sent.MailboxIDs {
		if in {
			boxesNow[id] = true
		}
	}
	kws := map[string]bool{kwRemind: true}
	for k, v := range sent.Keywords {
		if v && k != "$seen" && k != "$draft" {
			kws[k] = true
		}
	}
	id, err := s.bringToTop(ctx, a, sent, boxesNow, kws, nil)
	if err != nil {
		return err
	}
	s.notify(ctx, a, "No reply yet: "+subjectOr(sent.Subject), id)
	return nil
}

// sendDue submits a scheduled message: from Scheduled into Sent once the
// server accepted it. A message no longer in Scheduled (taken back to
// Drafts, deleted) is not sent; when the folder itself is gone (renamed in
// another mail program) the person is told.
func (s *Service) sendDue(ctx context.Context, a MailAccount, p jobPayload) error {
	r, _, err := s.run(ctx, a,
		jmap.Call("Mailbox/get", map[string]any{"properties": mailboxProps}, "m"),
		jmap.Call("Email/get", map[string]any{"ids": []string{p.EmailID}, "properties": []string{"id", "mailboxIds", "keywords", "messageId"}}, "e"))
	if err != nil {
		return err
	}
	var boxes struct{ List []jmap.Mailbox }
	var got struct{ List []jmap.Email }
	if err := r.Get("m", &boxes); err != nil {
		return err
	}
	if err := r.Get("e", &got); err != nil {
		return err
	}
	roles := roleIDs(boxes.List)
	if len(got.List) > 0 && roles["scheduled"] == "" && got.List[0].Keywords["$draft"] {
		return jobs.Permanent(errors.New("this mailbox has no Scheduled folder any more"))
	}
	if len(got.List) == 0 || !got.List[0].MailboxIDs[roles["scheduled"]] {
		return nil
	}
	if roles["sent"] == "" {
		return jobs.Permanent(errors.New("this mailbox has no Sent folder"))
	}
	patch := map[string]any{"mailboxIds/" + roles["scheduled"]: nil, "mailboxIds/" + roles["sent"]: true, "keywords/$draft": nil}
	sr, _, err := s.run(ctx, a, jmap.Call("EmailSubmission/set", map[string]any{
		"create":               map[string]any{"sub": map[string]any{"identityId": p.IdentityID, "emailId": p.EmailID}},
		"onSuccessUpdateEmail": map[string]any{"#sub": patch},
	}, "s"))
	if err != nil {
		return err
	}
	var res jmap.SetResult
	if err := sr.Get("s", &res); err != nil {
		return err
	}
	if err := res.Err(); err != nil {
		if lastingRefusal(res.NotCreated["sub"]) {
			return jobs.Permanent(err)
		}
		return err
	}
	if p.RemindAt != nil {
		if _, err := s.jobs.Enqueue(ctx, jobRemind, jobKey(a.ID, jobRemind, p.EmailID),
			jobPayload{Account: a.ID, EmailID: p.EmailID, MessageIDs: got.List[0].MessageID, Subject: p.Subject}, *p.RemindAt); err != nil {
			s.log.WarnContext(ctx, "mail: reminder after a scheduled send not set", "err", err)
		}
	}
	return nil
}

// lastingRefusal says whether the mail server will refuse this message the
// same way however often it is tried (RFC 8621 7.5: what is wrong is the
// message, its recipients or its sender): the person is told now, not
// after a day of tries. A limit (overQuota, rateLimit) and forbiddenToSend,
// which an SMTP server's "later" also comes as (imapjmap), may pass.
func lastingRefusal(e jmap.SetError) bool {
	switch e.Type {
	case "invalidEmail", "invalidProperties", "invalidRecipients", "noRecipients", "tooManyRecipients", "tooLarge",
		"forbiddenMailFrom", "forbiddenFrom":
		return true
	}
	return false
}

// bringToTop replaces e with a copy received now in the given folders
// with the given keywords; update moves other messages in the same step.
// It returns the id the message now has. A server that will not import
// gets the message moved in place instead (back, though not on top).
func (s *Service) bringToTop(ctx context.Context, a MailAccount, e jmap.Email, boxes, keywords map[string]bool, update map[string]any) (string, error) {
	now := jmapTime(time.Now())
	r, _, err := s.run(ctx, a, jmap.Call("Email/import", map[string]any{"emails": map[string]any{
		"n": map[string]any{"blobId": e.BlobID, "mailboxIds": boxes, "keywords": keywords, "receivedAt": now}}}, "i"))
	if err != nil {
		return "", err
	}
	var imp jmap.SetResult
	_ = r.Get("i", &imp)
	args := map[string]any{}
	if id := imp.CreatedID("n"); id != "" {
		// The copy exists: the old one goes, by its exact id only.
		args["destroy"] = []string{e.ID}
		if len(update) > 0 {
			args["update"] = update
		}
		if _, _, err := s.run(ctx, a, jmap.Call("Email/set", args, "s")); err != nil {
			return "", err
		}
		return id, nil
	}
	if update == nil {
		update = map[string]any{}
	}
	update[e.ID] = map[string]any{"mailboxIds": boxes, "keywords": keywords}
	args["update"] = update
	r, _, err = s.run(ctx, a, jmap.Call("Email/set", args, "s"))
	if err != nil {
		return "", err
	}
	var res jmap.SetResult
	if err := r.Get("s", &res); err != nil {
		return "", err
	}
	return e.ID, res.Err()
}
