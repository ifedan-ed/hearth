package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/copilot"
	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/pdfops"
	"hearth/internal/pim"
)

// The Copilot's actions on calendars, tasks, contacts, note pages and
// PDFs (docs/copilot-v2.md, S6b): each a proposal that changes nothing
// until the person confirms it, done as the person once confirmed,
// declined nothing, and refused for another person and for what a
// read-only share does not allow, with nothing of the owner's read.

// call is one "/tool NAME {json}" for the stand-in model.
func call(name string, args map[string]any) string {
	raw, _ := json.Marshal(args)
	return "/tool " + name + " " + string(raw)
}

// refused asks for calls that must not become proposals.
func refused(t *testing.T, c *client, chat int64, calls ...string) {
	t.Helper()
	for _, cl := range calls {
		if tr := c.ask(chat, cl); len(tr.of("action")) != 0 {
			t.Fatalf("proposed, but should be refused: %s\n%s", cl, tr.raw)
		}
	}
}

// TestCopilotPIMActions: change and move an event (and refused over a
// change made meanwhile), invite a person here (an address nobody can
// reach refused), their answer reaching the organizer, cancel; change
// and complete a task; add and change a contact. Bob may only read
// Alice's calendar, list and book: refused; Carol has nothing of hers.
func TestCopilotPIMActions(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	ca, _ := e.person("carol")
	for id, mail := range map[int64]string{alID: "alice@example.test", boID: "bob@example.test"} {
		if _, err := e.app.Users.UpdateProfile(ctx, id, "", mail); err != nil {
			t.Fatal(err)
		}
	}
	apu, _ := e.app.PIM.UserByID(ctx, alID)
	bpu, _ := e.app.PIM.UserByID(ctx, boID)
	cal, err := e.app.PIM.DefaultCalendar(ctx, apu)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	ev, err := e.app.PIM.CreateEvent(ctx, apu, cal, pim.Event{Title: "Planning", Start: day + "T10:00:00", End: day + "T11:00:00", TimeZone: "UTC", Location: "Room 4"})
	if err != nil {
		t.Fatal(err)
	}
	get := func() pim.Event {
		t.Helper()
		got, err := e.app.PIM.GetEvent(ctx, apu, cal, ev.URI, "")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	ids := map[string]any{"calendar": cal.ID, "uri": ev.URI}
	with := func(m map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range ids {
			out[k] = v
		}
		for k, v := range m {
			out[k] = v
		}
		return out
	}

	// The calendar's read gives the ids the actions take.
	tr := al.ask(0, call("list_events", map[string]any{"from": day, "to": day}))
	chat := tr.chat()
	if got := e.toolResults(chat); !strings.Contains(got, fmt.Sprintf("calendar %d, uri %s", cal.ID, ev.URI)) {
		t.Fatalf("list_events gives no ids: %s", got)
	}

	// Move it to the afternoon and rename it: the card says before and
	// after; nothing changes before the yes; the length is kept.
	mv := proposal(t, al.ask(chat, call("change_event", with(map[string]any{"start": day + "T15:00", "title": "Planning, moved"}))))
	if w := field(mv, "When"); !strings.Contains(w, "10:00 to 11:00\n→ ") || !strings.Contains(w, "15:00 to 16:00") ||
		field(mv, "Title") != "Planning\n→ Planning, moved" {
		t.Fatalf("change proposal %+v", mv.Fields)
	}
	if g := get(); g.Start != day+"T10:00:00" || g.Title != "Planning" {
		t.Fatalf("changed before the yes: %+v", g)
	}
	if got := decided(t, al.decide(chat, mv, true)); got.State != "done" {
		t.Fatalf("change: %+v", got)
	}
	if g := get(); g.Start != day+"T15:00:00" || g.End != day+"T16:00:00" || g.Title != "Planning, moved" || g.Location != "Room 4" {
		t.Fatalf("not changed as shown: %+v", g)
	}

	// A change confirmed after the event changed elsewhere is refused.
	mv = proposal(t, al.ask(chat, call("change_event", with(map[string]any{"location": "Room 9"}))))
	g := get()
	g.Description = "agenda attached"
	if _, err := e.app.PIM.UpdateEvent(ctx, apu, cal, g.URI, g.ETag, pim.ScopeAll, "", g); err != nil {
		t.Fatal(err)
	}
	if got := decided(t, al.decide(chat, mv, true)); got.State != "failed" || !strings.Contains(got.Result, "changed after this was proposed") {
		t.Fatalf("a change over a change: %+v", got)
	}
	if g := get(); g.Location != "Room 4" || g.Description != "agenda attached" {
		t.Fatalf("the other change was overwritten: %+v", g)
	}

	// Invite Bob: the card says he is told here; an address nobody here
	// has, with no mail on this server, is refused rather than lost.
	refused(t, al, chat, call("invite_people", with(map[string]any{"people": []string{"stranger@example.org"}})))
	if !strings.Contains(e.toolResults(chat), "stranger@example.org cannot be reached") {
		t.Fatalf("the unreachable address: %s", e.toolResults(chat))
	}
	in := proposal(t, al.ask(chat, call("invite_people", with(map[string]any{"people": []string{"Bob <bob@example.test>"}}))))
	if got := field(in, "Invited now"); got != "Bob <bob@example.test>: in Hearth (their calendar and a notification)" || field(in, "Organizer") != "you (alice@example.test)" {
		t.Fatalf("invite proposal %+v", in.Fields)
	}
	bobsCopy := func() (pim.View, bool) {
		cals, _ := e.app.PIM.Collections(ctx, bpu, pim.KindCalendar)
		vs, _ := e.app.PIM.Views(ctx, bpu, cals, time.Now(), time.Now().AddDate(0, 0, 3))
		for _, v := range vs {
			if v.Title == "Planning, moved" {
				return v, true
			}
		}
		return pim.View{}, false
	}
	if _, ok := bobsCopy(); ok || len(get().Attendees) != 0 {
		t.Fatal("invited before the yes")
	}
	al.decide(chat, in, true)
	eventually(t, "the invitation in bob's calendar", 10*time.Second, func() bool { _, ok := bobsCopy(); return ok })

	// Bob answers through his Copilot; Alice's event hears it. He cannot
	// change her event in his calendar.
	copyOf, _ := bobsCopy()
	btr := bo.ask(0, call("load_tools", map[string]any{"groups": []string{"pim_actions"}}))
	bchat := btr.chat()
	ans := proposal(t, bo.ask(bchat, call("answer_invitation", map[string]any{"calendar": copyOf.CalendarID, "uri": copyOf.URI, "answer": "accepted"})))
	if field(ans, "Your answer") != "needs-action\n→ accepted" || !strings.Contains(field(ans, "Organizer told"), "alice@example.test: in Hearth") {
		t.Fatalf("answer proposal %+v", ans.Fields)
	}
	if get().Attendees[0].PartStat != "NEEDS-ACTION" {
		t.Fatal("answered before the yes")
	}
	bo.decide(bchat, ans, true)
	eventually(t, "the answer at the organizer", 10*time.Second, func() bool { return get().Attendees[0].PartStat == "ACCEPTED" })
	refused(t, bo, bchat, call("change_event", map[string]any{"calendar": copyOf.CalendarID, "uri": copyOf.URI, "title": "Mine now"}))
	if !strings.Contains(e.toolResults(bchat), "only they can change it") {
		t.Fatalf("bob changing alice's event: %s", e.toolResults(bchat))
	}

	// Tasks: change, then complete, each after the yes.
	lists, _ := e.app.PIM.TaskLists(ctx, apu)
	title := "Call Sam"
	tk, err := e.app.PIM.CreateTask(ctx, apu, lists[0], pim.TaskEdit{Summary: &title})
	if err != nil {
		t.Fatal(err)
	}
	task := func() pim.Task { x, _ := e.app.PIM.Task(ctx, apu, lists[0], tk.URI); return x }
	al.ask(chat, call("list_tasks", map[string]any{}))
	if !strings.Contains(e.toolResults(chat), fmt.Sprintf("list %d, uri %s", lists[0].ID, tk.URI)) {
		t.Fatal("list_tasks gives no ids")
	}
	ct := proposal(t, al.ask(chat, call("change_task", map[string]any{"list": lists[0].ID, "uri": tk.URI, "title": "Call Sam back", "due": day, "priority": 1})))
	if field(ct, "Title") != "Call Sam\n→ Call Sam back" || !strings.HasPrefix(field(ct, "Due"), "(none)\n→ ") || field(ct, "Priority") != "(none)\n→ 1" {
		t.Fatalf("task proposal %+v", ct.Fields)
	}
	if task().Summary != "Call Sam" {
		t.Fatal("task changed before the yes")
	}
	al.decide(chat, ct, true)
	if x := task(); x.Summary != "Call Sam back" || x.Due != day || x.Priority != 1 {
		t.Fatalf("task not changed: %+v", x)
	}
	cp := proposal(t, al.ask(chat, call("complete_task", map[string]any{"list": lists[0].ID, "uri": tk.URI})))
	if field(cp, "State") != "open\n→ done" || task().Status == pim.TaskCompleted {
		t.Fatalf("complete proposal %+v", cp.Fields)
	}
	al.decide(chat, cp, true)
	if task().Status != pim.TaskCompleted {
		t.Fatal("not completed")
	}

	// Contacts: add one, then change its phone; declined first: nothing.
	books, _ := e.app.PIM.Collections(ctx, apu, pim.KindAddressBook)
	sc := proposal(t, al.ask(chat, call("save_contact", map[string]any{"name": "Zelda Quill", "emails": []string{"zelda@example.com"}, "org": "Quill & Co"})))
	if field(sc, "Name") != "Zelda Quill" || field(sc, "Email") != "zelda@example.com" || field(sc, "Address book") != books[0].Name {
		t.Fatalf("contact proposal %+v", sc.Fields)
	}
	al.decide(chat, sc, false)
	if all, _ := e.app.PIM.ContactSummaries(ctx, apu, books); len(all) != 0 {
		t.Fatal("a declined contact was added")
	}
	sc = proposal(t, al.ask(chat, call("save_contact", map[string]any{"name": "Zelda Quill", "emails": []string{"zelda@example.com"}})))
	al.decide(chat, sc, true)
	all, _ := e.app.PIM.ContactSummaries(ctx, apu, books)
	if len(all) != 1 || all[0].Email != "zelda@example.com" {
		t.Fatalf("contact not added: %+v", all)
	}
	ch := proposal(t, al.ask(chat, call("save_contact", map[string]any{"book": books[0].ID, "uri": all[0].URI, "phones": []string{"+44 20 7946 0000"}})))
	if field(ch, "Phone") != "(none)\n→ +44 20 7946 0000" {
		t.Fatalf("contact change proposal %+v", ch.Fields)
	}
	al.decide(chat, ch, true)
	if p, _ := e.app.PIM.Contact(ctx, apu, books[0], all[0].URI); len(p.Phones) != 1 || p.Emails[0].Value != "zelda@example.com" {
		t.Fatalf("contact not changed as shown: %+v", p)
	}

	// Cancel: the card says Bob is told; done after the yes.
	cn := proposal(t, al.ask(chat, call("cancel_event", ids)))
	if field(cn, "Told it is cancelled") != "Bob <bob@example.test>: in Hearth (their calendar and a notification)" {
		t.Fatalf("cancel proposal %+v", cn.Fields)
	}
	if _, err := e.app.PIM.GetEvent(ctx, apu, cal, ev.URI, ""); err != nil {
		t.Fatal("cancelled before the yes")
	}
	al.decide(chat, cn, true)
	if _, err := e.app.PIM.GetEvent(ctx, apu, cal, ev.URI, ""); err == nil {
		t.Fatal("not cancelled")
	}

	// Bob may only read Alice's calendar (with its tasks) and book.
	ev2, _ := e.app.PIM.CreateEvent(ctx, apu, cal, pim.Event{Title: "Board review", Start: day + "T09:00:00", End: day + "T10:00:00", TimeZone: "UTC"})
	for _, c := range []pim.Collection{cal, books[0]} {
		if _, err := e.app.PIM.ShareWith(ctx, apu, c.ID, "user", boID, false); err != nil {
			t.Fatal(err)
		}
	}
	shared := []string{
		call("change_event", map[string]any{"calendar": cal.ID, "uri": ev2.URI, "title": "x"}),
		call("cancel_event", map[string]any{"calendar": cal.ID, "uri": ev2.URI}),
		call("complete_task", map[string]any{"list": cal.ID, "uri": tk.URI, "done": false}),
		call("save_contact", map[string]any{"book": books[0].ID, "uri": all[0].URI, "name": "x"}),
		call("save_contact", map[string]any{"book": books[0].ID, "name": "Bob's friend"}),
	}
	refused(t, bo, bchat, shared...)
	got := e.toolResults(bchat)
	for _, want := range []string{"you may only read the calendar", "you may only read the list", "you may only read the address book"} {
		if !strings.Contains(got, want) {
			t.Fatalf("bob's refusals lack %q:\n%s", want, got)
		}
	}
	// Carol has nothing of Alice's: refused, and nothing read.
	ctr := ca.ask(0, call("load_tools", map[string]any{"groups": []string{"pim_actions"}}))
	cchat := ctr.chat()
	refused(t, ca, cchat, shared...)
	refused(t, ca, cchat, call("invite_people", map[string]any{"calendar": cal.ID, "uri": ev2.URI, "people": []string{"bob@example.test"}}))
	for _, leak := range []string{"Board review", "Call Sam", "Zelda", "Planning"} {
		if strings.Contains(e.toolResults(cchat), leak) {
			t.Fatalf("carol's Copilot read %q:\n%s", leak, e.toolResults(cchat))
		}
	}
	if x, err := e.app.PIM.GetEvent(ctx, apu, cal, ev2.URI, ""); err != nil || x.Title != "Board review" {
		t.Fatalf("alice's event after the others: %+v %v", x, err)
	}
}

// TestCopilotDraftsSwitchedOff: a reply waiting to be drafted when the
// Copilot is switched off is let go, not tried again as a failure.
func TestCopilotDraftsSwitchedOff(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	_, id := e.person("alice")
	on := true
	if _, err := e.app.Copilot.SetPersonal(ctx, id, copilot.CopilotChange{DraftReplies: &on}); err != nil {
		t.Fatal(err)
	}
	job, _ := json.Marshal(map[string]any{"user": id, "account": 1, "email": "m1"})
	if err := e.app.Copilot.DraftReply(ctx, job); err == nil {
		t.Fatal("a reply drafted to mail that is not there")
	}
	if err := e.app.Copilot.SetAppOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Copilot.DraftReply(ctx, job); err != nil {
		t.Fatalf("with the Copilot off: %v", err)
	}
}

// TestCopilotMeetingsByMailbox: a person who organizes and is invited by
// their own mailbox's address, not their account's, changes, cancels and
// answers as themselves. A meeting cancelled on a calendar shared with
// another person is its owner's: the card says who is told.
func TestCopilotMeetingsByMailbox(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	_, boID := e.person("bob")
	ca, caID := e.person("carol")
	for id, mail := range map[int64]string{alID: "alice@example.test", boID: "bob@example.test", caID: "carol@example.test"} {
		if _, err := e.app.Users.UpdateProfile(ctx, id, "", mail); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
		VALUES ($1, 'jmap', 'password', 'https://mail.test', 'alice@box.test', '\x00', true)`, alID); err != nil {
		t.Fatal(err)
	}
	must(t, al.do("PUT", "/api/v1/me/timezone", map[string]string{"timeZone": "America/New_York"}), 200)
	apu, _ := e.app.PIM.UserByID(ctx, alID)
	bpu, _ := e.app.PIM.UserByID(ctx, boID)
	cal, err := e.app.PIM.DefaultCalendar(ctx, apu)
	if err != nil {
		t.Fatal(err)
	}
	bcal, err := e.app.PIM.DefaultCalendar(ctx, bpu)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Now().UTC().AddDate(0, 0, 2).Format("2006-01-02")
	meeting := func(u pim.User, c pim.Collection, title, guest string) pim.Event {
		t.Helper()
		ev, err := e.app.PIM.CreateEvent(ctx, u, c, pim.Event{Title: title, Start: day + "T15:00:00", End: day + "T16:00:00", TimeZone: "UTC",
			Attendees: []pim.Attendee{{Email: guest}}})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	ev := meeting(apu, cal, "Budget", "bob@example.test")
	if ev.Organizer == nil || ev.Organizer.Email != "alice@box.test" {
		t.Fatalf("organized as %+v", ev.Organizer)
	}
	ids := map[string]any{"calendar": cal.ID, "uri": ev.URI}
	chat := al.ask(0, call("load_tools", map[string]any{"groups": []string{"pim_actions"}})).chat()
	mv := proposal(t, al.ask(chat, call("change_event", map[string]any{"calendar": cal.ID, "uri": ev.URI, "title": "Budget, final"})))
	if got := decided(t, al.decide(chat, mv, true)); got.State != "done" {
		t.Fatalf("her own meeting not changed: %+v", got)
	}
	in := proposal(t, al.ask(chat, call("invite_people", map[string]any{"calendar": cal.ID, "uri": ev.URI, "people": []string{"alice@box.test", "carol@example.test"}})))
	if field(in, "Organizer") != "you (alice@box.test)" || strings.Contains(field(in, "Invited now"), "alice") {
		t.Fatalf("invite proposal %+v", in.Fields)
	}
	cn := proposal(t, al.ask(chat, call("cancel_event", ids)))
	if !strings.Contains(field(cn, "Told it is cancelled"), "bob@example.test: in Hearth") || field(cn, "Your invitation") != "" {
		t.Fatalf("cancel proposal %+v", cn.Fields)
	}

	// Invited by the mailbox's address, she answers.
	meeting(bpu, bcal, "Review", "alice@box.test")
	var copyOf pim.View
	eventually(t, "the invitation in alice's calendar", 10*time.Second, func() bool {
		vs, _ := e.app.PIM.Views(ctx, apu, []pim.Collection{cal}, time.Now(), time.Now().AddDate(0, 0, 4))
		for _, v := range vs {
			if v.Title == "Review" {
				copyOf = v
				return true
			}
		}
		return false
	})
	ans := proposal(t, al.ask(chat, call("answer_invitation", map[string]any{"calendar": copyOf.CalendarID, "uri": copyOf.URI, "answer": "accepted"})))
	if got := decided(t, al.decide(chat, ans, true)); got.State != "done" {
		t.Fatalf("not answered: %+v", got)
	}

	// Carol may write in Alice's calendar: what she cancels there is
	// Alice's meeting, for all its guests.
	if _, err := e.app.PIM.ShareWith(ctx, apu, cal.ID, "user", caID, true); err != nil {
		t.Fatal(err)
	}
	cchat := ca.ask(0, call("load_tools", map[string]any{"groups": []string{"pim_actions"}})).chat()
	cn = proposal(t, ca.ask(cchat, call("cancel_event", ids)))
	if !strings.Contains(field(cn, "Told it is cancelled"), "bob@example.test: in Hearth") || field(cn, "Your invitation") != "" {
		t.Fatalf("carol's cancel proposal %+v", cn.Fields)
	}

	// A task's due time is told in the person's zone.
	lists, _ := e.app.PIM.TaskLists(ctx, apu)
	title, due := "File the return", "2027-03-02T03:00:00Z"
	if _, err := e.app.PIM.CreateTask(ctx, apu, lists[0], pim.TaskEdit{Summary: &title, Due: &due}); err != nil {
		t.Fatal(err)
	}
	al.ask(chat, call("list_tasks", map[string]any{}))
	if got := e.toolResults(chat); !strings.Contains(got, "due Mon 1 Mar 2027, 22:00") {
		t.Fatalf("the task's due time: %s", got)
	}
}

// TestCopilotAllDayEvents: an event added for a day or for several is
// saved as all-day once confirmed, its last day included; one with a time
// is saved at that time; an all-day event moved keeps all its days, also
// where the clocks change in them.
func TestCopilotAllDayEvents(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	must(t, al.do("PUT", "/api/v1/me/timezone", map[string]string{"timeZone": "America/New_York"}), 200)
	apu, _ := e.app.PIM.UserByID(ctx, alID)
	cal, err := e.app.PIM.DefaultCalendar(ctx, apu)
	if err != nil {
		t.Fatal(err)
	}
	// named is the calendar's event of this title, wherever in the year
	// it is.
	named := func(title string) pim.Event {
		t.Helper()
		vs, err := e.app.PIM.Views(ctx, apu, []pim.Collection{cal}, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			if v.Title != title {
				continue
			}
			got, err := e.app.PIM.GetEvent(ctx, apu, cal, v.URI, "")
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		t.Fatalf("no event %q", title)
		return pim.Event{}
	}
	chat := al.ask(0, "hello").chat()
	for _, c := range []struct {
		title, start, end  string
		wantStart, wantEnd string
		allDay             bool
	}{
		{"Holiday", "2027-11-30", "", "2027-11-30", "2027-12-01", true},
		{"Conference", "2027-10-04", "2027-10-06", "2027-10-04", "2027-10-07", true},
		{"Dentist", "2027-11-30T14:00", "", "2027-11-30T14:00:00", "2027-11-30T15:00:00", false},
	} {
		args := map[string]any{"title": c.title, "start": c.start}
		if c.end != "" {
			args["end"] = c.end
		}
		if got := decided(t, al.decide(chat, proposal(t, al.ask(chat, call("create_event", args))), true)); got.State != "done" {
			t.Fatalf("%s: %+v", c.title, got)
		}
		if g := named(c.title); g.AllDay != c.allDay || g.Start != c.wantStart || g.End != c.wantEnd {
			t.Errorf("%s saved as %+v", c.title, g)
		}
	}

	// The clocks go back on 7 November 2027, inside the days moved to.
	mv := proposal(t, al.ask(chat, call("change_event", map[string]any{"calendar": cal.ID, "uri": named("Conference").URI, "start": "2027-11-06"})))
	if got := decided(t, al.decide(chat, mv, true)); got.State != "done" {
		t.Fatalf("move: %+v", got)
	}
	if g := named("Conference"); !g.AllDay || g.Start != "2027-11-06" || g.End != "2027-11-09" {
		t.Errorf("moved to %+v", g)
	}
}

// TestCopilotNotesActions: a new page in a notebook's section and text
// added to a page, each after the yes (the card shows the text as it is
// written; an addition over a change made meanwhile refused); a page
// with no notebook named goes into the default folder, made at the yes. Bob may
// only read Alice's notebook; Carol has none of it.
func TestCopilotNotesActions(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	ca, _ := e.person("carol")
	alu := files.User{ID: alID, Username: "alice"}
	nb, err := e.app.Notes.CreateNotebook(ctx, alu, "Work")
	if err != nil {
		t.Fatal(err)
	}
	pages := func() []string {
		ps, _ := e.app.Notes.Pages(ctx, alu, nb.Sections[0].ID)
		var out []string
		for _, p := range ps {
			out = append(out, p.Title)
		}
		return out
	}
	text := func(p string) string {
		rc, _, err := e.app.Files.Read(ctx, alu, p, 0, -1)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		defer rc.Close()
		b, _ := io.ReadAll(rc)
		return string(b)
	}

	tr := al.ask(0, call("create_note_page", map[string]any{"notebook": "Work", "title": "Ideas", "markdown": "# Ideas\n\n* first\n* second"}))
	chat := tr.chat()
	np := proposal(t, tr)
	if field(np, "Notebook") != "Work" || field(np, "Section") != nb.Sections[0].Name || field(np, "Text") != "# Ideas\n\n- first\n- second" {
		t.Fatalf("page proposal %+v", np.Fields)
	}
	if len(pages()) != 0 {
		t.Fatal("written before the yes")
	}
	if got := decided(t, al.decide(chat, np, true)); got.State != "done" || !strings.HasPrefix(got.Link, "/notes/p/") {
		t.Fatalf("page: %+v", got)
	}
	if !slices.Equal(pages(), []string{"Ideas"}) {
		t.Fatalf("pages %v", pages())
	}
	page := "/Notebooks/Work/" + nb.Sections[0].Name + "/Ideas.md"

	// No notebook named: the default folder, as a page made outside a
	// folder in Notes (decisions.md, 2026-12-09), never Work's first
	// section. Proposed while there is none, nothing is made before the
	// yes; the run makes it, and the next page finds it.
	dp := proposal(t, al.ask(chat, call("create_note_page", map[string]any{"title": "Errand", "markdown": "Buy stamps"})))
	if field(dp, "Notebook") != "Notes" || field(dp, "Section") != "Notes" {
		t.Fatalf("default page proposal %+v", dp.Fields)
	}
	if _, err := e.app.Files.Stat(ctx, alu, "/Notebooks/Notes"); err == nil {
		t.Fatal("the default folder was made before the yes")
	}
	if got := decided(t, al.decide(chat, dp, true)); got.State != "done" {
		t.Fatalf("default page: %+v", got)
	}
	if got := text("/Notebooks/Notes/Notes/Errand.md"); !strings.Contains(got, "Buy stamps") {
		t.Fatalf("the page in the default folder: %q", got)
	}
	dp = proposal(t, al.ask(chat, call("create_note_page", map[string]any{"title": "Errand two", "markdown": "Post them"})))
	al.decide(chat, dp, true)
	if got := text("/Notebooks/Notes/Notes/Errand two.md"); !strings.Contains(got, "Post them") {
		t.Fatalf("the second page in the default folder: %q", got)
	}
	if !slices.Equal(pages(), []string{"Ideas"}) {
		t.Fatalf("Work's first section after the default pages: %v", pages())
	}

	ap := proposal(t, al.ask(chat, call("append_note_page", map[string]any{"path": page, "markdown": "Third idea, from the chat."})))
	if field(ap, "Added at the end") != "Third idea, from the chat." || field(ap, "Page") != "Ideas" {
		t.Fatalf("append proposal %+v", ap.Fields)
	}
	if strings.Contains(text(page), "Third") {
		t.Fatal("added before the yes")
	}
	al.decide(chat, ap, true)
	if got := text(page); !strings.HasSuffix(got, "- second\n\nThird idea, from the chat.\n") {
		t.Fatalf("page after the addition %q", got)
	}
	// Proposed, then the page changed: refused, the change kept.
	ap = proposal(t, al.ask(chat, call("append_note_page", map[string]any{"path": page, "markdown": "Late"})))
	upload(t, al, page, text(page)+"\nTyped meanwhile.\n")
	if got := decided(t, al.decide(chat, ap, true)); got.State != "failed" || !strings.Contains(got.Result, "changed after this was proposed") {
		t.Fatalf("an addition over a change: %+v", got)
	}
	if strings.Contains(text(page), "Late") {
		t.Fatal("written over the change")
	}

	// Bob may only read the notebook.
	shareTo(t, al, map[string]any{"path": "/Notebooks/Work", "type": "user", "withId": boID, "permissions": 1})
	btr := bo.ask(0, call("load_tools", map[string]any{"groups": []string{"notes_actions"}}))
	bchat := btr.chat()
	refused(t, bo, bchat,
		call("create_note_page", map[string]any{"notebook": "Work", "title": "Bob's", "markdown": "x"}),
		call("append_note_page", map[string]any{"path": "/Work/" + nb.Sections[0].Name + "/Ideas.md", "markdown": "bob was here"}))
	if got := e.toolResults(bchat); !strings.Contains(got, "you may only read the notebook Work") || !strings.Contains(got, "you may only read the page Ideas") {
		t.Fatalf("bob's refusals: %s", got)
	}
	// Carol: not hers, nothing read.
	ctr := ca.ask(0, call("load_tools", map[string]any{"groups": []string{"notes_actions"}}))
	cchat := ctr.chat()
	refused(t, ca, cchat,
		call("append_note_page", map[string]any{"path": page, "markdown": "carol"}),
		call("create_note_page", map[string]any{"notebook": "Work", "title": "Carol's", "markdown": "x"}))
	if got := e.toolResults(cchat); strings.Contains(got, "idea") || !strings.Contains(got, "there is no "+page) {
		t.Fatalf("carol's results: %s", got)
	}
}

// pdfCopilotEnv is the Copilot with the PDF engine (skipped without it).
func pdfCopilotEnv(t *testing.T) *copilotEnv {
	t.Helper()
	engine := os.Getenv("TEST_PDF_ENGINE")
	if engine == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	return newCopilotEnv(t, func(c *config.Config) {
		c.PDF = config.PDF{Engine: engine, Limiter: jailtest.Program(t), Workers: 2, Timeout: 2 * time.Minute, MemoryMB: 2048}
	})
}

// TestCopilotPDFActions: a form's fields read with the text beside
// them, filled in after the yes as a new version (a value its field does
// not take refused); a PDF sent for signing with the places found on
// it, after the yes, and refused where none are found. Bob may only read
// Alice's form; Carol has none of it.
func TestCopilotPDFActions(t *testing.T) {
	e := pdfCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	ca, _ := e.person("carol")
	alu := files.User{ID: alID, Username: "alice"}
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Forms"}), 201)
	id := newPDF(t, al, "/Forms", "Order", "Order form")
	if _, err := e.app.PDFTools.Edit(ctx, alu, id, "", []pdfops.PDFOp{
		{Op: "add_text", Page: 1, Point: []float64{72, 410}, Text: "Full name"},
		{Op: "add_field", Page: 1, Rect: []float64{200, 395, 420, 425}, Type: "text", Name: "fullname"},
		{Op: "add_text", Page: 1, Point: []float64{72, 470}, Text: "I agree"},
		{Op: "add_field", Page: 1, Rect: []float64{200, 460, 216, 476}, Type: "checkbox", Name: "agree"},
		{Op: "add_field", Page: 1, Rect: []float64{200, 520, 320, 540}, Type: "combo", Name: "colour", Options: []string{"Red", "Blue"}},
	}, false); err != nil {
		t.Fatal(err)
	}
	form := func() map[string]string {
		f, err := e.app.PDFTools.FormFields(ctx, alu, id)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, x := range f.Fields {
			out[x.Name] = x.Label + "=" + string(x.Value)
		}
		return out
	}
	if f := form(); f["fullname"] != "Full name=null" || f["agree"] != "I agree=false" {
		t.Fatalf("the fields' labels: %v", f)
	}

	tr := al.ask(0, call("read_pdf_form", map[string]any{"path": "/Forms/Order.pdf"}))
	chat := tr.chat()
	if got := e.toolResults(chat); !strings.Contains(got, `"fullname" (text, page 1) beside: "Full name"`) || !strings.Contains(got, "options Red | Blue") {
		t.Fatalf("read_pdf_form: %s", got)
	}
	refused(t, al, chat, call("fill_pdf_form", map[string]any{"path": "/Forms/Order.pdf", "values": map[string]any{"colour": "Green"}}))
	if !strings.Contains(e.toolResults(chat), `"colour" takes one of: Red | Blue`) {
		t.Fatalf("a value not offered: %s", e.toolResults(chat))
	}
	before := form()
	fl := proposal(t, al.ask(chat, call("fill_pdf_form", map[string]any{"path": "/Forms/Order.pdf",
		"values": map[string]any{"fullname": "Ada Lovelace", "agree": true, "colour": "Blue"}})))
	if field(fl, "Full name (fullname)") != "(empty)\n→ Ada Lovelace" || field(fl, "I agree (agree)") != "not checked\n→ checked" || field(fl, "colour") != "(empty)\n→ Blue" {
		t.Fatalf("fill proposal %+v", fl.Fields)
	}
	if got := form(); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatalf("filled before the yes: %v", got)
	}
	if got := decided(t, al.decide(chat, fl, true)); got.State != "done" {
		t.Fatalf("fill: %+v", got)
	}
	if got := form(); got["fullname"] != `Full name="Ada Lovelace"` || got["agree"] != "I agree=true" || got["colour"] != `="Blue"` {
		t.Fatalf("filled form %v", got)
	}
	if vs, err := e.app.Files.Versions(ctx, alu, "/Forms/Order.pdf"); err != nil || len(vs) == 0 {
		t.Fatalf("no version kept: %v %v", vs, err)
	}

	// Signing: the flat form's place to sign, for Bob, after the yes.
	flat, err := os.ReadFile("../pdfdetect/testdata/cia-foia-cert-identity.pdf")
	if err != nil {
		t.Fatal(err)
	}
	uploadPDF(t, al, "/Forms/foia.pdf", flat)
	requests := func() int {
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM sign_requests`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sg := proposal(t, al.ask(chat, call("request_signatures", map[string]any{"path": "/Forms/foia.pdf", "signers": []map[string]any{{"username": "bob"}},
		"message": "Please sign"})))
	if s := field(sg, "Signer 1"); !strings.Contains(s, "bob (bob), signs in with their account") || !strings.Contains(s, "signature") ||
		field(sg, "Message") != "Please sign" || field(sg, "Order") != "all at once" {
		t.Fatalf("signing proposal %+v", sg.Fields)
	}
	if requests() != 0 {
		t.Fatal("sent before the yes")
	}
	if got := decided(t, al.decide(chat, sg, true)); got.State != "done" || !strings.HasPrefix(got.Link, "/pdf/signing/requests/") {
		t.Fatalf("signing: %+v", got)
	}
	if requests() != 1 {
		t.Fatal("no request")
	}
	// A letter has no place to sign: refused, saying so.
	newPDF(t, al, "/Forms", "Letter", "Dear Ada,\nThank you.")
	refused(t, al, chat, call("request_signatures", map[string]any{"path": "/Forms/Letter.pdf", "signers": []map[string]any{{"username": "bob"}}}))
	if !strings.Contains(e.toolResults(chat), "no places to sign were found on Letter.pdf") {
		t.Fatalf("the letter: %s", e.toolResults(chat))
	}

	// Bob may only read the form.
	shareTo(t, al, map[string]any{"path": "/Forms/Order.pdf", "type": "user", "withId": boID, "permissions": 1})
	btr := bo.ask(0, call("load_tools", map[string]any{"groups": []string{"pdf_actions"}}))
	bchat := btr.chat()
	refused(t, bo, bchat, call("fill_pdf_form", map[string]any{"path": "/Order.pdf", "values": map[string]any{"fullname": "Bob"}}))
	if !strings.Contains(e.toolResults(bchat), "you may not change Order.pdf") {
		t.Fatalf("bob's refusal: %s", e.toolResults(bchat))
	}
	// Carol: nothing of Alice's.
	ctr := ca.ask(0, call("load_tools", map[string]any{"groups": []string{"pdf_actions"}}))
	cchat := ctr.chat()
	refused(t, ca, cchat,
		call("fill_pdf_form", map[string]any{"path": "/Forms/Order.pdf", "values": map[string]any{"fullname": "Carol"}}),
		call("request_signatures", map[string]any{"path": "/Forms/foia.pdf", "signers": []map[string]any{{"username": "bob"}}}))
	ca.ask(cchat, call("read_pdf_form", map[string]any{"path": "/Forms/Order.pdf"}))
	if got := e.toolResults(cchat); strings.Contains(got, "Ada") || strings.Contains(got, "fullname") {
		t.Fatalf("carol's Copilot read the form: %s", got)
	}
	if requests() != 1 || form()["fullname"] != `Full name="Ada Lovelace"` {
		t.Fatal("the others changed something")
	}
}

// TestCopilotNothingWithoutConfirmS6b: every S6b action, called with
// arguments it would run with, only proposes: events, tasks, contacts,
// note pages and their files are the same before any yes, passed-over
// proposals never run, and the last, declined, changes nothing either.
func TestCopilotNothingWithoutConfirmS6b(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	_, boID := e.person("bob")
	for id, mail := range map[int64]string{alID: "alice@example.test", boID: "bob@example.test"} {
		if _, err := e.app.Users.UpdateProfile(ctx, id, "", mail); err != nil {
			t.Fatal(err)
		}
	}
	alu := files.User{ID: alID, Username: "alice"}
	apu, _ := e.app.PIM.UserByID(ctx, alID)
	cal, _ := e.app.PIM.DefaultCalendar(ctx, apu)
	day := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	ev, _ := e.app.PIM.CreateEvent(ctx, apu, cal, pim.Event{Title: "Planning", Start: day + "T10:00:00", End: day + "T11:00:00", TimeZone: "UTC"})
	lists, _ := e.app.PIM.TaskLists(ctx, apu)
	title := "Call Sam"
	tk, _ := e.app.PIM.CreateTask(ctx, apu, lists[0], pim.TaskEdit{Summary: &title})
	books, _ := e.app.PIM.Collections(ctx, apu, pim.KindAddressBook)
	ct, _ := e.app.PIM.CreateContact(ctx, apu, books[0], pim.Contact{FN: "Zelda Quill"})
	nb, err := e.app.Notes.CreateNotebook(ctx, alu, "Work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Notes.CreatePage(ctx, alu, nb.Sections[0].ID, notes.NewNotePage{Title: "Ideas"}); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var b strings.Builder
		for _, q := range []string{
			`SELECT count(*)::text || ' ' || coalesce(string_agg(uri || ':' || etag, ',' ORDER BY id),'') FROM pim_objects`,
			`SELECT count(*)::text || ' ' || coalesce(string_agg(name || ':' || etag, ',' ORDER BY id),'') FROM fs_entries`,
			`SELECT count(*)::text FROM pim_inbox`,
			`SELECT count(*)::text FROM sign_requests`,
		} {
			var s string
			if err := e.app.Pool.QueryRow(ctx, q).Scan(&s); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			b.WriteString(s + "\n")
		}
		return b.String()
	}
	tr := al.ask(0, call("load_tools", map[string]any{"groups": []string{"pim_actions", "notes_actions"}}))
	chat := tr.chat()
	before := snapshot()
	evIDs := map[string]any{"calendar": cal.ID, "uri": ev.URI}
	calls := []string{
		call("change_event", map[string]any{"calendar": cal.ID, "uri": ev.URI, "title": "Moved", "start": day + "T15:00"}),
		call("invite_people", map[string]any{"calendar": cal.ID, "uri": ev.URI, "people": []string{"bob@example.test"}}),
		call("cancel_event", evIDs),
		call("change_task", map[string]any{"list": lists[0].ID, "uri": tk.URI, "title": "Call Sam back"}),
		call("complete_task", map[string]any{"list": lists[0].ID, "uri": tk.URI}),
		call("save_contact", map[string]any{"book": books[0].ID, "uri": ct.URI, "phones": []string{"123"}}),
		call("save_contact", map[string]any{"name": "New Person"}),
		call("create_note_page", map[string]any{"title": "Plans", "markdown": "text"}),
		call("append_note_page", map[string]any{"path": "/Notebooks/Work/" + nb.Sections[0].Name + "/Ideas.md", "markdown": "more"}),
	}
	var pending []*copilot.ActionView
	for _, cl := range calls {
		pending = append(pending, proposal(t, al.ask(chat, cl)))
	}
	if got := snapshot(); got != before {
		t.Fatalf("something changed before any yes:\n%s\n%s", before, got)
	}
	for _, a := range pending[:len(pending)-1] {
		if tr := al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(a.ID), map[string]bool{"run": true}); tr.status != 404 {
			t.Fatalf("a passed-over %s could run: %d", a.Tool, tr.status)
		}
	}
	al.decide(chat, pending[len(pending)-1], false)
	if got := snapshot(); got != before {
		t.Fatalf("something changed after a no:\n%s\n%s", before, got)
	}
}
