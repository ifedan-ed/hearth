package pim_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// Tasks stored by other programs can be their own parents, alone or in a
// circle. The list shows each of a circle as a top-level task, and
// completing, deleting and moving one ends and leaves the others alone.
func TestTasksThatAreTheirOwnParents(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	list := func(name string) pim.Collection {
		t.Helper()
		c, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: name, Components: []string{pim.CompTodo}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// put stores tasks as "uid<parent", as a phone or an import does.
	put := func(l pim.Collection, tasks ...string) {
		t.Helper()
		for _, x := range tasks {
			uid, parent, _ := strings.Cut(x, "<")
			data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VTODO\r\nUID:" + uid + "\r\nDTSTAMP:20260101T000000Z\r\nSUMMARY:" + uid + "\r\n"
			if parent != "" {
				data += "RELATED-TO;RELTYPE=PARENT:" + parent + "\r\n"
			}
			if _, _, err := e.p.PutObject(e.ctx, a, l, uid+".ics", []byte(data+"END:VTODO\r\nEND:VCALENDAR\r\n"), pim.Put{Origin: "dav"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// held are the list's tasks as "uid<parent", in order of name.
	held := func(l pim.Collection) string {
		t.Helper()
		ts, err := e.p.Tasks(e.ctx, a, []pim.Collection{l})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range ts {
			s := x.UID
			if x.Parent != "" {
				s += "<" + x.Parent
			}
			out = append(out, s)
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	// ends fails the test when f is still at it after a while.
	ends := func(what string, f func(ctx context.Context) error) {
		t.Helper()
		ctx, stop := context.WithTimeout(e.ctx, 20*time.Second)
		defer stop()
		done := make(chan error, 1)
		go func() { done <- f(ctx) }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		case <-time.After(25 * time.Second):
			t.Fatalf("%s does not end", what)
		}
	}

	for _, c := range []struct {
		name  string
		tasks []string
		// shown is the list as it is given; done what completing a with
		// its subtasks completes; left and moved the two lists after a
		// went to the other; lifted what stays when a alone is deleted,
		// gone when its subtasks go too.
		shown, done, left, moved, lifted, gone string
	}{
		{"itself", []string{"a<a", "b<a"}, "a b<a", "a b", "", "a b<a", "b", ""},
		{"two", []string{"a<b", "b<a"}, "a b", "a", "b<a", "a", "b<a", "b<a"},
		{"three", []string{"a<c", "b<a", "c<b", "d<b"}, "a b c d<b", "a", "b<a c<b d<b", "a", "b<a c<b d<b", "b<a c<b d<b"},
	} {
		is := func(what, got, want string) {
			t.Helper()
			if got != want {
				t.Errorf("%s, %s: %q, want %q", c.name, what, got, want)
			}
		}
		l, other := list(c.name), list(c.name+" other")
		put(l, c.tasks...)
		is("shown", held(l), c.shown)
		ends("completing", func(ctx context.Context) error {
			_, err := e.p.CompleteTask(ctx, a, l, "a.ics", "", true, true)
			return err
		})
		ts, err := e.p.Tasks(e.ctx, a, []pim.Collection{l})
		if err != nil {
			t.Fatal(err)
		}
		var done []string
		for _, x := range ts {
			if x.Status == pim.TaskCompleted {
				done = append(done, x.UID)
			}
		}
		sort.Strings(done)
		is("completed", strings.Join(done, " "), c.done)

		ends("moving", func(ctx context.Context) error {
			_, err := e.p.MoveTask(ctx, a, l, "a.ics", other)
			return err
		})
		is("left behind", held(l), c.left)
		is("moved", held(other), c.moved)

		for _, children := range []bool{false, true} {
			x := list(fmt.Sprint(c.name, " deleted ", children))
			put(x, c.tasks...)
			ends("deleting", func(ctx context.Context) error {
				return e.p.DeleteTask(ctx, a, x, "a.ics", "", children)
			})
			want := c.lifted
			if children {
				want = c.gone
			}
			is(fmt.Sprint("deleted, subtasks too: ", children), held(x), want)
		}
	}
}
