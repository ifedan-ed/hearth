package sched_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// Invitations from the organizer's own Hearth Mail mailbox (iMIP, RFC
// 6047; docs/decisions.md, "One sender of invitations"): what leaves,
// and the answers that come back by mail.

// fakeOwn keeps what people's own mailboxes were asked to send.
type fakeOwn struct {
	mu   sync.Mutex
	sent []ownSent
	// err is what the mail server says instead of taking a mail.
	err error
}

type ownSent struct {
	user int64
	from string
	raw  []byte
}

func (f *fakeOwn) SendOwn(_ context.Context, userID int64, from string, raw []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, ownSent{userID, from, raw})
	return nil
}

func (f *fakeOwn) take() []ownSent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

// mailbox gives a person their own Hearth Mail mailbox (as `hearth mail
// native` or the reconcile would) and reads them again.
func (e *env) mailbox(u pim.User, address string) pim.User {
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
		VALUES ($1, 'jmap', 'password', 'https://mail.test', $2, '\x00', true)`, u.ID, address); err != nil {
		e.t.Fatal(err)
	}
	pu, err := e.p.UserByID(e.ctx, u.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return pu
}

// imip is one sent message read back as a mail program reads it.
type imip struct {
	from, to, replyTo, subject string
	// method is the text/calendar part's method parameter; cal the part.
	method string
	cal    *ical.Calendar
}

// readIMIP parses a message Hearth composed and checks its iMIP shape
// (RFC 6047 2.4): a text/calendar part with a method parameter inside
// multipart/alternative, the same METHOD in the iCalendar object.
func readIMIP(t *testing.T, raw []byte) imip {
	t.Helper()
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	out := imip{from: m.Header.Get("From"), to: m.Header.Get("To"), replyTo: m.Header.Get("Reply-To")}
	out.subject, _ = new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	// Every part, depth first; base64 parts decoded (multipart decodes
	// quoted-printable itself).
	var walk func(ctype string, body io.Reader)
	walk = func(ctype string, body io.Reader) {
		mt, params, err := mime.ParseMediaType(ctype)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasPrefix(mt, "multipart/"):
			r := multipart.NewReader(body, params["boundary"])
			for {
				p, err := r.NextPart()
				if err == io.EOF {
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				var b io.Reader = p
				if strings.EqualFold(p.Header.Get("Content-Transfer-Encoding"), "base64") {
					b = base64.NewDecoder(base64.StdEncoding, &noNewlines{r: p})
				}
				walk(p.Header.Get("Content-Type"), b)
			}
		case mt == "text/calendar" && out.cal == nil:
			out.method = strings.ToUpper(params["method"])
			cal, err := pim.ParseICS(mustRead(t, body))
			if err != nil {
				t.Fatal(err)
			}
			out.cal = cal
		}
	}
	walk(m.Header.Get("Content-Type"), m.Body)
	if out.cal == nil {
		t.Fatalf("no text/calendar part in:\n%s", raw)
	}
	if got := out.cal.Props.Get(ical.PropMethod); got == nil || !strings.EqualFold(got.Value, out.method) {
		t.Fatalf("METHOD %v, part method %q", got, out.method)
	}
	return out
}

// noNewlines drops the line breaks of a base64 body.
type noNewlines struct{ r io.Reader }

func (n *noNewlines) Read(p []byte) (int, error) {
	k, err := n.r.Read(p)
	out := p[:0]
	for _, c := range p[:k] {
		if c != '\r' && c != '\n' {
			out = append(out, c)
		}
	}
	return len(out), err
}

func mustRead(t *testing.T, r io.Reader) []byte {
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// need checks the properties RFC 5546 requires of a method's VEVENT
// (sections 3.2.2 REQUEST, 3.2.3 REPLY, 3.2.5 CANCEL).
func need(t *testing.T, cal *ical.Calendar, props ...string) *ical.Component {
	t.Helper()
	var ev *ical.Component
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent {
			ev = c
		}
	}
	if ev == nil {
		t.Fatal("no VEVENT")
	}
	for _, p := range props {
		if ev.Props.Get(p) == nil {
			t.Errorf("%s missing from the VEVENT", p)
		}
	}
	return ev
}

func value(c *ical.Component, name string) string {
	if p := c.Props.Get(name); p != nil {
		return p.Value
	}
	return ""
}

// An organizer with a mailbox: the event's ORGANIZER is the mailbox, the
// REQUEST leaves from it as them (no Reply-To), a colleague here gets it
// in their calendar and by mail too, a change bumps SEQUENCE, a removed
// guest and a deleted event get CANCELs. Nothing goes from Hearth's own
// mailer.
func TestInvitationsFromOwnMailbox(t *testing.T) {
	e := newEnv(t)
	own := &fakeOwn{}
	e.s.UseOwnMail(own)
	ada, bob := e.user("ada"), e.user("bob")
	ada = e.mailbox(ada, "ada@mail.test")
	adaCal, bobCal := e.personal(ada), e.personal(bob)

	ev, err := e.p.CreateEvent(e.ctx, ada, adaCal, pim.Event{Title: "Planning", Start: "2026-12-14T09:00:00", End: "2026-12-14T10:00:00", TimeZone: "Europe/Berlin",
		Attendees: []pim.Attendee{{Email: "bob@example.org"}, {Email: "carol@example.net", Name: "Carol"}}})
	if err != nil {
		t.Fatal(err)
	}
	stored := e.get(ada, adaCal, ev.URI)
	if org := need(t, stored, ical.PropOrganizer).Props.Get(ical.PropOrganizer).Value; !strings.EqualFold(org, "mailto:ada@mail.test") {
		t.Fatalf("organizer %q, want her mailbox", org)
	}
	if s := attendee(stored, "carol@example.net").Params.Get("SCHEDULE-STATUS"); s != "1.1" {
		t.Errorf("carol's status %q", s)
	}
	if n := e.jobs.run(t, "pim.imip"); n != 2 {
		t.Fatalf("%d calendar mails queued, want 2 (carol, and bob by mail too)", n)
	}
	if got := e.mail.take(); len(got) != 0 {
		t.Fatalf("Hearth's mailer sent %d", len(got))
	}
	sent := own.take()
	byTo := map[string]imip{}
	for _, s := range sent {
		if s.user != ada.ID || s.from != "ada@mail.test" {
			t.Fatalf("sent by %d from %q", s.user, s.from)
		}
		m := readIMIP(t, s.raw)
		byTo[m.to] = m
	}
	carol, ok := byTo["\"Carol\" <carol@example.net>"]
	if !ok {
		carol, ok = byTo["<carol@example.net>"]
	}
	if !ok {
		t.Fatalf("no mail to carol: %v", byTo)
	}
	if !strings.Contains(carol.from, "ada@mail.test") || carol.replyTo != "" || carol.method != "REQUEST" || carol.subject != "Invitation: Planning" {
		t.Errorf("carol's mail: from %q reply-to %q method %q subject %q", carol.from, carol.replyTo, carol.method, carol.subject)
	}
	req := need(t, carol.cal, ical.PropAttendee, ical.PropDateTimeStamp, ical.PropDateTimeStart, ical.PropOrganizer, ical.PropSummary, ical.PropUID)
	uid := value(req, ical.PropUID)
	if seq := value(req, ical.PropSequence); seq != "" && seq != "0" {
		t.Errorf("a new invitation's SEQUENCE %q", seq)
	}
	if p := attendee(carol.cal, "carol@example.net"); p == nil || p.Params.Get(ical.ParamRSVP) != "TRUE" || p.Params.Get(ical.ParamParticipationStatus) != "NEEDS-ACTION" {
		t.Errorf("carol in her invitation: %v", p)
	}
	if bobCopies, _ := e.p.CopiesOf(e.ctx, bob.ID, uid); len(bobCopies) != 1 || bobCopies[0].CollectionID != bobCal.ID {
		t.Fatalf("bob's copies %v", bobCopies)
	}

	// The time moves: everyone gets the new version, SEQUENCE 1.
	cur, err := e.p.GetEvent(e.ctx, ada, adaCal, ev.URI, "")
	if err != nil {
		t.Fatal(err)
	}
	cur.Start, cur.End = "2026-12-14T11:00:00", "2026-12-14T12:00:00"
	if _, err := e.p.UpdateEvent(e.ctx, ada, adaCal, ev.URI, cur.ETag, pim.ScopeAll, "", cur); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	for _, s := range own.take() {
		m := readIMIP(t, s.raw)
		up := need(t, m.cal, ical.PropUID, ical.PropSequence)
		if m.method != "REQUEST" || value(up, ical.PropUID) != uid || value(up, ical.PropSequence) != "1" || !strings.HasPrefix(m.subject, "Changed:") {
			t.Errorf("update to %s: %s seq %s %q", m.to, m.method, value(up, ical.PropSequence), m.subject)
		}
	}

	// Carol is taken off: she gets a CANCEL, bob the new guest list.
	cur, _ = e.p.GetEvent(e.ctx, ada, adaCal, ev.URI, "")
	cur.Attendees = []pim.Attendee{{Email: "bob@example.org"}}
	if _, err := e.p.UpdateEvent(e.ctx, ada, adaCal, ev.URI, cur.ETag, pim.ScopeAll, "", cur); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	cancels := 0
	for _, s := range own.take() {
		m := readIMIP(t, s.raw)
		if m.method != "CANCEL" {
			continue
		}
		cancels++
		if !strings.Contains(m.to, "carol@example.net") {
			t.Errorf("a CANCEL to %s", m.to)
		}
		need(t, m.cal, ical.PropAttendee, ical.PropDateTimeStamp, ical.PropOrganizer, ical.PropSequence, ical.PropUID)
	}
	if cancels != 1 {
		t.Fatalf("%d CANCELs after removing carol", cancels)
	}

	// Deleted: bob is told (in his calendar and by mail).
	cur, _ = e.p.GetEvent(e.ctx, ada, adaCal, ev.URI, "")
	if err := e.p.DeleteEvent(e.ctx, ada, adaCal, ev.URI, cur.ETag, pim.ScopeAll, ""); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	got := own.take()
	if len(got) != 1 || readIMIP(t, got[0].raw).method != "CANCEL" {
		t.Fatalf("delete sent %d", len(got))
	}
	bobCopy := e.get(bob, bobCal, mustCopy(t, e, bob, uid))
	if st := need(t, bobCopy).Props.Get(ical.PropStatus); st == nil || st.Value != "CANCELLED" {
		t.Errorf("bob's copy after the delete: %v", st)
	}
}

func mustCopy(t *testing.T, e *env, u pim.User, uid string) string {
	t.Helper()
	cs, err := e.p.CopiesOf(e.ctx, u.ID, uid)
	if err != nil || len(cs) == 0 {
		t.Fatalf("no copy of %s: %v", uid, err)
	}
	return cs[0].URI
}

// Without a mailbox, as before: Hearth's mailer, Reply-To the organizer,
// nobody here mailed.
func TestInvitationsWithoutMailbox(t *testing.T) {
	e := newEnv(t)
	own := &fakeOwn{}
	e.s.UseOwnMail(own)
	ada, _ := e.user("ada"), e.user("bob")
	adaCal := e.personal(ada)
	if _, err := e.p.CreateEvent(e.ctx, ada, adaCal, pim.Event{Title: "Lunch", Start: "2026-12-15T12:00:00", End: "2026-12-15T13:00:00", TimeZone: "UTC",
		Attendees: []pim.Attendee{{Email: "bob@example.org"}, {Email: "carol@example.net"}}}); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	if n := len(own.take()); n != 0 {
		t.Fatalf("own mailbox sent %d", n)
	}
	got := e.mail.take()
	if len(got) != 1 || got[0].To != "carol@example.net" || got[0].ReplyTo != "ada@example.org" {
		t.Fatalf("mailer sent %+v", got)
	}
}

// A guest's REPLY that reached the organizer's mailbox (RFC 5546 4.2.2's
// shape) records their answer; one naming somebody else than its sender,
// one to an older version, and the same answer again change nothing.
func TestMailedReply(t *testing.T) {
	e := newEnv(t)
	e.s.UseOwnMail(&fakeOwn{})
	ada := e.mailbox(e.user("ada"), "ada@mail.test")
	adaCal := e.personal(ada)
	ev, err := e.p.CreateEvent(e.ctx, ada, adaCal, pim.Event{Title: "Review", Start: "2026-12-16T09:00:00", End: "2026-12-16T10:00:00", TimeZone: "UTC",
		Attendees: []pim.Attendee{{Email: "carol@example.net"}, {Email: "dave@example.net"}}})
	if err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	uid := value(need(t, e.get(ada, adaCal, ev.URI)), ical.PropUID)
	reply := func(attendee, partstat, seq string) *ical.Calendar {
		cal, err := pim.ParseICS([]byte(strings.ReplaceAll("BEGIN:VCALENDAR\nPRODID:-//Example/ExampleCalendarClient//EN\nMETHOD:REPLY\nVERSION:2.0\n"+
			"BEGIN:VEVENT\nATTENDEE;PARTSTAT="+partstat+";CN=Someone:mailto:"+attendee+"\nORGANIZER:mailto:ada@mail.test\n"+
			"UID:"+uid+"\nSEQUENCE:"+seq+"\nDTSTAMP:20261201T120000Z\nREQUEST-STATUS:2.0;Success\nEND:VEVENT\nEND:VCALENDAR\n", "\n", "\r\n")))
		if err != nil {
			t.Fatal(err)
		}
		return cal
	}
	partOf := func(who string) string {
		return attendee(e.get(ada, adaCal, ev.URI), who).Params.Get(ical.ParamParticipationStatus)
	}

	// Somebody else answering for carol: not taken.
	if changed, err := e.s.TakeMailedReply(e.ctx, ada, reply("carol@example.net", "DECLINED", "0"), "mallory@example.com"); err != nil || changed {
		t.Fatalf("forged: %v %v", changed, err)
	}
	if changed, err := e.s.TakeMailedReply(e.ctx, ada, reply("carol@example.net", "ACCEPTED", "0"), "Carol@Example.net"); err != nil || !changed {
		t.Fatalf("carol's answer: %v %v", changed, err)
	}
	if p := partOf("carol@example.net"); p != "ACCEPTED" {
		t.Fatalf("carol %q", p)
	}
	if changed, _ := e.s.TakeMailedReply(e.ctx, ada, reply("carol@example.net", "ACCEPTED", "0"), "carol@example.net"); changed {
		t.Error("the same answer again changed the event")
	}
	// Someone not invited answers: nothing.
	if changed, _ := e.s.TakeMailedReply(e.ctx, ada, reply("eve@example.net", "ACCEPTED", "0"), "eve@example.net"); changed {
		t.Error("an answer from someone not invited was taken")
	}

	// The time moves (SEQUENCE 1); dave's answer to the old version is
	// not taken, his answer to the new one is.
	cur, _ := e.p.GetEvent(e.ctx, ada, adaCal, ev.URI, "")
	cur.Start, cur.End = "2026-12-16T14:00:00", "2026-12-16T15:00:00"
	if _, err := e.p.UpdateEvent(e.ctx, ada, adaCal, ev.URI, cur.ETag, pim.ScopeAll, "", cur); err != nil {
		t.Fatal(err)
	}
	if changed, _ := e.s.TakeMailedReply(e.ctx, ada, reply("dave@example.net", "ACCEPTED", "0"), "dave@example.net"); changed {
		t.Error("an answer to the old time was taken")
	}
	if changed, _ := e.s.TakeMailedReply(e.ctx, ada, reply("dave@example.net", "TENTATIVE", "1"), "dave@example.net"); !changed {
		t.Error("dave's answer to the new time was not taken")
	}
	if p := partOf("dave@example.net"); p != "TENTATIVE" {
		t.Errorf("dave %q", p)
	}
	// Recording answers sends nothing to anyone.
	e.jobs.run(t, "pim.imip")
	found := false
	for _, n := range e.notes.list() {
		if n.user == ada.ID && strings.Contains(n.subject, "accepted Review") {
			found = true
		}
	}
	if !found {
		t.Errorf("no notification of carol's answer: %v", e.notes.list())
	}
}

// A person is found here by their mailbox's address too.
func TestLocalUserByMailbox(t *testing.T) {
	e := newEnv(t)
	ada := e.mailbox(e.user("ada"), "Ada@Mail.test")
	u, ok, err := e.p.LocalUser(e.ctx, "ada@mail.test")
	if err != nil || !ok || u.ID != ada.ID || !u.Is("mailto:ADA@mail.test") || !u.Is("ada@example.org") {
		t.Fatalf("%+v %v %v", u, ok, err)
	}
	if _, ok, _ := e.p.LocalUser(e.ctx, "nobody@mail.test"); ok {
		t.Fatal("found nobody")
	}
}
