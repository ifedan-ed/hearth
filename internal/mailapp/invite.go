package mailapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// Meeting invitations that arrive by mail, against Hearth Calendar: the
// card's view of an invitation, and what Accept, Maybe, Decline, a
// cancellation or an attendee's reply do. Nothing is written or sent
// without a button press. The answer to an organizer goes from the
// mailbox the invitation reached, as a proper iMIP REPLY (RFC 6047); the
// event is stored as delivered scheduling, so Hearth does not answer a
// second time from its own address.

// Invitation is what the card shows.
type Invitation struct {
	Summary
	// Calendar is the copy in Hearth Calendar, if there is one.
	Calendar *InCalendar `json:"calendar,omitempty"`
	// Outdated: the calendar already holds a newer version.
	Outdated  bool       `json:"outdated"`
	Conflicts []Conflict `json:"conflicts"`
	Calendars []CalRef   `json:"calendars"`
	// DefaultCalendar is where an accepted invitation goes unless another
	// is chosen.
	DefaultCalendar int64 `json:"defaultCalendar"`
}

// InCalendar is where an invitation's event already is.
type InCalendar struct {
	CalendarID int64  `json:"calendarId"`
	URI        string `json:"uri"`
	MyStatus   string `json:"myStatus,omitempty"`
	Cancelled  bool   `json:"cancelled"`
}

// Conflict is one of the person's events at the same time.
type Conflict struct {
	Title  string    `json:"title"`
	Start  time.Time `json:"start"`
	AllDay bool      `json:"allDay"`
}

// CalRef is a calendar the event can go into.
type CalRef struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// readInvite loads an invitation part of a message and the addresses the
// account receives at.
func (s *Service) readInvite(ctx context.Context, u User, account int64, blobID string) (*ical.Calendar, map[string]bool, MailAccount, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return nil, nil, MailAccount{}, err
	}
	var data []byte
	var mine map[string]bool
	err = s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		rc, _, err := c.Download(ctx, sess.MailAccount(), blobID)
		if err != nil {
			return err
		}
		defer rc.Close()
		if data, err = io.ReadAll(io.LimitReader(rc, 1<<20)); err != nil {
			return err
		}
		mine, err = s.ownAddresses(ctx, a, c, sess.MailAccount())
		return err
	})
	if err != nil {
		return nil, nil, a, err
	}
	cal, err := pim.ParseICS(data)
	if err != nil {
		return nil, nil, a, fault.New(400, "bad_invitation", "This invitation could not be read")
	}
	return cal, mine, a, nil
}

// ownAddresses are an account's login and its identities' addresses,
// lower-case.
func (s *Service) ownAddresses(ctx context.Context, a MailAccount, c jmap.Conn, acct string) (map[string]bool, error) {
	r, err := jmap.Run(ctx, c, jmap.Using, jmap.Call("Identity/get", map[string]any{"accountId": acct, "properties": []string{"email"}}, "i"))
	if err != nil {
		return nil, err
	}
	var ids struct{ List []jmap.Identity }
	_ = r.Get("i", &ids)
	out := map[string]bool{strings.ToLower(a.Username): true}
	for _, i := range ids.List {
		out[strings.ToLower(i.Email)] = true
	}
	return out, nil
}

// existing finds the person's copy of an event by its UID.
func (s *Service) existing(ctx context.Context, u User, uid string) (*pim.Object, pim.Collection, *ical.Calendar) {
	if uid == "" {
		return nil, pim.Collection{}, nil
	}
	objs, err := s.pim.CopiesOf(ctx, u.ID, uid)
	if err != nil || len(objs) == 0 {
		return nil, pim.Collection{}, nil
	}
	o := objs[0]
	coll, err := s.pim.Collection(ctx, u.pim(), o.CollectionID)
	if err != nil {
		return nil, pim.Collection{}, nil
	}
	cal, err := pim.ParseICS([]byte(o.Data))
	if err != nil {
		return nil, pim.Collection{}, nil
	}
	return &o, coll, cal
}

// InspectInvitation describes an invitation for its card.
func (s *Service) InspectInvitation(ctx context.Context, u User, account int64, blobID string) (Invitation, error) {
	cal, mine, _, err := s.readInvite(ctx, u, account, blobID)
	if err != nil {
		return Invitation{}, err
	}
	inv := Invitation{Summary: summarize(cal, mine), Conflicts: []Conflict{}, Calendars: []CalRef{}}
	obj, coll, old := s.existing(ctx, u, inv.UID)
	if obj != nil {
		there := summarize(old, mine)
		inv.Calendar = &InCalendar{CalendarID: coll.ID, URI: obj.URI, MyStatus: there.MyStatus, Cancelled: there.Status == "CANCELLED"}
		inv.Outdated = (inv.Method == "REQUEST" || inv.Method == "CANCEL") && outdated(cal, old)
	}
	cals, err := s.pim.Collections(ctx, u.pim(), pim.KindCalendar)
	if err != nil {
		return Invitation{}, err
	}
	var writable []pim.Collection
	for _, c := range cals {
		if c.Access >= pim.AccessWrite && slices.Contains(c.Components, pim.CompEvent) {
			writable = append(writable, c)
			inv.Calendars = append(inv.Calendars, CalRef{ID: c.ID, Name: c.Name, Color: c.Color})
		}
	}
	if def, err := s.pim.DefaultCalendar(ctx, u.pim()); err == nil {
		inv.DefaultCalendar = def.ID
	}
	if inv.Method == "REQUEST" && !inv.AllDay && inv.Start != "" {
		start, _ := time.Parse(time.RFC3339, inv.Start)
		end := start.Add(time.Hour)
		if inv.End != "" {
			end, _ = time.Parse(time.RFC3339, inv.End)
		}
		if end.After(start) {
			views, err := s.pim.Views(ctx, u.pim(), writable, start, end)
			if err == nil {
				for _, v := range views {
					if obj != nil && v.URI == obj.URI && v.CalendarID == obj.CollectionID {
						continue
					}
					if !v.Busy || v.MyPartStat == "DECLINED" {
						continue
					}
					inv.Conflicts = append(inv.Conflicts, Conflict{Title: v.Title, Start: v.Start, AllDay: v.AllDay})
				}
			}
		}
	}
	return inv, nil
}

// Answered is what an answer did.
type Answered struct {
	// To is who the answer was mailed to.
	To         string `json:"to"`
	CalendarID int64  `json:"calendarId"`
}

// RespondInvitation accepts, tentatively accepts or declines: the event
// goes into (or is updated in) Hearth Calendar with the answer, and the
// REPLY is mailed to the organizer from the address the invitation
// reached.
func (s *Service) RespondInvitation(ctx context.Context, u User, account int64, blobID, answer string, calendarID int64) (Answered, error) {
	answer = strings.ToUpper(answer)
	if !answers[answer] {
		return Answered{}, fault.New(400, "bad_answer", "Unknown answer")
	}
	cal, mine, a, err := s.readInvite(ctx, u, account, blobID)
	if err != nil {
		return Answered{}, err
	}
	if method(cal) != "REQUEST" {
		return Answered{}, fault.New(400, "not_request", "This is not an invitation")
	}
	sum := summarize(cal, mine)
	if sum.Organizer == nil || sum.Organizer.Email == "" {
		return Answered{}, fault.New(400, "no_organizer", "The invitation names no organiser to answer")
	}
	obj, coll, old := s.existing(ctx, u, sum.UID)
	copyCal, ok := answerCopy(cal, old)
	if !ok {
		return Answered{}, fault.New(409, "outdated", "A newer version of this event is already in your calendar")
	}
	fallback := strings.ToLower(a.Username)
	if a.settings.IMAP != nil && a.settings.IMAP.Email != "" {
		fallback = strings.ToLower(a.settings.IMAP.Email)
	}
	as := setMyStatus(copyCal, cal, mine, answer, fallback, u.Name)
	if obj == nil {
		if coll, err = s.calendarFor(ctx, u, calendarID); err != nil {
			return Answered{}, err
		}
	}
	data, err := pim.EncodeICS(copyCal)
	if err != nil {
		return Answered{}, err
	}
	// An event in the calendar keeps its name, whatever it is.
	uri, ifMatch := safeURI(sum.UID+".ics"), ""
	if obj != nil {
		uri, ifMatch = obj.URI, obj.ETag
	}
	if _, _, err := s.pim.PutObject(ctx, u.pim(), coll, uri, data, pim.Put{IfMatch: ifMatch, Origin: sched.OriginDelivered}); err != nil {
		return Answered{}, err
	}
	reply, err := pim.EncodeICS(buildReply(cal, as, u.Name, answer, time.Now()))
	if err != nil {
		return Answered{}, err
	}
	verb := map[string]string{"ACCEPTED": "Accepted", "TENTATIVE": "Tentative", "DECLINED": "Declined"}[answer]
	said := map[string]string{"ACCEPTED": "accepted", "TENTATIVE": "tentatively accepted", "DECLINED": "declined"}[answer]
	who := u.Name
	if who == "" {
		who = as
	}
	msg := hmail.Message{Subject: verb + ": " + sum.Title, Text: fmt.Sprintf("%s %s: %s", who, said, sum.Title), Calendar: reply, Method: "REPLY"}
	raw, err := hmail.Compose(mail.Address{Name: u.Name, Address: as}, &mail.Address{Name: sum.Organizer.Name, Address: sum.Organizer.Email}, msg)
	if err != nil {
		return Answered{}, err
	}
	// The answer is in the calendar and in Sent; an organizer's address
	// that takes no mail does not undo it.
	if err := s.sendRaw(ctx, a, raw, as); err != nil && !hmail.IsRefused(err) {
		return Answered{}, err
	}
	return Answered{To: sum.Organizer.Email, CalendarID: coll.ID}, nil
}

// calendarFor is the calendar chosen on the card, or the default one.
func (s *Service) calendarFor(ctx context.Context, u User, id int64) (pim.Collection, error) {
	if id == 0 {
		return s.pim.DefaultCalendar(ctx, u.pim())
	}
	c, err := s.pim.Collection(ctx, u.pim(), id)
	if err != nil {
		return pim.Collection{}, err
	}
	if c.Kind != pim.KindCalendar || c.Access < pim.AccessWrite {
		return pim.Collection{}, fault.Forbidden
	}
	return c, nil
}

// safeURI keeps an object name to characters every client handles; a
// UID can hold anything.
func safeURI(uri string) string {
	var b strings.Builder
	for _, r := range strings.TrimSuffix(uri, ".ics") {
		if r < 128 && (r == '-' || r == '_' || r == '.' || r == '@' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 || b.Len() > 200 {
		id := make([]byte, 12)
		_, _ = rand.Read(id)
		return hex.EncodeToString(id) + ".ics"
	}
	return b.String() + ".ics"
}

// CancelInvitation applies a cancellation: the event, or one occurrence
// of a series, leaves the calendar. It returns "deleted", "updated" or
// "absent" (it was never in the calendar).
func (s *Service) CancelInvitation(ctx context.Context, u User, account int64, blobID string) (string, error) {
	cal, _, _, err := s.readInvite(ctx, u, account, blobID)
	if err != nil {
		return "", err
	}
	if method(cal) != "CANCEL" {
		return "", fault.New(400, "not_cancel", "This is not a cancellation")
	}
	obj, coll, old := s.existing(ctx, u, summarize(cal, nil).UID)
	if obj == nil {
		return "absent", nil
	}
	if outdated(cal, old) {
		return "", fault.New(409, "outdated", "A newer version of this event is already in your calendar")
	}
	after := applyCancel(cal, old)
	if after == nil {
		return "deleted", s.pim.DeleteObject(ctx, u.pim(), coll, obj.URI, pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered})
	}
	data, err := pim.EncodeICS(after)
	if err != nil {
		return "", err
	}
	_, _, err = s.pim.PutObject(ctx, u.pim(), coll, obj.URI, data, pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered})
	return "updated", err
}

// ApplyReply records an attendee's answer, mailed in, on an event the
// person organises: "updated", "unchanged" or "absent".
func (s *Service) ApplyReply(ctx context.Context, u User, account int64, blobID string) (string, error) {
	cal, _, _, err := s.readInvite(ctx, u, account, blobID)
	if err != nil {
		return "", err
	}
	if method(cal) != "REPLY" {
		return "", fault.New(400, "not_reply", "This is not an answer to an invitation")
	}
	obj, coll, old := s.existing(ctx, u, summarize(cal, nil).UID)
	if obj == nil {
		return "absent", nil
	}
	after, changed := applyReply(cal, old)
	if !changed {
		return "unchanged", nil
	}
	data, err := pim.EncodeICS(after)
	if err != nil {
		return "", err
	}
	_, _, err = s.pim.PutObject(ctx, u.pim(), coll, obj.URI, data, pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered})
	return "updated", err
}

// SendOwn sends a calendar mail Hearth Calendar wrote (an invitation,
// a cancellation, an answer: internal/pim/sched) from the person's own
// mailbox whose address is from: as them, DKIM-signed for their domain
// by the mail server, with a copy in their Sent folder. A mailbox that is
// not connected, or needs signing in again, is a lasting failure (the
// scheduler then tells them); anything else is retried.
func (s *Service) SendOwn(ctx context.Context, userID int64, from string, raw []byte) error {
	list, err := s.Accounts(ctx, User{ID: userID})
	if err != nil {
		return err
	}
	for _, a := range list {
		if !a.Native || pim.FoldAddress(a.Username) != pim.FoldAddress(from) {
			continue
		}
		if a.NeedsSignIn {
			return jobs.Permanent(ErrNeedsSignIn)
		}
		return s.sendRaw(ctx, a, raw, from)
	}
	return jobs.Permanent(fmt.Errorf("mail: %s is not connected", from))
}

// sendRaw sends a complete message from an account: uploaded, imported
// into Drafts, submitted, and moved to Sent once the server took it.
func (s *Service) sendRaw(ctx context.Context, a MailAccount, raw []byte, from string) error {
	return s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct := sess.MailAccount()
		r, err := jmap.Run(ctx, c, jmap.Using,
			jmap.Call("Mailbox/get", map[string]any{"accountId": acct, "properties": mailboxProps}, "m"),
			jmap.Call("Identity/get", map[string]any{"accountId": acct}, "i"))
		if err != nil {
			return err
		}
		var boxes struct{ List []jmap.Mailbox }
		var ids struct{ List []jmap.Identity }
		if err := r.Get("m", &boxes); err != nil {
			return err
		}
		if err := r.Get("i", &ids); err != nil {
			return err
		}
		roles := roleIDs(boxes.List)
		if roles["drafts"] == "" || roles["sent"] == "" {
			return fault.New(409, "no_sent", "This mailbox has no Drafts or Sent folder")
		}
		identity := ""
		for _, i := range ids.List {
			if strings.EqualFold(i.Email, from) {
				identity = i.ID
			}
		}
		if identity == "" && len(ids.List) > 0 {
			identity = ids.List[0].ID
		}
		if identity == "" {
			return fault.New(409, "no_identity", "This mailbox has no sending identity")
		}
		blob, err := c.Upload(ctx, acct, "message/rfc822", bytes.NewReader(raw))
		if err != nil {
			return err
		}
		r, err = jmap.Run(ctx, c, jmap.Using,
			jmap.Call("Email/import", map[string]any{"accountId": acct, "emails": map[string]any{"reply": map[string]any{
				"blobId": blob.BlobID, "mailboxIds": map[string]bool{roles["drafts"]: true}, "keywords": map[string]bool{"$seen": true, "$draft": true}}}}, "i"),
			jmap.Call("EmailSubmission/set", map[string]any{"accountId": acct,
				"create":               map[string]any{"sub": map[string]any{"identityId": identity, "emailId": "#reply"}},
				"onSuccessUpdateEmail": map[string]any{"#sub": map[string]any{"mailboxIds/" + roles["drafts"]: nil, "mailboxIds/" + roles["sent"]: true, "keywords/$draft": nil}},
			}, "s"))
		if err != nil {
			return err
		}
		var imp, sub jmap.SetResult
		if err := r.Get("i", &imp); err != nil {
			return err
		}
		if err := imp.Err(); err != nil {
			return err
		}
		if err = r.Get("s", &sub); err == nil {
			err = sub.Err()
		}
		if err != nil {
			// Not sent: the next try imports it anew, so this copy goes, or
			// a day of tries (the sending limit reached) left one in Drafts
			// for each.
			if _, derr := jmap.Run(ctx, c, jmap.Using, jmap.Call("Email/set", map[string]any{"accountId": acct, "destroy": []string{imp.CreatedID("reply")}}, "d")); derr != nil {
				s.log.DebugContext(ctx, "mail: an unsent calendar mail stays in Drafts", "account", a.ID, "err", derr)
			}
			return err
		}
		return refusedRecipient(ctx, c, acct, sub.CreatedID("sub"))
	})
}

// refusedRecipient looks for a recipient the mail server refused for good
// (hmail.Refused): Hearth Mail takes such a submission and says so only in
// its delivery status. A status that cannot be read is no refusal: the
// message is the server's by now, and trying again would send it twice.
func refusedRecipient(ctx context.Context, c jmap.Conn, acct, submission string) error {
	r, err := jmap.Run(ctx, c, jmap.Using, jmap.Call("EmailSubmission/get", map[string]any{
		"accountId": acct, "ids": []string{submission}, "properties": []string{"deliveryStatus"}}, "d"))
	if err != nil {
		return nil
	}
	var got struct {
		List []struct {
			DeliveryStatus map[string]struct{ Delivered, SMTPReply string }
		}
	}
	if err := r.Get("d", &got); err != nil {
		return nil
	}
	for _, sub := range got.List {
		for to, d := range sub.DeliveryStatus {
			if d.Delivered == "no" && hmail.LastingReply(d.SMTPReply) {
				return hmail.Refused{Err: fmt.Errorf("mail: %s: %s", to, strings.TrimSpace(d.SMTPReply))}
			}
		}
	}
	return nil
}
