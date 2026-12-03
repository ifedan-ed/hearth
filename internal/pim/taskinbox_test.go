package pim_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// ownTaskLists names the person's own task lists, in id order.
func (e *env) ownTaskLists(u pim.User) []string {
	e.t.Helper()
	rows, err := e.q.OwnCollections(e.ctx, u.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		for _, c := range r.Components {
			if c == pim.CompTodo {
				out = append(out, r.Name)
			}
		}
	}
	return out
}

// The Inbox is made on the first listing, once, as a list holding tasks
// only; it is the default for a task with no list.
func TestInboxMadeOnFirstNeed(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	if _, err := e.q.TaskPrefs(e.ctx, a.ID); err == nil {
		t.Fatal("prefs before any need")
	}
	lists, err := e.p.TaskLists(e.ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	var inbox pim.Collection
	for _, l := range lists {
		if l.Name == pim.InboxName {
			inbox = l
		}
	}
	if inbox.ID == 0 || len(inbox.Components) != 1 || inbox.Components[0] != pim.CompTodo || !inbox.Writable || inbox.URI != "tasks-inbox" {
		t.Fatalf("inbox: %+v", inbox)
	}
	// Listed again: still one.
	if _, err := e.p.Collections(e.ctx, a, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.ownTaskLists(a); strings.Join(got, ",") != "Personal,Inbox" {
		t.Fatalf("lists %v", got)
	}
	def, err := e.p.DefaultTaskList(e.ctx, a)
	if err != nil || def.ID != inbox.ID {
		t.Fatalf("default %+v %v", def, err)
	}
	// A guest gets none.
	g := pim.User{ID: a.ID, Username: "ada", Guest: true}
	if _, err := e.p.TaskInbox(e.ctx, g); err == nil {
		t.Fatal("a guest's inbox")
	}
}

// A list the person already called Inbox is taken, not doubled.
func TestInboxReusesAListNamedInbox(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	// Made before the account's first listing (as an import would).
	own, err := e.q.CreateCollection(e.ctx, store.CreateCollectionParams{OwnerID: a.ID, Kind: pim.KindCalendar, Uri: "ab12-reminders",
		Name: "inbox", Components: []string{pim.CompTodo}})
	if err != nil {
		t.Fatal(err)
	}
	in, err := e.p.TaskInbox(e.ctx, a)
	if err != nil || in.ID != own.ID {
		t.Fatalf("%+v %v", in, err)
	}
	if got := e.ownTaskLists(a); len(got) != 1 {
		t.Fatalf("lists %v", got)
	}
}

// Twenty requests at once on a new account make one Inbox.
func TestInboxConcurrent(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	var wg sync.WaitGroup
	ids := make([]int64, 20)
	errs := make([]error, 20)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var c pim.Collection
			if i%2 == 0 {
				c, errs[i] = e.p.TaskInbox(context.Background(), a)
			} else {
				c, errs[i] = e.p.DefaultTaskList(context.Background(), a)
			}
			ids[i] = c.ID
		}(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("%d: %d %v (first %d)", i, ids[i], errs[i], ids[0])
		}
	}
	n := 0
	for _, name := range e.ownTaskLists(a) {
		if name == pim.InboxName {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d inboxes", n)
	}
}

// The default list: chosen, refused when tasks cannot go there, back to
// the Inbox when the chosen list is deleted, and a deleted Inbox made
// again when a task needs it, but not by a listing. Lists of tasks only
// may be deleted; the last calendar with events stays.
func TestDefaultTaskList(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("ada"), e.user("bob")
	personal, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Errands", Components: []string{pim.CompTodo}})
	if err != nil {
		t.Fatal(err)
	}
	set, err := e.p.SetDefaultTaskList(e.ctx, a, personal.ID)
	if err != nil || set.DefaultList != personal.ID || set.Chosen != personal.ID || set.Inbox == 0 {
		t.Fatalf("%+v %v", set, err)
	}
	if d, _ := e.p.DefaultTaskList(e.ctx, a); d.ID != personal.ID {
		t.Fatalf("default %d", d.ID)
	}
	// Someone else's list, or an address book, is refused.
	if _, err := e.p.SetDefaultTaskList(e.ctx, a, e.cal(b, pim.DefaultCalendar).ID); err == nil {
		t.Fatal("another's list taken")
	}
	books, _ := e.p.Collections(e.ctx, a, pim.KindAddressBook)
	if _, err := e.p.SetDefaultTaskList(e.ctx, a, books[0].ID); err == nil {
		t.Fatal("an address book taken")
	}
	// The chosen list deleted: the Inbox again.
	if err := e.p.DeleteCollection(e.ctx, a, personal.ID); err != nil {
		t.Fatal(err)
	}
	d, err := e.p.DefaultTaskList(e.ctx, a)
	if err != nil || d.ID != set.Inbox {
		t.Fatalf("after delete: %+v %v", d, err)
	}
	// The Inbox deleted: a listing leaves it gone; a task needing a place
	// makes it again.
	if err := e.p.DeleteCollection(e.ctx, a, set.Inbox); err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.Collections(e.ctx, a, ""); err != nil {
		t.Fatal(err)
	}
	for _, n := range e.ownTaskLists(a) {
		if n == pim.InboxName {
			t.Fatal("a listing made the deleted Inbox again")
		}
	}
	if err := e.p.DeleteCollection(e.ctx, a, e.cal(a, pim.DefaultCalendar).ID); !errors.Is(err, pim.ErrLastOne) {
		t.Fatalf("the last calendar with events: %v", err)
	}
	d, err = e.p.DefaultTaskList(e.ctx, a)
	if err != nil || d.Name != pim.InboxName || d.ID == set.Inbox {
		t.Fatalf("made again: %+v %v", d, err)
	}
	if _, err := e.p.CreateTask(e.ctx, a, d, pim.TaskEdit{Summary: str("Water the plants")}); err != nil {
		t.Fatal(err)
	}
}

// An Inbox made first (a task needed a place before anything was listed)
// does not stand in for the account's calendar: Personal is still made.
func TestInboxFirstThenPersonal(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	if _, err := e.p.DefaultTaskList(e.ctx, a); err != nil {
		t.Fatal(err)
	}
	c, err := e.p.DefaultCalendar(e.ctx, a)
	if err != nil || c.URI != pim.DefaultCalendar || !c.Has(pim.CompEvent) {
		t.Fatalf("%+v %v", c, err)
	}
}
