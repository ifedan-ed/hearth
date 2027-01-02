package sched

// Answers that come back by mail. An organizer's invitations go out from
// their own mailbox (queueEventMail), so a guest elsewhere answers with
// an iMIP REPLY (RFC 6047) that lands in that mailbox. Hearth follows the
// mailbox (internal/mailapp arrivals.go) and hands each REPLY here, where
// it is recorded exactly as a guest's answer from here is (applyReply):
// the organizer's event shows it at once, and they get a notification,
// without opening the mail.

import (
	"context"
	"fmt"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// TakeMailedReply records the answer in a REPLY that reached org's
// mailbox from sender, on org's own event (its UID). It answers whether
// anything changed. Only the sender's own answer is taken: a REPLY may
// name only the attendee who sends it (RFC 5546 3.2.3; RFC 6047 3: the
// From should match the attendee), so a forwarded or made-up one cannot
// answer for somebody else. An answer to an older version of the event
// (a lower SEQUENCE: the time moved since) is not taken, and the same
// answer again writes nothing.
func (s *Service) TakeMailedReply(ctx context.Context, org pim.User, msg *ical.Calendar, sender string) (bool, error) {
	who := addr(sender)
	uid := uidOf(msg)
	if who == "" || uid == "" {
		return false, nil
	}
	copies, err := s.pim.CopiesOf(ctx, org.ID, uid)
	if err != nil {
		return false, err
	}
	for _, cp := range copies {
		cal, err := pim.ParseICS([]byte(cp.Data))
		if err != nil {
			continue
		}
		if r, _ := roleOf(org, cal); r != roleOrganizer {
			continue
		}
		if _, invited := everyAttendee(cal)[who]; !invited {
			return false, nil
		}
		answer := ""
		changed := false
		for _, rc := range items(msg) {
			a := partstat(rc, who)
			if a == "" {
				continue
			}
			c := override(cal, msg, rc.Props.Get(ical.PropRecurrenceID), org.Zone)
			if c == nil || sequence(rc) < sequence(c) || partstat(c, who) == a {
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
			answer, changed = a, true
		}
		if !changed {
			return false, nil
		}
		name := who
		for _, rc := range items(msg) {
			if p := attendeesOf(rc)[who]; p != nil && p.Params.Get(ical.ParamCommonName) != "" {
				name = p.Params.Get(ical.ParamCommonName)
			}
		}
		note := fmt.Sprintf("%s %s %s", name, answerWords(answer), titleOf(cal))
		return true, s.writeCopy(ctx, cp.CollectionID, cp.URI, cal, cp.ETag, note, org.ID)
	}
	return false, nil
}
