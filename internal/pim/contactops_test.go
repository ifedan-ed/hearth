package pim_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

func (e *env) book(u pim.User) pim.Collection {
	e.t.Helper()
	bs, err := e.p.Collections(e.ctx, u, pim.KindAddressBook)
	if err != nil || len(bs) == 0 {
		e.t.Fatal(bs, err)
	}
	return bs[0]
}

// Contacts through the model: create, edit with an etag, groups,
// duplicates and merging, import and export, copying between books.
func TestContactOps(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	b := e.book(a)
	g, err := e.p.CreateContact(e.ctx, a, b, pim.Contact{Name: pim.ContactName{Given: "Grace", Family: "Hopper"},
		Emails: []pim.Typed{{Type: "work", Value: "grace@navy.example"}}, Groups: []string{"Navy"}})
	if err != nil || g.FN != "Grace Hopper" || g.Version != "4.0" {
		t.Fatalf("%+v %v", g, err)
	}
	g.Title = "Admiral"
	if _, err := e.p.UpdateContact(e.ctx, a, b, g.URI, "stale", g); !errors.Is(err, pim.ErrPrecondition) {
		t.Fatalf("stale etag: %v", err)
	}
	g2, err := e.p.UpdateContact(e.ctx, a, b, g.URI, g.ETag, g)
	if err != nil || g2.Title != "Admiral" {
		t.Fatal(err)
	}

	// Import: a 3.0 card, a 2.1 one, one without UID, one broken; then the
	// same file again updates instead of adding.
	file := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:imp-1\r\nFN:Grace B. Hopper\r\nN:Hopper;Grace;B.;;\r\nTEL;TYPE=CELL:+1 555 0100\r\nEMAIL:GRACE@navy.example\r\nCATEGORIES:Navy,Pioneers\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:2.1\r\nN:Lovelace;Ada\r\nTEL;HOME:020 7946 0001\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:4.0\r\nFN:No Uid\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:4.0\r\nUID:x\r\nFN:Bad\r\nBDAY\r\nEND:VCARD\r\n"
	res, err := e.p.ImportVCards(e.ctx, a, b, []byte(file))
	if err == nil {
		t.Fatalf("a broken line is refused for the file: %+v", res)
	}
	file = strings.Replace(file, "BDAY\r\n", "", 1)
	res, err = e.p.ImportVCards(e.ctx, a, b, []byte(file))
	if err != nil || res.Created != 4 || len(res.Failed) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	res, _ = e.p.ImportVCards(e.ctx, a, b, []byte(file))
	if res.Updated != 2 || res.Created != 2 { // the two without UIDs get new ones each time
		t.Fatalf("again: %+v", res)
	}
	all, _ := e.p.ContactSummaries(e.ctx, a, []pim.Collection{b})
	if len(all) != 7 {
		t.Fatalf("%d contacts", len(all))
	}

	// Duplicates: Grace twice (email), Ada... once only; "No Uid" twice.
	sets, err := e.p.Duplicates(e.ctx, a, []pim.Collection{b})
	if err != nil {
		t.Fatal(err)
	}
	var grace *pim.DuplicateSet
	for i, s := range sets {
		for _, c := range s.Contacts {
			if strings.Contains(c.FN, "Hopper") {
				grace = &sets[i]
			}
		}
	}
	if grace == nil || len(grace.Contacts) != 2 || grace.Reasons[0] != "email" {
		t.Fatalf("%+v", sets)
	}
	colls := map[int64]pim.Collection{b.ID: b}
	refs := []pim.ContactRef{{Book: b.ID, URI: grace.Contacts[0].URI}, {Book: b.ID, URI: grace.Contacts[1].URI}}
	m, err := e.p.MergeContacts(e.ctx, a, colls, refs)
	if err != nil || len(m.Emails) != 1 || len(m.Phones) != 1 || len(m.Groups) != 2 {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := e.p.Contact(e.ctx, a, b, refs[1].URI); !errors.Is(err, pim.ErrNotFound) && refs[1].URI != m.URI {
		t.Fatalf("the merged-away card is still there: %v", err)
	}

	// Groups: rename across cards, then take one out.
	n, err := e.p.RenameGroup(e.ctx, a, []pim.Collection{b}, "navy", "US Navy")
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	gs, _ := e.p.Groups(e.ctx, a, []pim.Collection{b})
	names := []string{}
	for _, g := range gs {
		names = append(names, g.Name)
	}
	if strings.Join(names, ",") != "Pioneers,US Navy" {
		t.Fatalf("%v", names)
	}

	// Export, and a copy into a second book.
	out, err := e.p.ExportVCards(e.ctx, a, b, nil)
	if err != nil || strings.Count(string(out), "BEGIN:VCARD") != 6 {
		t.Fatalf("%v %d", err, strings.Count(string(out), "BEGIN:VCARD"))
	}
	other, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindAddressBook, Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	cp, err := e.p.CopyContact(e.ctx, a, b, m.URI, other, false)
	if err != nil || cp.FN != m.FN || cp.Book != other.ID {
		t.Fatalf("%+v %v", cp, err)
	}
	mv, err := e.p.CopyContact(e.ctx, a, b, m.URI, other, true)
	if err == nil {
		t.Fatalf("moving onto a book that has the UID: %+v", mv)
	}
}

func task(t *testing.T, ts []pim.Task, summary string) pim.Task {
	t.Helper()
	for _, x := range ts {
		if x.Summary == summary {
			return x
		}
	}
	t.Fatalf("no task %q", summary)
	return pim.Task{}
}

func str(s string) *string { return &s }

// Tasks: subtasks, completing with children, repeating tasks moving on,
// and loops refused. The clock is fixed the day before the repeating
// task is first due: completing one moves it to its next date after
// now, so with the real clock the dates below held only until they
// passed (it failed from 2026-12-08).
func TestTasks(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	e := newEnvAt(t, func() time.Time { return now })
	a := e.user("ada")
	l := e.cal(a, pim.DefaultCalendar)
	p, err := e.p.CreateTask(e.ctx, a, l, pim.TaskEdit{Summary: str("Move house"), Due: str("2026-12-01")})
	if err != nil {
		t.Fatal(err)
	}
	c1, _ := e.p.CreateTask(e.ctx, a, l, pim.TaskEdit{Summary: str("Pack books"), Parent: &p.UID})
	c2, _ := e.p.CreateTask(e.ctx, a, l, pim.TaskEdit{Summary: str("Book van"), Parent: &p.UID, Priority: ptr(1)})
	if _, err := e.p.UpdateTask(e.ctx, a, l, p.URI, "", pim.TaskEdit{Parent: &c1.UID}); err == nil {
		t.Fatal("a task under its own subtask")
	}
	changed, err := e.p.CompleteTask(e.ctx, a, l, p.URI, "", true, true)
	if err != nil || len(changed) != 3 {
		t.Fatalf("%d %v", len(changed), err)
	}
	ts, _ := e.p.Tasks(e.ctx, a, []pim.Collection{l})
	for _, x := range ts {
		if x.Status != pim.TaskCompleted || x.Completed == nil || x.Percent != 100 {
			t.Fatalf("%+v", x)
		}
	}
	if task(t, ts, "Book van").Priority != 1 || task(t, ts, "Pack books").Parent != p.UID {
		t.Fatal("fields lost")
	}
	_ = c2

	// Weekly, three times: completing moves it a week on; the third
	// completion ends it.
	r, err := e.p.CreateTask(e.ctx, a, l, pim.TaskEdit{Summary: str("Water plants"), Due: str("2026-12-01T09:00:00Z"), RRule: str("FREQ=WEEKLY;COUNT=3")})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"2026-12-08T09:00:00Z", "2026-12-15T09:00:00Z"} {
		ch, err := e.p.CompleteTask(e.ctx, a, l, r.URI, "", true, false)
		if err != nil || ch[0].Due != want || ch[0].Status != pim.TaskNeedsAction {
			t.Fatalf("%d: %+v %v", i, ch, err)
		}
	}
	ch, _ := e.p.CompleteTask(e.ctx, a, l, r.URI, "", true, false)
	if ch[0].Status != pim.TaskCompleted || ch[0].Due != "2026-12-15T09:00:00Z" {
		t.Fatalf("the last one: %+v", ch[0])
	}

	// Completed late, it skips the dates already past: three weeks on,
	// the next date after now, not the week after the one it had.
	late, err := e.p.CreateTask(e.ctx, a, l, pim.TaskEdit{Summary: str("Bins out"), Due: str("2026-12-01T09:00:00Z"), RRule: str("FREQ=WEEKLY")})
	if err != nil {
		t.Fatal(err)
	}
	now = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if ch, err := e.p.CompleteTask(e.ctx, a, l, late.URI, "", true, false); err != nil || ch[0].Due != "2026-12-22T09:00:00Z" || ch[0].Status != pim.TaskNeedsAction {
		t.Fatalf("completed late: %+v %v", ch, err)
	}

	// Without its last date a task repeats no more, and can be done; so can
	// one another program stored with a rule and no date.
	undated, err := e.p.UpdateTask(e.ctx, a, l, late.URI, "", pim.TaskEdit{Due: str("")})
	if err != nil || undated.RRule != "" {
		t.Fatalf("no due date: %+v %v", undated, err)
	}
	if _, _, err := e.p.PutObject(e.ctx, a, l, "rule.ics", []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nBEGIN:VTODO\r\nUID:rule\r\nDTSTAMP:20260101T000000Z\r\nSUMMARY:Rule\r\nRRULE:FREQ=DAILY\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"), pim.Put{Origin: "dav"}); err != nil {
		t.Fatal(err)
	}
	if ch, err := e.p.CompleteTask(e.ctx, a, l, "rule.ics", "", true, false); err != nil || ch[0].Status != pim.TaskCompleted {
		t.Fatalf("a rule without a date: %+v %v", ch, err)
	}

	// Deleting a parent lifts its subtasks; moving takes subtasks along.
	other, _ := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Chores", Components: []string{pim.CompTodo}})
	if _, err := e.p.MoveTask(e.ctx, a, l, p.URI, other); err != nil {
		t.Fatal(err)
	}
	ts, _ = e.p.Tasks(e.ctx, a, []pim.Collection{other})
	if len(ts) != 3 {
		t.Fatalf("%d moved", len(ts))
	}
	moved := task(t, ts, "Move house")
	// Changed meanwhile, it is not deleted and keeps its subtasks.
	for _, children := range []bool{true, false} {
		if err := e.p.DeleteTask(e.ctx, a, other, moved.URI, "stale", children); !errors.Is(err, pim.ErrPrecondition) {
			t.Fatalf("a stale etag: %v", err)
		}
		if ts, _ = e.p.Tasks(e.ctx, a, []pim.Collection{other}); len(ts) != 3 || task(t, ts, "Pack books").Parent != moved.UID {
			t.Fatalf("its subtasks were touched: %+v", ts)
		}
	}
	if err := e.p.DeleteTask(e.ctx, a, other, moved.URI, "", false); err != nil {
		t.Fatal(err)
	}
	ts, _ = e.p.Tasks(e.ctx, a, []pim.Collection{other})
	if len(ts) != 2 || ts[0].Parent != "" || ts[1].Parent != "" {
		t.Fatalf("%+v", ts)
	}
}

func ptr(i int) *int { return &i }

// Removing a group takes it off the person's own cards; one in a book
// shared to read stays, and does not stop the rest.
func TestRemoveGroupPastASharedBook(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("ada"), e.user("bob")
	shared, own := e.book(a), e.book(b)
	if _, err := e.p.ShareWith(e.ctx, a, shared.ID, "user", b.ID, false); err != nil {
		t.Fatal(err)
	}
	m := pim.Contact{Name: pim.ContactName{Given: "Grace"}, Groups: []string{"Navy"}}
	theirs, err := e.p.CreateContact(e.ctx, a, shared, m)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := e.p.CreateContact(e.ctx, b, own, m)
	if err != nil {
		t.Fatal(err)
	}
	read, err := e.p.Collection(e.ctx, b, shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	n, err := e.p.SetGroupMembers(e.ctx, b, map[int64]pim.Collection{read.ID: read, own.ID: own},
		[]pim.ContactRef{{Book: read.ID, URI: theirs.URI}, {Book: own.ID, URI: mine.URI}}, "Navy", false)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if got, err := e.p.Contact(e.ctx, b, own, mine.URI); err != nil || len(got.Groups) != 0 {
		t.Fatal(got.Groups, err)
	}
}
