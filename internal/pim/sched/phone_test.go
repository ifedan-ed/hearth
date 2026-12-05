package sched_test

// One scheduling agent (docs/mail-integration.md, 3.3): answers and new
// meetings from a phone arrive as CalDAV PUTs from Hearth Mail's
// ActiveSync bridge, without SCHEDULE-AGENT=CLIENT, and Hearth sends the
// iTIP for them: exactly one REPLY for an answer, none when nothing
// changed, none when the client says it schedules itself. The PUTs here
// go through the CalDAV handler as the bridge sends them
// (hearth-mail crates/activesync/src/commands/meeting.rs store_answer;
// crates/dav-client/src/write.rs put); the messages are counted.

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"hearth/internal/auth"
	"hearth/internal/caldav"
	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/pim"
)

// An ATTENDEE line's answer and RSVP parameters.
var (
	partstatRe = regexp.MustCompile(`;PARTSTAT=[A-Z-]+`)
	rsvpRe     = regexp.MustCompile(`;RSVP=[A-Z]+`)
)

// phone is a person's phone: DAV requests as them, signed in as Hearth
// Mail's ActiveSync signs in (an app password of the Mail scope) unless
// scope says otherwise.
type phone struct {
	e     *env
	h     *caldav.Handler
	u     pim.User
	scope string
}

func (e *env) phone(u pim.User) phone {
	pub, _ := url.Parse("https://hearth.test")
	return phone{e: e, u: u, scope: auth.ScopeMail, h: caldav.New(caldav.Deps{PIM: e.p, Pool: e.pool, Config: &config.Config{PublicURL: pub}, Log: slog.Default()})}
}

func (p phone) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://hearth.test"+path, strings.NewReader(body))
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	// internal/webdav notes the app password's scope on the request.
	r = r.WithContext(auth.WithAppScope(r.Context(), p.scope))
	w := httptest.NewRecorder()
	p.h.Serve(w, r, files.User{ID: p.u.ID, Username: p.u.Username})
	return w
}

// answer is meeting.rs store_answer: the copy at href is read; found, it
// is written back with the answer under If-Match; missing, the
// invitation is created there with the answer (If-None-Match: *).
func (p phone) answer(t *testing.T, href, invitation, partstat string) int {
	t.Helper()
	set := func(text string) string {
		// meeting.rs respond: the account's own ATTENDEE line gets the
		// answer and the event a new DTSTAMP; METHOD goes.
		var out []string
		// Unfolded first (RFC 5545 3.1): a long ATTENDEE line is stored
		// folded.
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n ", "")
		for _, l := range strings.Split(text, "\n") {
			switch {
			case strings.HasPrefix(l, "METHOD:"):
				continue
			case strings.HasPrefix(l, "ATTENDEE") && strings.HasSuffix(strings.ToLower(l), "mailto:"+p.u.Email):
				// own_attendee: the line as it is, RSVP dropped, the
				// answer set.
				l = rsvpRe.ReplaceAllString(partstatRe.ReplaceAllString(l, ""), "")
				l = "ATTENDEE;PARTSTAT=" + partstat + strings.TrimPrefix(l, "ATTENDEE")
			case strings.HasPrefix(l, "DTSTAMP:"):
				l = "DTSTAMP:20261205T101500Z"
			}
			out = append(out, l)
		}
		return strings.Join(out, "\r\n")
	}
	got := p.do("GET", href, "")
	switch got.Code {
	case 200:
		return p.do("PUT", href, set(got.Body.String()), "Content-Type", "text/calendar; charset=utf-8", "If-Match", got.Header().Get("ETag")).Code
	case 404:
		return p.do("PUT", href, set(invitation), "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*").Code
	}
	t.Fatalf("GET %s: %d", href, got.Code)
	return 0
}

// replies runs the queued mail and returns the REPLYs sent, with their
// answers.
func (e *env) replies(t *testing.T) []string {
	t.Helper()
	e.jobs.run(t, "pim.imip")
	var out []string
	for _, m := range e.mail.take() {
		if m.Method != "REPLY" {
			t.Fatalf("a %s was mailed to %s", m.Method, m.To)
		}
		cal, err := pim.ParseICS(m.Calendar)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m.To+" "+attendee(cal, "bob@example.org").Params.Get("PARTSTAT"))
	}
	return out
}

// invitation is a meeting from someone elsewhere as it arrives by mail.
func invitation(organizerParams string) string {
	return invitationOn("20991210T090000Z", organizerParams)
}

func invitationOn(start, organizerParams string) string {
	return strings.ReplaceAll("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nMETHOD:REQUEST\nBEGIN:VEVENT\nUID:their-1\nDTSTAMP:20261101T000000Z\n"+
		"DTSTART:"+start+"\nDURATION:PT1H\nSUMMARY:Their meeting\nORGANIZER"+organizerParams+":mailto:zoe@elsewhere.net\n"+
		"ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:bob@example.org\nEND:VEVENT\nEND:VCALENDAR\n", "\n", "\r\n")
}

// An invitation that came by mail, answered on the phone: the bridge
// files it already answered, and Hearth sends the one REPLY.
func TestPhoneAnswersMailedInvitation(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	href := "/remote.php/dav/calendars/bob/personal/their-1.ics"

	if code := p.answer(t, href, invitation(""), "ACCEPTED"); code != 201 {
		t.Fatalf("filing the accepted invitation: %d", code)
	}
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net ACCEPTED" {
		t.Fatalf("replies after accepting on the phone: %v, want exactly one", got)
	}
	// The same answer again (the device repeats its request): nothing
	// is sent.
	if code := p.answer(t, href, invitation(""), "ACCEPTED"); code != 204 {
		t.Fatalf("the same answer again: %d", code)
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for an unchanged answer: %v", got)
	}
	// Another answer: one REPLY more.
	if code := p.answer(t, href, invitation(""), "DECLINED"); code != 204 {
		t.Fatalf("declining: %d", code)
	}
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net DECLINED" {
		t.Fatalf("replies after declining: %v", got)
	}
}

// Filed unanswered, nothing is said; the answer later is one REPLY.
func TestPhoneFilesThenAnswers(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	href := "/remote.php/dav/calendars/bob/personal/their-1.ics"
	if code := p.answer(t, href, invitation(""), "NEEDS-ACTION"); code != 201 {
		t.Fatalf("filing: %d", code)
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for an unanswered invitation: %v", got)
	}
	if code := p.answer(t, href, invitation(""), "TENTATIVE"); code != 204 {
		t.Fatalf("answering: %d", code)
	}
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net TENTATIVE" {
		t.Fatalf("replies: %v", got)
	}
}

// SCHEDULE-AGENT=CLIENT: the client sends its own REPLY (the bridge
// against Nextcloud did); Hearth sends none, filed or changed.
func TestPhoneSchedulesItself(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	href := "/remote.php/dav/calendars/bob/personal/their-1.ics"
	for _, a := range []string{"ACCEPTED", "DECLINED"} {
		if code := p.answer(t, href, invitation(";SCHEDULE-AGENT=CLIENT"), a); code != 201 && code != 204 {
			t.Fatalf("%s: %d", a, code)
		}
		if got := e.replies(t); len(got) != 0 {
			t.Fatalf("replies with SCHEDULE-AGENT=CLIENT (%s): %v", a, got)
		}
	}
}

// A meeting whose organizer is here: the invitation is already in the
// attendee's calendar (at Hearth's own address for it), the phone
// answers it there, and the organizer hears once.
func TestPhoneAnswersLocalInvitation(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	adaCal, bobCal := e.personal(ada), e.personal(bob)
	if err := e.put(ada, adaCal, "m.ics", event("20261201T090000Z", "Planning", "bob@example.org")); err != nil {
		t.Fatal(err)
	}
	copies, _ := e.p.CopiesOf(e.ctx, bob.ID, "meet-1")
	if len(copies) != 1 {
		t.Fatalf("bob's copies %+v", copies)
	}
	p := e.phone(bob)
	href := "/remote.php/dav/calendars/bob/personal/" + copies[0].URI
	replies := func() int {
		n := 0
		inbox, _ := e.p.Inbox(e.ctx, ada)
		for _, it := range inbox {
			if it.Method == "REPLY" {
				n++
			}
		}
		return n
	}
	if code := p.answer(t, href, "", "ACCEPTED"); code != 204 {
		t.Fatalf("answering: %d", code)
	}
	if n := replies(); n != 1 {
		t.Fatalf("%d replies reached the organizer, want 1", n)
	}
	if a := attendee(e.get(ada, adaCal, "m.ics"), "bob@example.org"); a.Params.Get("PARTSTAT") != "ACCEPTED" {
		t.Fatalf("the organizer's event: %v", a.Params)
	}
	if code := p.answer(t, href, "", "ACCEPTED"); code != 204 {
		t.Fatalf("the same answer again: %d", code)
	}
	if n := replies(); n != 1 {
		t.Fatalf("%d replies after the same answer again, want still 1", n)
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("mail for a meeting between two people here: %v", got)
	}
	// The bridge names an answered invitation after its UID
	// (meeting.rs: "<uid>.ics"). Hearth's copy is elsewhere, so that PUT
	// is refused with the address of the copy, and nothing is scheduled:
	// the bridge must answer the copy it is pointed at
	// (.work/bridge-vs-hearth.md, "MeetingResponse").
	w := p.do("PUT", "/remote.php/dav/calendars/bob/personal/meet-1.ics",
		strings.ReplaceAll(strings.Replace(event("20261201T090000Z", "Planning", "bob@example.org"), "PARTSTAT=NEEDS-ACTION", "PARTSTAT=DECLINED", 1), "\n", "\r\n"),
		"Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "no-uid-conflict") || !strings.Contains(w.Body.String(), href) {
		t.Fatalf("a second copy of the invitation: %d %s", w.Code, w.Body.String())
	}
	if n := replies(); n != 1 {
		t.Fatalf("%d replies after the refused copy", n)
	}
	_ = bobCal
}

// A meeting made on the phone: Hearth sends the REQUESTs (one by mail to
// the guest elsewhere, one into the calendar of the guest here), once.
func TestPhoneMakesMeeting(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	e.personal(ada)
	e.personal(bob)
	p := e.phone(bob)
	meeting := strings.ReplaceAll("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:phone-meet\nDTSTAMP:20261101T000000Z\n"+
		"DTSTART:20261212T090000Z\nDTEND:20261212T100000Z\nSUMMARY:From the phone\nORGANIZER:mailto:bob@example.org\n"+
		"ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:ada@example.org\nATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:carol@elsewhere.net\n"+
		"END:VEVENT\nEND:VCALENDAR\n", "\n", "\r\n")
	href := "/remote.php/dav/calendars/bob/personal/0123456789abcdef0123456789abcdef.ics"
	if w := p.do("PUT", href, meeting, "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("the phone's meeting: %d %s", w.Code, w.Body.String())
	}
	requests := func() (mailed []string, delivered int) {
		e.jobs.run(t, "pim.imip")
		for _, m := range e.mail.take() {
			mailed = append(mailed, m.Method+" "+m.To)
		}
		inbox, _ := e.p.Inbox(e.ctx, ada)
		for _, it := range inbox {
			if it.Method == "REQUEST" {
				delivered++
			}
		}
		return mailed, delivered
	}
	mailed, delivered := requests()
	if len(mailed) != 1 || mailed[0] != "REQUEST carol@elsewhere.net" || delivered != 1 {
		t.Fatalf("requests for the phone's meeting: mailed %v, delivered here %d", mailed, delivered)
	}
	// The bridge reads it back and writes it again unchanged (a device
	// sending the same item): nothing more goes out.
	got := p.do("GET", href, "")
	if w := p.do("PUT", href, got.Body.String(), "Content-Type", "text/calendar; charset=utf-8", "If-Match", got.Header().Get("ETag")); w.Code != 204 {
		t.Fatalf("the same meeting again: %d", w.Code)
	}
	if mailed, delivered := requests(); len(mailed) != 0 || delivered != 1 {
		t.Fatalf("requests for an unchanged meeting: mailed %v, delivered here %d", mailed, delivered)
	}
}

// accepted is an invitation as a client files it already answered.
func accepted(text string) string {
	return strings.Replace(strings.Replace(text, "METHOD:REQUEST\r\n", "", 1), "PARTSTAT=NEEDS-ACTION;RSVP=TRUE", "PARTSTAT=ACCEPTED", 1)
}

const bobsCalendar = "/remote.php/dav/calendars/bob/personal/"

func (p phone) create(t *testing.T, name, text string, headers ...string) {
	t.Helper()
	h := append([]string{"Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"}, headers...)
	if w := p.do("PUT", bobsCalendar+name, text, h...); w.Code != 201 {
		t.Fatalf("PUT %s: %d %s", name, w.Code, w.Body.String())
	}
}

// A mail program's account files an accepted invitation to a meeting
// still to come: exactly one REPLY.
func TestMailProgramFutureCopySendsOneReply(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	e.phone(bob).create(t, "future.ics", accepted(invitation("")))
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net ACCEPTED" {
		t.Fatalf("replies: %v, want exactly one", got)
	}
}

// The same from a mail program's account for a meeting already over:
// nothing. Changing that answer afterwards is the person's own act and
// is sent, as it always was.
func TestMailProgramPastCopySendsNothing(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	p.create(t, "old.ics", accepted(invitationOn("20200110T090000Z", "")))
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for a meeting long over: %v", got)
	}
	if code := p.answer(t, bobsCalendar+"old.ics", "", "DECLINED"); code != 204 {
		t.Fatalf("declining the old meeting: %d", code)
	}
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net DECLINED" {
		t.Fatalf("replies after declining: %v", got)
	}
}

// A cancelled meeting filed answered, and an assigned to-do filed
// answered: nothing.
func TestMailProgramCancelledCopySendsNothing(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	p.create(t, "cancelled.ics", strings.Replace(accepted(invitation("")), "SUMMARY:Their meeting", "SUMMARY:Their meeting\r\nSTATUS:CANCELLED", 1))
	todo := strings.NewReplacer("BEGIN:VEVENT", "BEGIN:VTODO", "END:VEVENT", "END:VTODO", "DTSTART:20991210T090000Z\r\nDURATION:PT1H\r\n", "DUE:20991210T090000Z\r\n",
		"UID:their-1", "UID:their-todo").Replace(accepted(invitation("")))
	p.create(t, "todo.ics", todo)
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for a cancelled meeting and a to-do: %v", got)
	}
}

// Any other client (a calendar app with an ordinary app password, a
// browser session) creating answered copies is copying a calendar in:
// nothing is sent, for meetings past or to come, exactly as before the
// phone bridge. A later change of the answer is sent, as before.
func TestOrdinaryClientCopiesSendNothing(t *testing.T) {
	for _, scope := range []string{auth.ScopeDAV, ""} {
		t.Run("scope "+scope, func(t *testing.T) {
			e := newEnv(t)
			bob := e.user("bob")
			e.personal(bob)
			p := e.phone(bob)
			p.scope = scope
			p.create(t, "future.ics", accepted(invitation("")))
			p.create(t, "old.ics", strings.Replace(accepted(invitationOn("20200110T090000Z", "")), "UID:their-1", "UID:their-old", 1))
			p.create(t, "declined.ics", strings.Replace(strings.Replace(accepted(invitation("")), "PARTSTAT=ACCEPTED", "PARTSTAT=DECLINED", 1), "UID:their-1", "UID:their-declined", 1))
			if got := e.replies(t); len(got) != 0 {
				t.Fatalf("scope %q: replies for copies an ordinary client made: %v", scope, got)
			}
			if code := p.answer(t, bobsCalendar+"future.ics", "", "TENTATIVE"); code != 204 {
				t.Fatalf("scope %q: changing the answer: %d", scope, code)
			}
			if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net TENTATIVE" {
				t.Fatalf("scope %q: replies after changing the answer: %v", scope, got)
			}
		})
	}
}

// A copy brought in with the import mark (caldav.ImportHeader) says
// nothing, from a mail program's account too.
func TestImportedCopySendsNothing(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	e.phone(bob).create(t, "imported.ics", accepted(invitation("")), caldav.ImportHeader, "true")
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for an imported copy: %v", got)
	}
}

// A client that moves an event to another calendar itself writes it into
// the new one and then deletes it from the old one (RFC 4918 leaves MOVE
// optional; ActiveSync has no move for calendar items). From a mail
// program's account neither half says anything: the answer never
// changed. Deleting the last copy still declines, as it always did.
func TestMailProgramMoveSendsNothing(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	p.create(t, "their-1.ics", accepted(invitation("")))
	if got := e.replies(t); len(got) != 1 {
		t.Fatalf("replies for the filed copy: %v, want one", got)
	}
	work := "/remote.php/dav/calendars/bob/work/"
	if w := p.do("MKCALENDAR", work, ""); w.Code != 201 {
		t.Fatalf("MKCALENDAR: %d %s", w.Code, w.Body.String())
	}
	cal := "text/calendar; charset=utf-8"
	if w := p.do("PUT", work+"moved.ics", accepted(invitation("")), "Content-Type", cal, "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("PUT into the new calendar: %d %s", w.Code, w.Body.String())
	}
	if w := p.do("DELETE", bobsCalendar+"their-1.ics", ""); w.Code != 204 {
		t.Fatalf("DELETE from the old calendar: %d %s", w.Code, w.Body.String())
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for a move between calendars: %v, want none", got)
	}
	// The last copy deleted: the person no longer goes. The decline
	// waits (a move may write the copy elsewhere next), then goes.
	if w := p.do("DELETE", work+"moved.ics", ""); w.Code != 204 {
		t.Fatalf("DELETE of the last copy: %d %s", w.Code, w.Body.String())
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies at once after deleting the last copy: %v, want none yet", got)
	}
	if n := e.jobs.run(t, "pim.decline_later"); n != 1 {
		t.Fatalf("%d declines waiting, want 1", n)
	}
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net DECLINED" {
		t.Fatalf("replies after deleting the last copy: %v, want one DECLINED", got)
	}
}

// The same move with the delete first (the phone's Sync names the old
// calendar before the new one): the decline waits, the write finds it and
// takes it back, and the organizer hears nothing.
func TestMailProgramMoveDeleteFirstSendsNothing(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	p.create(t, "their-1.ics", accepted(invitation("")))
	e.replies(t)
	work := "/remote.php/dav/calendars/bob/work/"
	if w := p.do("MKCALENDAR", work, ""); w.Code != 201 {
		t.Fatalf("MKCALENDAR: %d %s", w.Code, w.Body.String())
	}
	if w := p.do("DELETE", bobsCalendar+"their-1.ics", ""); w.Code != 204 {
		t.Fatalf("DELETE from the old calendar: %d %s", w.Code, w.Body.String())
	}
	if w := p.do("PUT", work+"moved.ics", accepted(invitation("")), "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("PUT into the new calendar: %d %s", w.Code, w.Body.String())
	}
	if n := e.jobs.run(t, "pim.decline_later"); n != 0 {
		t.Fatalf("%d declines still waiting after the move, want 0", n)
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for a move done delete first: %v, want none", got)
	}
	// Delete first and the copy back with another answer: that answer,
	// once, and no decline.
	if w := p.do("DELETE", work+"moved.ics", ""); w.Code != 204 {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body.String())
	}
	tentative := strings.Replace(accepted(invitation("")), "PARTSTAT=ACCEPTED", "PARTSTAT=TENTATIVE", 1)
	if w := p.do("PUT", bobsCalendar+"back.ics", tentative, "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	e.jobs.run(t, "pim.decline_later")
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net TENTATIVE" {
		t.Fatalf("replies for delete then another answer: %v, want one TENTATIVE", got)
	}
}

// A copy filed answered while the person holds another copy of the
// meeting that was never answered (NEEDS-ACTION): the answer is new, and
// goes once. Filed with the answer the held copy has: nothing.
func TestMailProgramAnswerOverHeldCopy(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	p.create(t, "their-1.ics", strings.Replace(invitation(""), "METHOD:REQUEST\r\n", "", 1))
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for an unanswered copy: %v", got)
	}
	work := "/remote.php/dav/calendars/bob/work/"
	if w := p.do("MKCALENDAR", work, ""); w.Code != 201 {
		t.Fatalf("MKCALENDAR: %d %s", w.Code, w.Body.String())
	}
	if w := p.do("PUT", work+"answered.ics", accepted(invitation("")), "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net ACCEPTED" {
		t.Fatalf("replies for an answered copy over an unanswered one: %v, want one ACCEPTED", got)
	}
	// A third calendar (a calendar holds one copy of a UID).
	other := "/remote.php/dav/calendars/bob/other/"
	if w := p.do("MKCALENDAR", other, ""); w.Code != 201 {
		t.Fatalf("MKCALENDAR: %d %s", w.Code, w.Body.String())
	}
	if w := p.do("PUT", other+"again.ics", accepted(invitation("")), "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for a third copy with the same answer: %v, want none", got)
	}
}

// A copy holding only one occurrence of a recurring meeting, cancelled
// (no master to say the whole is cancelled): nothing.
func TestMailProgramCancelledOccurrenceSendsNothing(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	occ := strings.Replace(accepted(invitation("")), "UID:their-1\r\n", "UID:their-1\r\nRECURRENCE-ID:20991210T090000Z\r\nSTATUS:CANCELLED\r\n", 1)
	p.create(t, "occ.ics", occ)
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies for a cancelled occurrence: %v", got)
	}
}

// The same move from an ordinary client behaves as it did before the
// phone bridge (main): the write says nothing, the delete declines.
func TestOrdinaryClientMoveAsBefore(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	p.scope = auth.ScopeDAV
	p.create(t, "their-1.ics", accepted(invitation("")))
	work := "/remote.php/dav/calendars/bob/work/"
	if w := p.do("MKCALENDAR", work, ""); w.Code != 201 {
		t.Fatalf("MKCALENDAR: %d %s", w.Code, w.Body.String())
	}
	if w := p.do("PUT", work+"moved.ics", accepted(invitation("")), "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("PUT into the new calendar: %d %s", w.Code, w.Body.String())
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies after the write: %v, want none", got)
	}
	if w := p.do("DELETE", bobsCalendar+"their-1.ics", ""); w.Code != 204 {
		t.Fatalf("DELETE from the old calendar: %d %s", w.Code, w.Body.String())
	}
	if got := e.replies(t); len(got) != 1 || got[0] != "zoe@elsewhere.net DECLINED" {
		t.Fatalf("replies after the delete: %v, want main's one DECLINED", got)
	}
}

// A held copy that can no longer be read (its stored text damaged) still
// counts as held: a copy of the same meeting filed answered beside it
// sends nothing, rather than the answer again as if it were the first.
func TestMailProgramUnreadableHeldCopySendsNothing(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	e.personal(bob)
	p := e.phone(bob)
	p.create(t, "their-1.ics", accepted(invitation("")))
	if got := e.replies(t); len(got) != 1 {
		t.Fatalf("replies for the first copy: %v", got)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE pim_objects SET data = 'not a calendar' WHERE uid = 'their-1'`); err != nil {
		t.Fatal(err)
	}
	work := "/remote.php/dav/calendars/bob/work/"
	if w := p.do("MKCALENDAR", work, ""); w.Code != 201 {
		t.Fatalf("MKCALENDAR: %d %s", w.Code, w.Body.String())
	}
	if w := p.do("PUT", work+"again.ics", accepted(invitation("")), "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"); w.Code != 201 {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if got := e.replies(t); len(got) != 0 {
		t.Fatalf("replies beside an unreadable held copy: %v, want none", got)
	}
}
