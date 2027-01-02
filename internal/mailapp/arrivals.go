package mailapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/kv"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// What arriving and sent mail does by itself (docs/mail-integration.md,
// sections 3 and 4), read from the watcher's check of each mailbox
// (watch.go), so it happens with every tab closed and whatever program
// sent or received the mail:
//
//   - An invitation, cancellation or answer that arrives in the Inbox of
//     a Hearth Mail mailbox (tagged $itip by the mail server, which tags
//     no mail it files as spam) is acted on in a job (itipArrived): a new
//     invitation goes into the default calendar unanswered, as Google's
//     "Add invitations to my calendar" does (the person's setting: from
//     people they know, the default; always; never), a newer version of
//     one already there updates it (their answer kept unless the time
//     moved), a cancellation marks it cancelled, and a guest's answer to
//     the person's own event is recorded on it (sched.TakeMailedReply).
//     Nothing is ever mailed from here: the person answers from the
//     event or the mail's card, and scheduling sends that.
//   - Mail failing DMARC is never acted on. The verdict is the receiving
//     server's: the first Authentication-Results header, the one it put
//     on top (a sender can add their own below it, never above).
//   - The recipients of mail that reaches Sent are kept as Other contacts
//     (others.go), and an answer arriving from one of them moves them up.
//
// The check only queues and records; the watcher's loop never waits on a
// calendar or on the mail server for this.

// kwItip is the keyword Hearth Mail puts on delivered iTIP mail.
const kwItip = "$itip"

// sentSeenTTL keeps the mark that a sent message was counted a little
// longer than sentWindow, after which it is too old to count anyway.
const sentSeenTTL = sentWindow + 24*time.Hour

// noteArrivals is the check's part for this file: arrived invitations to
// a job, sent mail's recipients to Other contacts, answers to the top.
func (s *Service) noteArrivals(ctx context.Context, a MailAccount, roles map[string]string, created, updated []jmap.Email, own map[string]bool) {
	var senders []string
	var sent []jmap.Email
	for _, e := range created {
		switch {
		case inRole(e, roles, "sent"):
			sent = append(sent, e)
		case inRole(e, roles, "inbox") && !e.Keywords["$draft"] && len(e.From) > 0:
			from := pim.FoldAddress(e.From[0].Email)
			if own[from] {
				continue
			}
			senders = append(senders, from)
			if e.Keywords[kwItip] {
				key := jobKey(a.ID, jobItip, e.ID)
				if _, err := s.jobs.Enqueue(ctx, jobItip, key, jobPayload{Account: a.ID, EmailID: e.ID}, time.Now()); err != nil {
					s.log.WarnContext(ctx, "mail: invitation not queued", "account", a.ID, "err", err)
				}
			}
		}
	}
	for _, e := range updated {
		if inRole(e, roles, "sent") {
			sent = append(sent, e)
		}
	}
	for _, e := range sent {
		s.noteSent(ctx, a, e)
	}
	s.touchOthers(ctx, a.userID, senders)
}

// inRole says whether a message is in the mailbox with this role.
func inRole(e jmap.Email, roles map[string]string, role string) bool {
	for id, in := range e.MailboxIDs {
		if in && roles[id] == role {
			return true
		}
	}
	return false
}

// noteSent keeps a sent message's recipients, once per message and only
// while it is new (sentWindow): the same message is seen again when it is
// created in Drafts and moved to Sent, or flagged later.
func (s *Service) noteSent(ctx context.Context, a MailAccount, e jmap.Email) {
	if at, err := time.Parse(time.RFC3339, e.ReceivedAt); err != nil || time.Since(at) > sentWindow {
		return
	}
	recs := sentRecipients(e)
	if len(recs) == 0 {
		return
	}
	// SET NX: only the first sight counts (Valkey answers nil after).
	err := s.kv.Do(ctx, s.kv.B().Set().Key(sentSeenKey(a.ID, e.ID)).Value("1").Nx().Px(sentSeenTTL).Build()).Error()
	if valkey.IsValkeyNil(err) {
		return
	}
	if err != nil {
		s.log.DebugContext(ctx, "mail: sent mark not set", "account", a.ID, "err", err)
		return
	}
	if err := s.RecordSent(ctx, a.userID, recs); err != nil {
		s.log.WarnContext(ctx, "mail: other contacts not recorded", "account", a.ID, "err", err)
	}
}

// sentSeenKey marks a sent message as counted.
func sentSeenKey(account int64, emailID string) string {
	return fmt.Sprintf("%smail:sent:%d:%s", kv.Prefix, account, emailID)
}

// Scheduling is Hearth Calendar's scheduling (internal/pim/sched): it
// records the answers that arrive by mail.
type Scheduling interface {
	TakeMailedReply(ctx context.Context, org pim.User, msg *ical.Calendar, sender string) (bool, error)
}

// UseScheduling hands answers that arrive by mail to Calendar's
// scheduling. Set once at start-up; without it answers are only applied
// from the mail's card.
func (s *Service) UseScheduling(x Scheduling) { s.sched = x }

// Settings for invitations that arrive (Prefs.Invitations).
const (
	InvitationsKnown  = "known"
	InvitationsAlways = "always"
	InvitationsNever  = "never"
)

// SetInvitations sets which arriving invitations go into Calendar.
func (s *Service) SetInvitations(ctx context.Context, u User, which string) error {
	switch which {
	case InvitationsKnown, InvitationsAlways, InvitationsNever:
	default:
		return fault.New(400, "bad_invitations", "Choose known, always or never")
	}
	return store.New(s.pool).SetMailInvitations(ctx, store.SetMailInvitationsParams{UserID: u.ID, Invitations: which})
}

// arrivedMail is what itipArrived reads of a message: where it is, who
// sent it, the receiving server's verdicts and the calendar part.
type arrivedMail struct {
	jmap.Email
	Auth []string `json:"header:Authentication-Results:asText:all"`
}

// cancelAgain is when a cancellation that found no event looks once more.
const cancelAgain = 5 * time.Minute

// maxCalendarPart bounds the calendar part read (an invitation is a few
// kilobytes; a big series with time zones some tens).
const maxCalendarPart = 1 << 20

// itipArrived acts on one message tagged $itip (see the note at the top).
func (s *Service) itipArrived(ctx context.Context, a MailAccount, p jobPayload) error {
	var m arrivedMail
	var data []byte
	var boxes struct{ List []jmap.Mailbox }
	err := s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct := sess.MailAccount()
		r, err := jmap.Run(ctx, c, jmap.Using,
			jmap.Call("Mailbox/get", map[string]any{"accountId": acct, "properties": []string{"id", "role"}}, "m"),
			jmap.Call("Email/get", map[string]any{"accountId": acct, "ids": []string{p.EmailID},
				"properties":     []string{"id", "mailboxIds", "keywords", "from", "attachments", "header:Authentication-Results:asText:all"},
				"bodyProperties": []string{"blobId", "type", "size"}}, "e"))
		if err != nil {
			return err
		}
		if err := r.Get("m", &boxes); err != nil {
			return err
		}
		var got struct{ List []arrivedMail }
		if err := r.Get("e", &got); err != nil {
			return err
		}
		if len(got.List) == 0 {
			return nil // gone already
		}
		m = got.List[0]
		blob := calendarPart(m.Attachments)
		if blob == "" {
			return nil
		}
		rc, _, err := c.Download(ctx, acct, blob)
		if err != nil {
			return err
		}
		defer rc.Close()
		data, err = io.ReadAll(io.LimitReader(rc, maxCalendarPart))
		return err
	})
	if err != nil || data == nil {
		return err
	}
	roles := roleIDs(boxes.List)
	inInbox := false
	for id, in := range m.MailboxIDs {
		if in && id == roles["inbox"] {
			inInbox = true
		}
	}
	// Moved to Junk or Trash before this ran, or failing DMARC: never.
	if !inInbox || dmarcFailed(m.Auth) || len(m.From) == 0 {
		return nil
	}
	cal, err := pim.ParseICS(data)
	if err != nil {
		return nil // nothing to act on; the card says it cannot be read
	}
	owner, err := s.pim.UserByID(ctx, a.userID)
	if err != nil {
		return err
	}
	sender := pim.FoldAddress(m.From[0].Email)
	switch method(cal) {
	case "REQUEST":
		return s.landInvitation(ctx, owner, a, cal, sender)
	case "CANCEL":
		held, err := s.landCancel(ctx, owner, cal, sender)
		if err != nil || held || p.Again {
			return err
		}
		// The invitation may have come with it, its own job still to run.
		p.Again = true
		_, err = s.jobs.Enqueue(ctx, jobItip, jobKey(a.ID, jobItip, p.EmailID), p, time.Now().Add(cancelAgain))
		return err
	case "REPLY":
		if s.sched == nil {
			return nil
		}
		_, err := s.sched.TakeMailedReply(ctx, owner, cal, sender)
		return err
	}
	return nil // COUNTER and the rest: the card shows them
}

// calendarPart is the blob of a message's iTIP part: the first
// text/calendar part (RFC 6047 2.4), else an application/ics file.
func calendarPart(parts []jmap.BodyPart) string {
	for _, want := range []string{"text/calendar", "application/ics"} {
		for _, p := range parts {
			if strings.EqualFold(strings.TrimSpace(strings.Split(p.Type, ";")[0]), want) && p.BlobID != "" && p.Size <= maxCalendarPart {
				return p.BlobID
			}
		}
	}
	return ""
}

// dmarcRe finds the DMARC result in an Authentication-Results header.
var dmarcRe = regexp.MustCompile(`(?i)(?:^|[;\s])dmarc\s*=\s*([a-z]+)`)

// dmarcFailed reads the receiving server's verdict: the first
// Authentication-Results header (RFC 8601: each server adds its own on
// top; JMAP's :all lists them in order), never one further down, which
// a sender could have written.
func dmarcFailed(results []string) bool {
	if len(results) == 0 {
		return false
	}
	m := dmarcRe.FindStringSubmatch(results[0])
	return m != nil && strings.EqualFold(m[1], "fail")
}

// mineIn is the attendee address of the invitation that is the person's:
// their account's, their own mailbox's or the mailbox it reached; empty
// when it reached them some other way (a list, a forward), which the
// card handles and the calendar is not changed for.
func mineIn(cal *ical.Calendar, owner pim.User, a MailAccount) string {
	for _, e := range vevents(cal) {
		for i := range e.Props[ical.PropAttendee] {
			who := address(&e.Props[ical.PropAttendee][i])
			if owner.Is(who) || who == pim.FoldAddress(a.Username) {
				return who
			}
		}
	}
	return ""
}

// landInvitation puts an arrived REQUEST in Calendar: a newer version of
// an event already there replaces it (their answer and reminders kept
// unless the time moved), a new one goes into the default calendar
// unanswered when the person's setting lets it.
func (s *Service) landInvitation(ctx context.Context, owner pim.User, a MailAccount, cal *ical.Calendar, sender string) error {
	org := ""
	if o := master(cal); o != nil {
		org = address(o.Props.Get(ical.PropOrganizer))
	} else if ev := vevents(cal); len(ev) > 0 {
		org = address(ev[0].Props.Get(ical.PropOrganizer))
	}
	me := mineIn(cal, owner, a)
	if org == "" || owner.Is(org) || me == "" {
		return nil // their own event, or not addressed to them
	}
	uid := summarize(cal, nil).UID
	if uid == "" {
		return nil
	}
	copies, err := s.pim.CopiesOf(ctx, owner.ID, uid)
	if err != nil {
		return err
	}
	if len(copies) > 0 {
		cp := copies[0]
		old, err := pim.ParseICS([]byte(cp.Data))
		if err != nil || !newer(cal, old) || !fromOrganizer(cal, old, sender) {
			return nil // what arrived is what the calendar holds, or older
		}
		next, ok := mergeRequest(cal, old)
		if !ok {
			return nil
		}
		keepAnswer(next, old, me)
		keepOwnAlarms(next, old)
		coll, err := s.pim.Collection(ctx, owner, cp.CollectionID)
		if err != nil {
			return err
		}
		return s.putDelivered(ctx, owner, coll, cp.URI, cp.ETag, next)
	}
	if summarize(cal, nil).Status == "CANCELLED" {
		return nil
	}
	u := User{ID: owner.ID, Username: owner.Username, Email: owner.Email, Name: owner.DisplayName, Guest: owner.Guest}
	prefs, err := s.Prefs(ctx, u)
	if err != nil {
		return err
	}
	switch prefs.Invitations {
	case InvitationsNever:
		return nil
	case InvitationsKnown:
		known, err := s.KnownAddresses(ctx, u, []string{sender})
		if err != nil || len(known) == 0 {
			return err // waits on the card until they answer
		}
	}
	coll, err := s.pim.DefaultCalendar(ctx, owner)
	if err != nil {
		return err
	}
	return s.putDelivered(ctx, owner, coll, safeURI(uid+".ics"), "", stored(cal))
}

// landCancel marks an arrived cancellation on the event in Calendar: the
// whole event cancelled (kept, struck through, until the person removes
// it, as Google does), or the occurrences cancelled taken out of the
// series. Nothing happens when the calendar holds a newer version. held
// is false when the calendar does not have the event.
func (s *Service) landCancel(ctx context.Context, owner pim.User, cal *ical.Calendar, sender string) (held bool, err error) {
	uid := summarize(cal, nil).UID
	if uid == "" {
		return true, nil
	}
	copies, err := s.pim.CopiesOf(ctx, owner.ID, uid)
	if err != nil || len(copies) == 0 {
		return false, err
	}
	for _, cp := range copies {
		old, err := pim.ParseICS([]byte(cp.Data))
		if err != nil || outdated(cal, old) || !fromOrganizer(cal, old, sender) {
			continue
		}
		if r := address(firstOrganizer(old)); r != "" && owner.Is(r) {
			continue // their own event: a cancellation by mail is no one's to make
		}
		var next *ical.Calendar
		if master(cal) != nil {
			if summarize(old, nil).Status == "CANCELLED" {
				continue
			}
			next = stored(old)
			for _, e := range vevents(next) {
				e.Props.SetText(ical.PropStatus, "CANCELLED")
			}
		} else if next = applyCancel(cal, old); next == nil {
			continue
		}
		coll, err := s.pim.Collection(ctx, owner, cp.CollectionID)
		if err != nil {
			return true, err
		}
		if err := s.putDelivered(ctx, owner, coll, cp.URI, cp.ETag, next); err != nil {
			return true, err
		}
	}
	return true, nil
}

// fromOrganizer says whether an arrived message may change the copy the
// calendar holds: it names the copy's own organizer, and it was not sent
// by another guest. Everyone invited knows the event's UID; without this
// any of them could move or cancel the meeting in the others' calendars,
// or replace the person's own event under it, by mail (sched's
// deliverLocal holds messages between people here to the same). A sender
// who is neither is taken: calendar services mail for the organizer from
// addresses of their own.
func fromOrganizer(incoming, held *ical.Calendar, sender string) bool {
	org := pim.FoldAddress(address(firstOrganizer(held)))
	if org == "" || pim.FoldAddress(address(firstOrganizer(incoming))) != org {
		return false
	}
	if sender == org {
		return true
	}
	for _, e := range vevents(held) {
		for i := range e.Props[ical.PropAttendee] {
			if pim.FoldAddress(address(&e.Props[ical.PropAttendee][i])) == sender {
				return false
			}
		}
	}
	return true
}

// putDelivered stores a copy as delivered scheduling: Hearth does not
// schedule again for it (no REPLY, no REQUEST), only reminders follow.
// A copy changed meanwhile (the person answered) is left as they made it.
func (s *Service) putDelivered(ctx context.Context, owner pim.User, coll pim.Collection, uri, etag string, cal *ical.Calendar) error {
	data, err := pim.EncodeICS(cal)
	if err != nil {
		return err
	}
	put := pim.Put{Origin: sched.OriginDelivered, IfMatch: etag, IfNoneMatch: etag == ""}
	_, _, err = s.pim.PutObject(ctx, owner, coll, uri, data, put)
	if errors.Is(err, pim.ErrPrecondition) {
		return nil
	}
	return err
}

func firstOrganizer(cal *ical.Calendar) *ical.Prop {
	for _, e := range vevents(cal) {
		if p := e.Props.Get(ical.PropOrganizer); p != nil {
			return p
		}
	}
	return nil
}

// newer says whether an arrived message carries a version the copy does
// not hold yet: a component it lacks, or one with a higher SEQUENCE, or
// the same SEQUENCE and a later DTSTAMP (RFC 5546 2.1.5).
func newer(incoming, existing *ical.Calendar) bool {
	have := map[string]*ical.Component{}
	for _, e := range vevents(existing) {
		have[instanceKey(existing, e)] = e
	}
	for _, e := range vevents(incoming) {
		o, ok := have[instanceKey(incoming, e)]
		if !ok || seq(e) > seq(o) {
			return true
		}
		if seq(e) == seq(o) && stamp(e).After(stamp(o)) {
			return true
		}
	}
	return false
}

// stamp is a component's DTSTAMP (zero when missing or unreadable).
func stamp(c *ical.Component) time.Time {
	p := c.Props.Get(ical.PropDateTimeStamp)
	if p == nil {
		return time.Time{}
	}
	t, err := p.DateTime(time.UTC)
	if err != nil {
		return time.Time{}
	}
	return t
}

// timing is what makes an answer stale when it changes: the times and
// the repetition.
func timing(c *ical.Component) string {
	var b strings.Builder
	for _, n := range []string{ical.PropDateTimeStart, ical.PropDateTimeEnd, ical.PropDuration, ical.PropRecurrenceRule, ical.PropRecurrenceDates} {
		if p := c.Props.Get(n); p != nil {
			b.WriteString(n + "=" + p.Params.Get(ical.PropTimezoneID) + ":" + p.Value + ";")
		}
	}
	return b.String()
}

// keepAnswer carries the person's answer from their copy into the new
// version, for each occurrence whose time did not change (RFC 5546
// 3.2.2: a change of time asks again).
func keepAnswer(next, old *ical.Calendar, me string) {
	was := map[string]*ical.Component{}
	for _, e := range vevents(old) {
		was[instanceKey(old, e)] = e
	}
	for _, e := range vevents(next) {
		o := was[instanceKey(next, e)]
		if o == nil || timing(o) != timing(e) {
			continue
		}
		answer := ""
		for i := range o.Props[ical.PropAttendee] {
			if address(&o.Props[ical.PropAttendee][i]) == me {
				answer = o.Props[ical.PropAttendee][i].Params.Get(ical.ParamParticipationStatus)
			}
		}
		if answer == "" {
			continue
		}
		for i := range e.Props[ical.PropAttendee] {
			p := &e.Props[ical.PropAttendee][i]
			if address(p) == me {
				p.Params.Set(ical.ParamParticipationStatus, answer)
				p.Params.Del(ical.ParamRSVP)
			}
		}
	}
}

// keepOwnAlarms carries the person's reminders from their copy to the
// new version (an invitation's own alarms are the organizer's idea).
func keepOwnAlarms(next, old *ical.Calendar) {
	alarms := map[string][]*ical.Component{}
	for _, e := range vevents(old) {
		for _, ch := range e.Children {
			if ch.Name == ical.CompAlarm {
				alarms[instanceKey(old, e)] = append(alarms[instanceKey(old, e)], ch)
			}
		}
	}
	for _, e := range vevents(next) {
		if own := alarms[instanceKey(next, e)]; len(own) > 0 {
			kept := e.Children[:0]
			for _, ch := range e.Children {
				if ch.Name != ical.CompAlarm {
					kept = append(kept, ch)
				}
			}
			e.Children = append(kept, own...)
		}
	}
}
