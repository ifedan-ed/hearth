package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/talk/talktest"
)

// again sends a request with the key that makes it land once.
func (c *client) again(key, path string, body any) resp {
	c.e.t.Helper()
	c.extra = http.Header{"Idempotency-Key": {key}}
	return c.do("POST", path, body)
}

// TestNoteAskedAgain: a page asked for again under its key (the first
// answer was lost) is the page made the first time, wherever it is by now;
// the key is that person's alone, and without one each request makes one.
func TestNoteAskedAgain(t *testing.T) {
	w := newNotesWorld(t)
	nb, sec := w.notebook(t, w.dan, "Work")
	pages := fmt.Sprintf("/api/v1/notes/sections/%d/pages", sec)
	count := func(c *client, path string) int {
		t.Helper()
		return len(must(t, c.do("GET", path, nil), 200).body["pages"].([]any))
	}
	key := strings.Repeat("0a", 16)
	body := map[string]any{"title": "Rounds"}

	first := must(t, w.dan.again(key, pages, body), 201)
	second := must(t, w.dan.again(key, pages, body), 201)
	if first.body["id"] != second.body["id"] || count(w.dan, pages) != 1 {
		t.Fatalf("asked twice, made %v and %v (%d pages)", first.body["id"], second.body["id"], count(w.dan, pages))
	}
	// Renamed and moved in the meantime: still that page.
	other := must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": "Other"}), 201)
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/notes/pages/%v", first.body["id"]), map[string]any{"title": "Ward rounds", "sectionId": num(t, other.body, "id")}), 200)
	if third := must(t, w.dan.again(key, pages, body), 201); third.body["id"] != first.body["id"] || third.body["title"] != "Ward rounds" {
		t.Fatalf("after a move: %s", third.raw)
	}
	// Another key, and no key: pages of their own.
	if r := must(t, w.dan.again(strings.Repeat("0b", 16), pages, body), 201); r.body["id"] == first.body["id"] {
		t.Fatal("another key gave the first page")
	}
	must(t, w.dan.do("POST", pages, body), 201)
	must(t, w.dan.do("POST", pages, body), 201)
	if n := count(w.dan, pages); n != 3 {
		t.Fatalf("%d pages, want 3", n)
	}
	// Eve's same key is Eve's.
	_, hers := w.notebook(t, w.eve, "Hers")
	if r := must(t, w.eve.again(key, fmt.Sprintf("/api/v1/notes/sections/%d/pages", hers), body), 201); r.body["id"] == first.body["id"] {
		t.Fatal("another person's key was a hit")
	}
	if r := w.dan.again("short", pages, body); r.status != 422 {
		t.Fatalf("a key of another shape: %d", r.status)
	}

	// Asked again while the first is still being answered: one page.
	key = strings.Repeat("0c", 16)
	ids := askAtOnce(w.dan, 6, func(c *client) resp { return c.again(key, pages, map[string]any{"title": "At once"}) })
	for _, id := range ids {
		if id != ids[0] || id == "" {
			t.Fatalf("at once: %v", ids)
		}
	}
	if n := count(w.dan, pages); n != 4 {
		t.Fatalf("%d pages, want 4", n)
	}
}

// askAtOnce has n clients of c's session ask at once and gives the ids
// answered ("" for a refusal).
func askAtOnce(c *client, n int, ask func(*client) resp) []string {
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			cc := *c
			r := ask(&cc)
			for _, k := range []string{"id", "uid"} {
				if s, ok := r.body[k].(string); ok && r.status == 201 {
					ids[i] = s
				}
			}
		})
	}
	wg.Wait()
	return ids
}

// TestTaskAskedAgain: the same for a task, added with its fields or as a
// line.
func TestTaskAskedAgain(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	d, v := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, v.signin("eve", pw), 200)
	tasks := func(c *client) int {
		t.Helper()
		return len(must(t, c.do("GET", "/api/v1/tasks", nil), 200).body["tasks"].([]any))
	}

	plain := map[string]any{"task": map[string]any{"summary": "Order gloves"}}
	line := map[string]any{"text": "Call the lab tomorrow 9am p1", "zone": "Europe/Berlin"}
	for i, c := range []struct {
		path string
		body map[string]any
	}{{"/api/v1/tasks", plain}, {"/api/v1/tasks/quick", line}} {
		key := strings.Repeat(fmt.Sprintf("%02x", i+1), 16)
		before := tasks(d)
		first := must(t, d.again(key, c.path, c.body), 201)
		second := must(t, d.again(key, c.path, c.body), 201)
		if first.body["uid"] != second.body["uid"] || tasks(d) != before+1 {
			t.Fatalf("%s asked twice made %v and %v", c.path, first.body["uid"], second.body["uid"])
		}
		// Done and moved to another list in the meantime: still that task.
		at := fmt.Sprintf("/api/v1/tasks/%v/%v", first.body["list"], first.body["uri"])
		must(t, d.do("POST", at+"/complete", map[string]any{"done": true}), 200)
		list := must(t, d.do("POST", "/api/v1/pim/collections", map[string]any{"kind": "calendar", "name": fmt.Sprintf("List %d", i), "components": []string{"VTODO"}}), 201)
		must(t, d.do("POST", at+"/move", map[string]any{"to": num(t, list.body, "id")}), 200)
		if third := must(t, d.again(key, c.path, c.body), 201); third.body["uid"] != first.body["uid"] || third.body["status"] != "COMPLETED" {
			t.Fatalf("%s after a move: %s", c.path, third.raw)
		}
		// No key: one each time. Eve's same key is Eve's.
		must(t, d.do("POST", c.path, c.body), 201)
		must(t, d.do("POST", c.path, c.body), 201)
		if n := tasks(d); n != before+3 {
			t.Fatalf("%s: %d tasks, want %d", c.path, n, before+3)
		}
		if r := must(t, v.again(key, c.path, c.body), 201); r.body["uid"] == first.body["uid"] {
			t.Fatal("another person's key was a hit")
		}
		key = strings.Repeat(fmt.Sprintf("%02x", i+17), 16)
		ids := askAtOnce(d, 6, func(cc *client) resp { return cc.again(key, c.path, c.body) })
		for _, id := range ids {
			if id != ids[0] || id == "" {
				t.Fatalf("%s at once: %v", c.path, ids)
			}
		}
		if n := tasks(d); n != before+4 {
			t.Fatalf("%s: %d tasks, want %d", c.path, n, before+4)
		}
	}
}

// TestTalkScheduledAskedAgain: a message to send later that is asked for
// again, sealed anew under its client id, is kept once and sent once, also
// when the first has gone out by then.
func TestTalkScheduledAskedAgain(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createRoom(t, a, "group", "Later", b.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	must(t, a.send(t, room, 1, "now", members), 200)
	path := fmt.Sprintf("/api/v1/talk/rooms/%d/scheduled", room)
	id := []byte(strings.Repeat("k", 16))
	ask := func(at time.Time) any {
		t.Helper()
		body := a.p.Seal(a.keys[roomKeyName(room, 1)], talktest.Head{Kind: 1, Room: room, Generation: 1, Client: id}, []byte(`{"v":1,"text":"later"}`))
		return must(t, a.do("POST", path, map[string]any{"body": body, "at": at}), 200).body["id"]
	}
	list := func() int {
		return len(must(t, a.do("GET", path, nil), 200).body["scheduled"].([]any))
	}
	sent := func() int {
		return len(must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 200).body["messages"].([]any))
	}
	far := time.Now().Add(48 * time.Hour)
	first := ask(far)
	if second := ask(far); second != first || list() != 1 {
		t.Fatalf("asked twice, kept %v and %v", first, second)
	}
	before := sent()
	must(t, a.do("POST", fmt.Sprintf("%s/%v/send", path, first), nil), 200)
	again := ask(time.Now())
	if _, err := e.app.Talk.ReleaseDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := sent(); n != before+1 || list() != 0 {
		t.Fatalf("asked again (%v) after it was sent: %d messages, want %d; %d still to send", again, n, before+1, list())
	}
}
