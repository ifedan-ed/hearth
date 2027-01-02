package sched

// Implicit scheduling (RFC 6638 3.2): the server, not the client, tells
// attendees when an organizer saves an event, and tells the organizer
// when an attendee answers. People with an account here get the message
// in their schedule inbox and the event in their calendar; everyone else
// gets mail.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/pim"
)

// ErrAttendeeChange refuses an attendee changing an invitation beyond
// their own answer and personal settings (RFC 6638 3.2.2.1,
// allowed-attendee-scheduling-object-change).
var ErrAttendeeChange = fault.New(403, "attendee_change", "Only the organizer can change this event; you can change your answer")

// role is how a calendar's owner stands to an event.
type role int

const (
	roleNone role = iota
	roleOrganizer
	roleAttendee
)

// roleOf works out the owner's role in a calendar object.
func roleOf(owner pim.User, cal *ical.Calendar) (role, string) {
	org, _ := organizerOf(cal)
	if org == "" {
		return roleNone, ""
	}
	if isMe(owner, org) {
		return roleOrganizer, org
	}
	for a := range everyAttendee(cal) {
		if isMe(owner, a) {
			return roleAttendee, a
		}
	}
	return roleNone, org
}

// hasGuests says whether anyone but the organizer is invited.
func hasGuests(cal *ical.Calendar, org string) bool {
	for a := range everyAttendee(cal) {
		if a != org {
			return true
		}
	}
	return false
}

// BeforeStore is the pim Guard. On an organizer's event it fills in what
// scheduling needs (ORGANIZER when missing, SEQUENCE when the event
// changed, DTSTAMP, SCHEDULE-STATUS per attendee); on an attendee's copy
// it refuses changes that are not theirs to make. A migrated copy or an
// imported file is stored untouched (pim.Silent).
func (s *Service) BeforeStore(ctx context.Context, actor pim.User, coll pim.Collection, old *pim.Object, data []byte, origin string) ([]byte, error) {
	if origin == originScheduling || origin == originSubscription || origin == "move" || pim.Silent(origin) ||
		coll.Kind != pim.KindCalendar {
		return data, nil
	}
	owner, err := s.pim.UserByID(ctx, coll.OwnerID)
	if err != nil || owner.OrganizerAddress() == "" {
		return data, nil // nobody to schedule as: stored as it is
	}
	cal, err := pim.ParseICS(data)
	if err != nil {
		return data, nil // pim refuses it with the right message
	}
	if _, p := organizerOf(cal); p == nil {
		if len(everyAttendee(cal)) == 0 {
			return data, nil
		}
		// Attendees and no organizer: the owner organizes (RFC 5545 needs
		// one), as their own mailbox when they have one.
		for _, c := range items(cal) {
			o := ical.NewProp(ical.PropOrganizer)
			o.Value = "mailto:" + owner.OrganizerAddress()
			if owner.DisplayName != "" {
				o.Params.Set(ical.ParamCommonName, pim.CommonName(owner.DisplayName))
			}
			c.Props.Set(o)
		}
	}
	var oldCal *ical.Calendar
	if old != nil {
		oldCal, _ = pim.ParseICS([]byte(old.Data))
	}
	r, me := roleOf(owner, cal)
	switch r {
	case roleOrganizer:
		if !hasGuests(cal, me) {
			return data, nil
		}
		if _, p := organizerOf(cal); p != nil && !serverSchedules(p) {
			return data, nil
		}
		changed := oldCal == nil || fingerprint(oldCal, false) != fingerprint(cal, false)
		for _, c := range items(cal) {
			if changed && oldCal != nil {
				// The event changed for its attendees: a higher SEQUENCE
				// makes their calendars take the new version.
				prev := 0
				for _, oc := range items(oldCal) {
					if ridKey(oc) == ridKey(c) {
						prev = sequence(oc)
					}
				}
				if sequence(c) <= prev {
					setSequence(c, prev+1)
				}
			}
			setStamp(c, s.now())
			for i := range c.Props[ical.PropAttendee] {
				p := &c.Props[ical.PropAttendee][i]
				a := addr(p.Value)
				if a == me || !serverSchedules(p) {
					continue
				}
				p.Params.Set("SCHEDULE-STATUS", s.deliveryStatus(ctx, owner, a))
			}
		}
		return pim.EncodeICS(cal)
	case roleAttendee:
		if oldCal == nil {
			return data, nil // a copy the attendee files themselves
		}
		if _, p := organizerOf(oldCal); p != nil && !serverSchedules(p) {
			return data, nil
		}
		if !attendeeMayStore(oldCal, cal, me) {
			return nil, ErrAttendeeChange
		}
		return data, nil
	}
	return data, nil
}

// deliveryStatus is the SCHEDULE-STATUS an attendee of from's event
// will get (RFC 6638 3.2.9): 1.2 delivered here, 1.1 sent by mail (from
// their own mailbox or Hearth's mailer, canMail), 5.1 not deliverable.
func (s *Service) deliveryStatus(ctx context.Context, from pim.User, who string) string {
	if strings.Contains(who, "@") {
		if _, ok, err := s.pim.LocalUser(ctx, who); err == nil && ok {
			return "1.2"
		}
		if s.canMail(from) {
			return "1.1"
		}
	}
	return "5.1"
}

// How an invitation reaches someone (Reach), as deliveryStatus decides
// it when the event is saved.
const (
	// ReachHere: they have an account here; the invitation goes into
	// their calendar and schedule inbox, with a notification.
	ReachHere = "here"
	// ReachMail: an invitation by mail, with the event attached to
	// answer from any calendar.
	ReachMail = "mail"
	// ReachNone: neither (no account here, and mail is off or the
	// address is not one).
	ReachNone = "none"
)

// Reach says how scheduling would tell who (an address) of an event
// owner saves now, so a confirmation can say exactly that before anything
// is sent (the Copilot's invitation card). It is the same check
// deliveryStatus makes for SCHEDULE-STATUS.
func (s *Service) Reach(ctx context.Context, owner pim.User, who string) string {
	switch s.deliveryStatus(ctx, s.pim.Addressed(ctx, owner), who) {
	case "1.2":
		return ReachHere
	case "1.1":
		return ReachMail
	}
	return ReachNone
}

// attendeeMayStore says whether an attendee's new copy differs from the
// old one only in what is theirs: their own answer, alarms, personal
// properties, and occurrences they added to answer one of a series.
func attendeeMayStore(old, cur *ical.Calendar, me string) bool {
	strip := func(cal *ical.Calendar) *ical.Calendar {
		c := clone(cal)
		var kept []*ical.Component
		oldKeys := map[string]bool{}
		for _, oc := range items(old) {
			oldKeys[ridKey(oc)] = true
		}
		for _, ch := range c.Children {
			if (ch.Name == ical.CompEvent || ch.Name == ical.CompToDo) && !oldKeys[ridKey(ch)] {
				continue // an occurrence the attendee added for their answer
			}
			if ch.Name == ical.CompEvent || ch.Name == ical.CompToDo {
				stripAlarms(ch)
				// Their own answer is theirs; drop it on both sides.
				setAnswer(ch, me, PartNeedsAction)
				// Declining one occurrence may add an EXDATE.
				ch.Props.Del(ical.PropExceptionDates)
			}
			kept = append(kept, ch)
		}
		c.Children = kept
		return c
	}
	return fingerprint(strip(old), true) == fingerprint(strip(cur), true)
}

// schedule acts on a change: an organizer's event tells attendees, an
// attendee's copy tells the organizer.
func (s *Service) schedule(ctx context.Context, c pim.Change) error {
	owner, err := s.pim.UserByID(ctx, c.Collection.OwnerID)
	if err != nil || owner.OrganizerAddress() == "" {
		return err
	}
	var oldCal, newCal *ical.Calendar
	if c.Old != nil {
		if oldCal, err = pim.ParseICS([]byte(c.Old.Data)); err != nil {
			oldCal = nil
		}
	}
	if c.New != nil {
		if newCal, err = pim.ParseICS([]byte(c.New.Data)); err != nil {
			return err
		}
	}
	ref := newCal
	if ref == nil {
		ref = oldCal
	}
	if ref == nil {
		return nil
	}
	r, me := roleOf(owner, ref)
	if _, p := organizerOf(ref); p != nil && !serverSchedules(p) {
		return nil
	}
	switch r {
	case roleOrganizer:
		return s.organizerChanged(ctx, owner, me, oldCal, newCal)
	case roleAttendee:
		if c.NoScheduleReply {
			return nil
		}
		if c.MailProgram && (c.Old == nil) != (c.New == nil) {
			// A mail program's account (Hearth Mail's bridge) has no move
			// for events: a move between calendars is a write into one and
			// a delete from the other, in either order. Neither half may
			// mail the organizer when the person's answer did not change.
			return s.phoneCopyChanged(ctx, c, owner, me, uidOf(ref), oldCal, newCal)
		}
		// An answer that arrives with a new copy is sent on only for a
		// mail program's account (Hearth Mail's ActiveSync filing an
		// invitation its phone answered from the mail), and only while
		// the meeting is still to come and stands. Any other client that
		// creates answered copies is copying a calendar in (a first sync
		// from a device's own calendar, a move between servers without
		// the import mark): the organizers are not mailed about answers
		// given long ago, exactly as before this path existed. (A mail
		// program's new copy is phoneCopyChanged's.)
		return s.attendeeChanged(ctx, owner, me, oldCal, newCal, false)
	}
	return nil
}

// declineDelay is how long a mail program's delete of an attendee's last
// copy waits before its decline is sent: the time a phone takes to write
// the event into the calendar it moved it to (one Sync, seconds). A copy
// written in that time cancels the decline (phoneCopyChanged).
const declineDelay = 2 * time.Minute

// deferredDecline is a waiting decline (kindDecline): the deleted copy.
type deferredDecline struct {
	Owner int64  `json:"owner"`
	Me    string `json:"me"`
	UID   string `json:"uid"`
	Data  string `json:"data"`
}

func declineKey(owner int64, uid string) string {
	return "decline:" + strconv.FormatInt(owner, 10) + ":" + uid
}

// phoneCopyChanged is scheduling for a mail program's write of a new
// attendee's copy or delete of one (the rules: docs/decisions.md, "What
// a mail program's account gets from CalDAV").
//   - A new copy while the person holds another copy of the event (the
//     one last written, when there are several; or one deleted moments
//     ago, a decline still waiting) is that copy again: what goes to the organizer is only what changed between the
//     two, so a move says nothing and a held copy never answered
//     (NEEDS-ACTION) filed again as ACCEPTED sends that one answer.
//   - A new copy with no other is an invitation the phone answered from
//     the mail: its answer goes once, for a meeting still to come.
//   - A delete while another copy stays says nothing. A delete of the
//     last copy declines after declineDelay, unless a copy is written in
//     between (a move done as delete first).
func (s *Service) phoneCopyChanged(ctx context.Context, c pim.Change, owner pim.User, me, uid string, oldCal, newCal *ical.Calendar) error {
	copies, err := s.copiesBut(ctx, owner.ID, uid, c.New)
	if err != nil {
		return err
	}
	if c.New == nil {
		if len(copies) > 0 || oldCal == nil || cancelled(oldCal) || uid == "" {
			return nil
		}
		_, err := s.jobs.Enqueue(ctx, kindDecline, declineKey(owner.ID, uid),
			deferredDecline{Owner: owner.ID, Me: me, UID: uid, Data: c.Old.Data}, s.now().Add(declineDelay))
		return err
	}
	var before *ical.Calendar
	if len(copies) > 0 {
		// The copy last written holds the person's latest answer (a
		// third copy filed while two are held compares with the newer).
		latest := copies[0]
		for _, o := range copies[1:] {
			if o.Modified.After(latest.Modified) || (o.Modified.Equal(latest.Modified) && o.ID > latest.ID) {
				latest = o
			}
		}
		if before, err = pim.ParseICS([]byte(latest.Data)); err != nil {
			// A held copy that cannot be read is still a copy the person
			// holds: their answer was given with it. Sending the new
			// copy's answer as if it were the first would repeat it; say
			// nothing, and leave a line for the copy to be looked at.
			s.log.WarnContext(ctx, "scheduling: a held copy cannot be read; the new copy's answer is not sent", "object", latest.ID, "err", err)
			return nil
		}
	} else if before, err = s.takeDecline(ctx, owner.ID, uid); err != nil {
		return err
	}
	if before != nil {
		return s.attendeeChanged(ctx, owner, me, before, newCal, false)
	}
	upcoming := c.New.End == nil || c.New.End.After(s.now())
	return s.attendeeChanged(ctx, owner, me, nil, newCal, upcoming && !cancelled(newCal))
}

// copiesBut are the person's copies of the event uid other than written.
func (s *Service) copiesBut(ctx context.Context, ownerID int64, uid string, written *pim.Object) ([]pim.Object, error) {
	if uid == "" {
		return nil, nil
	}
	copies, err := s.pim.CopiesOf(ctx, ownerID, uid)
	if err != nil {
		return nil, err
	}
	out := copies[:0]
	for _, o := range copies {
		if written == nil || o.ID != written.ID {
			out = append(out, o)
		}
	}
	return out, nil
}

// takeDecline takes back the decline waiting for the event uid and
// answers the copy whose delete queued it (nil when none waits: none was
// queued, or it ran or is running already, and the decline went).
func (s *Service) takeDecline(ctx context.Context, ownerID int64, uid string) (*ical.Calendar, error) {
	payload, ok, err := s.jobs.TakeWaiting(ctx, kindDecline, declineKey(ownerID, uid))
	if err != nil || !ok {
		return nil, err
	}
	var d deferredDecline
	if err := json.Unmarshal(payload, &d); err != nil {
		return nil, err
	}
	return pim.ParseICS([]byte(d.Data))
}

// sendDecline is kindDecline: the decline of a copy a mail program
// deleted, unless the person holds the event again.
func (s *Service) sendDecline(ctx context.Context, payload json.RawMessage) error {
	var d deferredDecline
	if err := json.Unmarshal(payload, &d); err != nil {
		return jobs.Permanent(err)
	}
	if copies, err := s.pim.CopiesOf(ctx, d.Owner, d.UID); err != nil || len(copies) > 0 {
		return err
	}
	owner, err := s.pim.UserByID(ctx, d.Owner)
	if err != nil {
		return err
	}
	old, err := pim.ParseICS([]byte(d.Data))
	if err != nil {
		return jobs.Permanent(err)
	}
	return s.attendeeChanged(ctx, owner, d.Me, old, nil, false)
}

// organizerChanged sends REQUESTs to new attendees and, when the event
// changed, to everyone; CANCELs to those removed, or to all when the
// event is deleted or cancelled.
func (s *Service) organizerChanged(ctx context.Context, owner pim.User, me string, oldCal, newCal *ical.Calendar) error {
	before, after := everyAttendee(oldCal), everyAttendee(newCal)
	delete(before, me)
	delete(after, me)
	if newCal == nil || (cancelled(newCal) && (oldCal == nil || !cancelled(oldCal))) {
		src := oldCal
		targets := before
		if newCal != nil {
			src, targets = newCal, after
		}
		for a, p := range targets {
			if serverSchedules(p) {
				s.send(ctx, owner, a, MethodCancel, cancel(src, a), nil, "")
			}
		}
		return nil
	}
	if cancelled(newCal) {
		return nil // already cancelled; nothing new to say
	}
	changed := oldCal == nil || fingerprint(oldCal, false) != fingerprint(newCal, false)
	dates := changedDates(oldCal, newCal)
	var errs []error
	for a, p := range after {
		if !serverSchedules(p) {
			continue
		}
		_, known := before[a]
		if known && !changed {
			continue
		}
		method := MethodRequest
		if err := s.send(ctx, owner, a, method, request(newCal, a), nil, dates); err != nil {
			errs = append(errs, err)
		}
	}
	for a, p := range before {
		if _, still := after[a]; !still && serverSchedules(p) {
			if err := s.send(ctx, owner, a, MethodCancel, cancel(oldCal, a), nil, ""); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// attendeeChanged sends a REPLY for each component whose answer changed;
// deleting one's copy declines (as Apple's calendar does), unless the
// event was cancelled.
func (s *Service) attendeeChanged(ctx context.Context, owner pim.User, me string, oldCal, newCal *ical.Calendar, upcoming bool) error {
	answers := map[string]string{}
	src := newCal
	if newCal == nil {
		if oldCal == nil || cancelled(oldCal) {
			return nil
		}
		src = oldCal
		for _, c := range items(oldCal) {
			if partstat(c, me) != "" && partstat(c, me) != PartDeclined {
				answers[ridKey(c)] = PartDeclined
			}
		}
	} else {
		was := map[string]string{}
		master := ""
		if oldCal != nil {
			for _, c := range items(oldCal) {
				was[ridKey(c)] = partstat(c, me)
				if ridKey(c) == "" {
					master = partstat(c, me)
				}
			}
		}
		for _, c := range items(newCal) {
			now := partstat(c, me)
			if now == "" {
				continue
			}
			before, ok := was[ridKey(c)]
			if !ok {
				before = master // a new occurrence answers for itself
			}
			switch {
			case oldCal != nil:
				if now != before {
					answers[ridKey(c)] = now
				}
			case upcoming && c.Name == ical.CompEvent && answered(now) && !strings.EqualFold(text(c, ical.PropStatus), "CANCELLED"):
				// A copy the attendee files already answered (RFC 6638
				// 3.2.2.2): the invitation reached them some other way,
				// by mail on a phone, and they accepted or declined it
				// there. The phone leaves the REPLY to the server (no
				// SCHEDULE-AGENT=CLIENT), so it goes now, once. Filed
				// unanswered (NEEDS-ACTION) it says nothing, as before,
				// and so do a meeting already over or cancelled (as a
				// whole, or this occurrence: a copy holding only a
				// cancelled occurrence), a copy from any other kind of
				// client (upcoming), and a to-do.
				answers[ridKey(c)] = now
			}
		}
	}
	if len(answers) == 0 {
		return nil
	}
	return s.sendReply(ctx, owner, me, src, answers)
}

// sendReply sends an attendee's answers (by component) to the organizer:
// into their event when they are here, else by mail.
func (s *Service) sendReply(ctx context.Context, from pim.User, me string, src *ical.Calendar, answers map[string]string) error {
	org, orgProp := organizerOf(src)
	msg := reply(src, me, answers)
	if u, ok, err := s.pim.LocalUser(ctx, org); err == nil && ok {
		return s.deliverReply(ctx, from, u, msg)
	}
	if orgProp == nil || !strings.Contains(org, "@") {
		return nil
	}
	s.mailReply(ctx, from, org, msg, firstAnswer(answers))
	return nil
}

// answered says whether a PARTSTAT is an answer the organizer hears of.
func answered(partstat string) bool {
	switch partstat {
	case PartAccepted, PartTentative, PartDeclined:
		return true
	}
	return false
}

func firstAnswer(a map[string]string) string {
	if v, ok := a[""]; ok {
		return v
	}
	for _, v := range a {
		return v
	}
	return ""
}

// send delivers one iTIP message to one attendee: here when they have an
// account, else by mail. Someone here gets the mail too when the
// organizer sends from their own mailbox: it is then a real invitation
// from a person, which shows in their Inbox with the answer buttons of
// any mail program (as Google Calendar mails its own guests), and the
// copy here is already in their calendar (mail arriving for it changes
// nothing, internal/mailapp arrivals.go). Hearth's own mailer never
// mails people here: they have the notification. dates are the dates of a
// series the message is about (changedDates), for the mail's words.
func (s *Service) send(ctx context.Context, from pim.User, to, method string, msg *ical.Calendar, booking *bookingRef, dates string) error {
	if len(items(msg)) == 0 {
		return nil
	}
	if strings.Contains(to, "@") {
		if u, ok, err := s.pim.LocalUser(ctx, to); err != nil {
			return err
		} else if ok {
			if booking != nil && u.Is(booking.visitor) {
				return nil
			}
			if err := s.deliverLocal(ctx, from, u, method, msg); err != nil {
				return err
			}
			if !s.ownMailbox(from) {
				return nil
			}
		}
		s.mailInvitation(ctx, from, to, method, msg, booking, dates)
	}
	return nil
}

// inboxURI names a delivered message.
func inboxURI() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b) + ".ics"
}

// copyURI is the address an invitation gets in an attendee's calendar.
func copyURI(uid string) string {
	h := sha256.Sum256([]byte(uid))
	return hex.EncodeToString(h[:12]) + ".ics"
}

func uidOf(cal *ical.Calendar) string {
	for _, c := range items(cal) {
		return text(c, ical.PropUID)
	}
	return ""
}

func titleOf(cal *ical.Calendar) string {
	for _, c := range items(cal) {
		if t := text(c, ical.PropSummary); t != "" {
			return t
		}
	}
	return "Untitled event"
}

func nameOf(u pim.User) string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

// again runs f once more while what it read was changed by somebody else
// before it wrote: two guests answering at one moment, a guest changing
// their copy as the organizer's change arrives. f reads anew each time.
func again(f func() error) error {
	err := f()
	for tries := 1; errors.Is(err, pim.ErrPrecondition) && tries < 10; tries++ {
		err = f()
	}
	return err
}

// deliverLocal puts a REQUEST or CANCEL in a local attendee's inbox and
// their calendar: a new or updated copy (their answer kept as the
// organizer last heard it, their own alarms kept), or the copy marked
// cancelled.
func (s *Service) deliverLocal(ctx context.Context, from, to pim.User, method string, msg *ical.Calendar) error {
	data, err := pim.EncodeICS(msg)
	if err != nil {
		return err
	}
	uid := uidOf(msg)
	if _, ok, err := s.copiesFrom(ctx, from, to, uid); err != nil || !ok {
		return err
	}
	if _, err := s.pim.Deliver(ctx, to.ID, inboxURI(), method, uid, data); err != nil {
		return err
	}
	told := map[int64]bool{}
	return again(func() error {
		copies, ok, err := s.copiesFrom(ctx, from, to, uid)
		if err != nil || !ok {
			return err
		}
		return s.updateCopies(ctx, from, to, method, msg, copies, told)
	})
}

// copiesFrom are a person's copies of the event uid that from organizes;
// false when one of them is somebody else's event.
func (s *Service) copiesFrom(ctx context.Context, from, to pim.User, uid string) ([]pim.Object, bool, error) {
	copies, err := s.pim.CopiesOf(ctx, to.ID, uid)
	if err != nil {
		return nil, false, err
	}
	// Only the organizer of the copies already there may change or cancel
	// them (RFC 6638 3.2.2: the server checks the ORGANIZER). A meeting's
	// UID is known to everyone invited to it; without this, any of them
	// could organize an event of their own under that UID and rewrite or
	// cancel the meeting in the other attendees' calendars, and in the
	// organizer's own. A message about a UID that is someone else's event
	// here is dropped whole, inbox included (decisions.md, "Security
	// review B").
	for _, cp := range copies {
		cal, err := pim.ParseICS([]byte(cp.Data))
		if err != nil {
			continue
		}
		if org, _ := organizerOf(cal); !isMe(from, org) {
			s.log.InfoContext(ctx, "scheduling: a message about another organizer's event refused", "from", from.ID, "to", to.ID)
			return nil, false, nil
		}
	}
	return copies, true, nil
}

// updateCopies is deliverLocal's part in the calendar. told are the copies
// a CANCEL has been written in already.
func (s *Service) updateCopies(ctx context.Context, from, to pim.User, method string, msg *ical.Calendar, copies []pim.Object, told map[int64]bool) error {
	title, uid := titleOf(msg), uidOf(msg)
	switch method {
	case MethodRequest:
		next := clone(msg)
		delete(next.Props, ical.PropMethod)
		if len(copies) > 0 {
			if who, ok := resourceAttendee(next, to); ok {
				return s.bookResource(ctx, to, who, copies[0].CollectionID, copies[0].URI, next)
			}
			keepAlarms(copies[0], next)
			words := fmt.Sprintf("%s changed %s", nameOf(from), title)
			if was, err := pim.ParseICS([]byte(copies[0].Data)); err == nil {
				if dates := changedDates(was, next); dates != "" {
					words += " (" + dates + ")"
				}
			}
			return s.writeCopy(ctx, copies[0].CollectionID, copies[0].URI, next, copies[0].ETag, words, to.ID)
		}
		cal, err := s.pim.DefaultCalendar(ctx, to)
		if err != nil {
			return err
		}
		if who, ok := resourceAttendee(next, to); ok {
			return s.bookResource(ctx, to, who, cal.ID, copyURI(uid), next)
		}
		return s.writeCopy(ctx, cal.ID, copyURI(uid), next, "", fmt.Sprintf("%s invited you to %s", nameOf(from), title), to.ID)
	case MethodCancel:
		for _, cp := range copies {
			cal, err := pim.ParseICS([]byte(cp.Data))
			if err != nil || told[cp.ID] {
				continue
			}
			cancelledKeys := map[string]bool{}
			for _, c := range items(msg) {
				cancelledKeys[ridKey(c)] = true
			}
			for _, c := range items(cal) {
				if cancelledKeys[ridKey(c)] {
					c.Props.SetText(ical.PropStatus, "CANCELLED")
					setSequence(c, sequence(c)+1)
				}
			}
			words := ""
			if len(told) == 0 { // said once, in however many calendars they keep it
				words = fmt.Sprintf("%s cancelled %s", nameOf(from), title)
			}
			if err := s.writeCopy(ctx, cp.CollectionID, cp.URI, cal, cp.ETag, words, to.ID); err != nil {
				return err
			}
			told[cp.ID] = true
		}
	}
	return nil
}

// keepAlarms carries an attendee's own reminders from their old copy to
// the new one (by component).
func keepAlarms(old pim.Object, next *ical.Calendar) {
	oc, err := pim.ParseICS([]byte(old.Data))
	if err != nil {
		return
	}
	alarms := map[string][]*ical.Component{}
	for _, c := range items(oc) {
		for _, ch := range c.Children {
			if ch.Name == ical.CompAlarm {
				alarms[ridKey(c)] = append(alarms[ridKey(c)], ch)
			}
		}
	}
	for _, c := range items(next) {
		c.Children = append(c.Children, alarms[ridKey(c)]...)
	}
}

// writeCopy stores a calendar object as the collection's owner (Origin
// scheduling) and tells them.
func (s *Service) writeCopy(ctx context.Context, collectionID int64, uri string, cal *ical.Calendar, etag, note string, notifyUser int64) error {
	owner, coll, err := s.pim.Owner(ctx, collectionID)
	if err != nil {
		return err
	}
	data, err := pim.EncodeICS(cal)
	if err != nil {
		return err
	}
	p := pim.Put{Origin: originScheduling}
	if etag != "" {
		p.IfMatch = etag
	}
	if _, _, err := s.pim.PutObject(ctx, owner, coll, uri, data, p); err != nil {
		return err
	}
	if note != "" {
		s.notify(ctx, notifyUser, note)
	}
	return nil
}

// deliverReply records a local attendee's answer in the local organizer's
// event and inbox.
func (s *Service) deliverReply(ctx context.Context, from, org pim.User, msg *ical.Calendar) error {
	data, err := pim.EncodeICS(msg)
	if err != nil {
		return err
	}
	uid := uidOf(msg)
	if _, err := s.pim.Deliver(ctx, org.ID, inboxURI(), MethodReply, uid, data); err != nil {
		return err
	}
	who := ""
	for _, c := range items(msg) {
		for a := range attendeesOf(c) {
			who = a
		}
	}
	return again(func() error { return s.applyReply(ctx, org, uid, who, msg, nameOf(from)) })
}

// applyReply sets an attendee's answers from a REPLY in the organizer's
// copy (making the occurrence when they answered for one of a series).
func (s *Service) applyReply(ctx context.Context, org pim.User, uid, who string, msg *ical.Calendar, whoName string) error {
	copies, b, err := s.replyCopies(ctx, org, uid, who, 0)
	if err != nil {
		return err
	}
	for _, cp := range copies {
		cal, err := pim.ParseICS([]byte(cp.Data))
		if err != nil {
			continue
		}
		if r, _ := roleOf(org, cal); r != roleOrganizer {
			continue
		}
		if b != nil && (cancelled(cal) || everyAttendee(cal)[who] == nil) {
			return nil
		}
		answer := ""
		for _, rc := range items(msg) {
			a := partstat(rc, who)
			if a == "" {
				continue
			}
			answer = a
			c := override(cal, msg, rc.Props.Get(ical.PropRecurrenceID), org.Zone)
			if c == nil {
				continue
			}
			if !setAnswer(c, who, a) {
				continue
			}
			for i := range c.Props[ical.PropAttendee] {
				if addr(c.Props[ical.PropAttendee][i].Value) == who {
					c.Props[ical.PropAttendee][i].Params.Set("SCHEDULE-STATUS", "2.0")
				}
			}
		}
		note := fmt.Sprintf("%s %s %s", whoName, answerWords(answer), titleOf(cal))
		return s.writeCopy(ctx, cp.CollectionID, cp.URI, cal, cp.ETag, note, org.ID)
	}
	return nil
}

// answerWords is an answer as a mail or notification says it.
func answerWords(a string) string {
	switch a {
	case PartAccepted:
		return "accepted"
	case PartDeclined:
		return "declined"
	case PartTentative:
		return "might come to"
	}
	return "answered"
}

// mailInvitation sends a REQUEST or CANCEL by mail, with answer links on
// a request (for mail programs that cannot answer an iMIP message).
func (s *Service) mailInvitation(ctx context.Context, from pim.User, to, method string, msg *ical.Calendar, booking *bookingRef, dates string) {
	if !s.canMail(from) {
		return
	}
	data, err := pim.EncodeICS(msg)
	if err != nil {
		return
	}
	e := mail.Event{Kind: "request", Site: s.origin, From: nameOf(from), FromEmail: from.Email, Title: titleOf(msg), Calendar: data, Method: method}
	fillWhen(&e, msg, nil)
	if dates != "" {
		e.When = dates
	}
	if method == MethodCancel {
		e.Kind = "cancel"
	} else {
		if sequence(items(msg)[0]) > 0 {
			e.Kind = "update"
		}
		e.Accept, e.Tentative, e.Decline = s.answerLinks(from.ID, uidOf(msg), to, booking)
	}
	if booking == nil && strings.HasPrefix(uidOf(msg), "appt-") {
		// This separate calendar object has already been checked. Older
		// queues have no marker and need a lookup at dispatch.
		booking = &bookingRef{}
	}
	s.queueEventMail(ctx, from, to, e, booking)
}

// mailReply sends an attendee's REPLY to an organizer elsewhere.
func (s *Service) mailReply(ctx context.Context, from pim.User, org string, msg *ical.Calendar, answer string) {
	if !s.canMail(from) {
		return
	}
	data, err := pim.EncodeICS(msg)
	if err != nil {
		return
	}
	e := mail.Event{Kind: "reply", Site: s.origin, From: nameOf(from), FromEmail: from.Email, Title: titleOf(msg), Answer: answerWords(answer), Calendar: data, Method: MethodReply}
	fillWhen(&e, msg, from.PickedZone())
	s.queueEventMail(ctx, from, org, e, nil)
}

// queueEventMail writes a calendar mail and queues it: from the person's
// own mailbox when they have one (ownMailbox), with their name and
// address in From and no Reply-To, else from Hearth's mailer with
// Reply-To them, as before mailboxes.
func (s *Service) queueEventMail(ctx context.Context, from pim.User, to string, e mail.Event, booking *bookingRef) {
	own := s.ownMailbox(from)
	if own {
		// The mail is the person's own: answers go to From.
		e.FromEmail = ""
	}
	m, err := mail.EventMessage(to, e)
	if err != nil {
		s.log.WarnContext(ctx, "calendar mail not written", "err", err)
		return
	}
	q := queuedMail{Message: m, Booking: booking, UserID: from.ID}
	if own {
		q.From, q.FromName, q.Title = from.Mailbox, nameOf(from), e.Title
	}
	s.queueMail(ctx, q)
}

// fillWhen puts the time, place and description in words on a mail. The
// reader's zone is used when known, else the event's own.
func fillWhen(e *mail.Event, cal *ical.Calendar, zone *time.Location) {
	c := items(cal)[0]
	e.Location = text(c, ical.PropLocation)
	e.Description = text(c, ical.PropDescription)
	e.When = whenText(cal, zone)
}
