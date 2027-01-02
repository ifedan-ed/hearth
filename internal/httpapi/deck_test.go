package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/deck"
	"hearth/internal/events"
)

// deckWorld is dan, who owns a board, and the people it is shared with:
// eve reads, ann edits, bob manages through a group, carol has nothing,
// and gus is a guest with nothing.
type deckWorld struct {
	e                         *env
	dan, eve, ann, bob, carol *client
	gus                       *client
	ids                       map[string]int64
	board, todo, doing, card  int64
}

func newDeckWorld(t *testing.T) *deckWorld {
	e := newEnv(t)
	w := &deckWorld{e: e, ids: map[string]int64{}}
	for _, n := range []string{"dan", "eve", "ann", "bob", "carol"} {
		w.ids[n] = e.user(n, false, "user").ID
	}
	w.ids["gus"] = e.user("gus", false, "guest").ID
	cs := map[string]**client{"dan": &w.dan, "eve": &w.eve, "ann": &w.ann, "bob": &w.bob, "carol": &w.carol, "gus": &w.gus}
	for n, c := range cs {
		*c = e.client()
		must(t, (*c).signin(n, pw), 200)
	}
	ctx := context.Background()
	g, err := e.app.Users.CreateGroup(ctx, audit.Actor{Name: "test"}, "Gardeners")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, w.ids["bob"], []int64{g.ID}); err != nil {
		t.Fatal(err)
	}
	b := must(t, w.dan.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Garden", "color": "#31CC7C"}), 201).body
	w.board = num(t, b, "id")
	w.todo = w.stack(t, w.dan, "To do")
	w.doing = w.stack(t, w.dan, "Doing")
	w.card = w.newCard(t, w.dan, w.todo, "Order seeds")
	w.share(t, "user", w.ids["eve"], false, false, false)
	w.share(t, "user", w.ids["ann"], true, false, false)
	w.share(t, "group", g.ID, true, true, true)
	return w
}

func (w *deckWorld) stack(t *testing.T, c *client, title string) int64 {
	t.Helper()
	return num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", w.board), map[string]any{"title": title}), 200).body, "id")
}

func (w *deckWorld) newCard(t *testing.T, c *client, stack int64, title string) int64 {
	t.Helper()
	return num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", stack), map[string]any{"title": title}), 201).body, "id")
}

func (w *deckWorld) share(t *testing.T, kind string, id int64, edit, share, manage bool) int64 {
	t.Helper()
	return num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/acl", w.board), map[string]any{
		"subject": map[string]any{"kind": kind, "id": id}, "edit": edit, "share": share, "manage": manage}), 200).body, "id")
}

// TestDeckAccessMatrix walks every Deck operation in the API's own
// document with real ids: someone who cannot read the board (a member
// with nothing, a guest) is told it does not exist, whatever the
// operation; a reader is refused everything above reading; an editor
// everything above editing.
func TestDeckAccessMatrix(t *testing.T) {
	w := newDeckWorld(t)
	label := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/labels", w.board), map[string]any{"title": "Urgent", "color": "ff0000"}), 200).body, "id")
	comment := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/comments", w.card), map[string]any{"body": "hi"}), 201).body, "id")
	f := w.dan.do("PUT", "/api/v1/files/content?path=/notes.txt", []byte("some notes"))
	must(t, f, 200)
	att := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card), map[string]any{"path": "/notes.txt"}), 201).body, "id")
	aclID := w.share(t, "user", w.ids["eve"], false, false, false)

	spec := must(t, w.carol.do("GET", "/api/v1/openapi.json", nil), 200)
	repl := strings.NewReplacer("{board}", itoa(w.board), "{stack}", itoa(w.todo), "{card}", itoa(w.card), "{label}", itoa(label),
		"{comment}", itoa(comment), "{attachment}", itoa(att), "{acl}", itoa(aclID), "{other}", itoa(w.card))
	rank := map[string]int{"deck-read": 1, "deck-copy": 1, "deck-edit": 2, "deck-restore-card": 2, "deck-share": 3, "deck-manage": 4, "deck-restore": 4}
	// What each person may do: eve reads, ann edits.
	level := map[string]int{"eve": 1, "ann": 2}
	checked := 0
	for path, ops := range spec.body["paths"].(map[string]any) {
		for method, raw := range ops.(map[string]any) {
			access, _ := raw.(map[string]any)["x-access"].(string)
			need, ok := rank[access]
			if !ok {
				continue
			}
			m := strings.ToUpper(method)
			url := "/api/v1" + repl.Replace(path)
			body := map[string]any{}
			for who, c := range map[string]*client{"carol": w.carol, "gus": w.gus} {
				want := 404
				if who == "gus" && access == "deck-copy" {
					want = 403 // guests make no boards, whichever board is named
				}
				if r := c.do(m, url, body); r.status != want {
					t.Errorf("%s %s as %s (no access): %d %s", m, path, who, r.status, r.raw)
				}
			}
			for who, c := range map[string]*client{"eve": w.eve, "ann": w.ann} {
				if level[who] >= need || m == "GET" {
					continue
				}
				// Comments are the author's: eve may comment (read) but
				// changing dan's is refused by authorship, also a 403.
				if r := c.do(m, url, body); r.status != 403 {
					t.Errorf("%s %s as %s (lacks %s): %d %s", m, path, who, access, r.status, r.raw)
				}
			}
			// An id that does not exist is not found for everyone.
			missing := "/api/v1" + strings.NewReplacer("{board}", "999999", "{stack}", "999999", "{card}", "999999", "{label}", "999999",
				"{comment}", "999999", "{attachment}", "999999", "{acl}", "999999", "{other}", "999999").Replace(path)
			if r := w.dan.do(m, missing, body); r.status != 404 {
				t.Errorf("%s %s with a missing id: %d", m, path, r.status)
			}
			checked++
		}
	}
	if checked < 40 {
		t.Fatalf("only %d Deck operations checked", checked)
	}
	t.Logf("%d Deck operations checked", checked)

	// Reading works for every member; carol sees no board in her list.
	for _, c := range []*client{w.eve, w.ann, w.bob} {
		must(t, c.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 200)
	}
	if r := must(t, w.carol.do("GET", "/api/v1/deck/boards", nil), 200); strings.Contains(string(r.raw), "Garden") {
		t.Fatalf("carol sees the board: %s", r.raw)
	}
	// The rights as each sees them.
	perm := func(c *client) map[string]any {
		return must(t, c.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 200).body["board"].(map[string]any)["perm"].(map[string]any)
	}
	if p := perm(w.eve); p["edit"] != false || p["manage"] != false {
		t.Fatalf("eve: %v", p)
	}
	if p := perm(w.bob); p["manage"] != true || p["share"] != true {
		t.Fatalf("bob through his group: %v", p)
	}
	// A reader comments; an editor moves; a manager adds a stack.
	must(t, w.eve.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/comments", w.card), map[string]any{"body": "**Looks** good:\n- [the bed](https://example.org/bed)"}), 201)
	// The history quotes a comment in plain words; the comment is kept as
	// written.
	if h := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/activity", w.card), nil), 200); !strings.Contains(string(h.raw), `"Looks good: the bed"`) || strings.Contains(string(h.raw), "**Looks") {
		t.Fatalf("history: %s", h.raw)
	}
	if l := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/comments", w.card), nil), 200); !strings.Contains(string(l.raw), "**Looks** good") {
		t.Fatalf("comment: %s", l.raw)
	}
	must(t, w.ann.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/move", w.card), map[string]any{"stackId": w.doing, "after": 0}), 200)
	must(t, w.bob.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", w.board), map[string]any{"title": "Done"}), 200)
	// A share-only person gives no more than they have.
	w.share(t, "user", w.ids["carol"], false, true, false)
	r := must(t, w.carol.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/acl", w.board), map[string]any{
		"subject": map[string]any{"kind": "user", "id": w.ids["gus"]}, "edit": true, "share": true, "manage": true}), 200).body
	if r["edit"] != false || r["manage"] != false || r["share"] != true {
		t.Fatalf("carol gave more than she has: %v", r)
	}
	// Archived: read-only until unarchived.
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), map[string]any{"archived": true}), 200)
	if r := w.ann.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), map[string]any{"title": "x"}); r.status != 403 || r.code() != "board_archived" {
		t.Fatalf("editing an archived board: %d %s", r.status, r.raw)
	}
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), map[string]any{"archived": false}), 200)
}

// TestDeckConcurrentMoves moves cards about from many goroutines at once,
// within and between two stacks: every card ends in exactly one place,
// every stack's positions are distinct, and nothing is lost.
func TestDeckConcurrentMoves(t *testing.T) {
	w := newDeckWorld(t)
	ctx := context.Background()
	d := w.e.app.Deck
	a := deck.Actor{ID: w.ids["dan"], Username: "dan", Name: "Dan"}
	var ids []int64
	ids = append(ids, w.card)
	for i := 0; i < 19; i++ {
		ids = append(ids, w.newCard(t, w.dan, w.todo, fmt.Sprintf("Card %d", i)))
	}
	g, err := d.Authorize(ctx, a.ID, deck.Target{Kind: deck.OnBoard, ID: w.board}, deck.NeedEdit, false)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed []error
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			card := ids[i%len(ids)]
			stack := w.todo
			if i%3 == 0 {
				stack = w.doing
			}
			// Half to the top, half after a card that stays put (ids[1]
			// is never moved by this loop's odd indexes when... any card
			// may move; ErrChanged is the honest answer then).
			after := int64(0)
			if i%2 == 1 {
				after = ids[(i*7)%len(ids)]
			}
			_, _, err := d.MoveCard(ctx, a, g, card, deck.Move{StackID: stack, After: after})
			if err != nil && err != deck.ErrChanged {
				mu.Lock()
				failed = append(failed, err)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if len(failed) > 0 {
		t.Fatalf("moves failed: %v", failed)
	}
	v, err := d.View(ctx, a, g)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]int{}
	pos := map[int64][]float64{}
	for _, c := range v.Cards {
		seen[c.ID]++
		pos[c.StackID] = append(pos[c.StackID], c.Position)
	}
	if len(seen) != len(ids) {
		t.Fatalf("%d cards, want %d", len(seen), len(ids))
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("card %d %d times", id, n)
		}
	}
	for st, ps := range pos {
		sort.Float64s(ps)
		for i := 1; i < len(ps); i++ {
			if ps[i] == ps[i-1] {
				t.Fatalf("stack %d: two cards at %v", st, ps[i])
			}
		}
	}

	// Sixty moves into the same gap: the stack is renumbered on the way
	// and the order stays exact.
	a1, a2 := w.newCard(t, w.dan, w.doing, "A"), w.newCard(t, w.dan, w.doing, "B")
	for i := 0; i < 60; i++ {
		m := w.newCard(t, w.dan, w.todo, fmt.Sprintf("M%d", i))
		must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/move", m), map[string]any{"stackId": w.doing, "after": a1}), 200)
	}
	v, _ = d.View(ctx, a, g)
	var order []int64
	for _, c := range v.Cards {
		if c.StackID == w.doing {
			order = append(order, c.ID)
		}
	}
	ia, ib := -1, -1
	for i, id := range order {
		if id == a1 {
			ia = i
		}
		if id == a2 {
			ib = i
		}
	}
	if ia < 0 || ib != len(order)-1 || ib-ia != 61 {
		t.Fatalf("A at %d, B at %d of %d", ia, ib, len(order))
	}
}

// TestDeckLiveEvents: a change reaches every member's tabs at once, with
// the card as it now is; someone whose access goes hears the board is
// gone for them; nobody else hears anything.
func TestDeckLiveEvents(t *testing.T) {
	w := newDeckWorld(t)
	hub := w.e.app.Hub
	eve := hub.Subscribe(w.ids["eve"], "s-eve")
	carol := hub.Subscribe(w.ids["carol"], "s-carol")
	defer hub.Unsubscribe(eve)
	defer hub.Unsubscribe(carol)
	next := func(s *events.Sub) deck.Change {
		t.Helper()
		for {
			select {
			case ev := <-s.C:
				if ev.Type != deck.Event {
					continue
				}
				var c deck.Change
				if err := json.Unmarshal(ev.Data, &c); err != nil {
					t.Fatal(err)
				}
				return c
			case <-time.After(5 * time.Second):
				t.Fatal("no event")
			}
		}
	}
	must(t, w.ann.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), map[string]any{"title": "Order bulbs"}), 200)
	c := next(eve)
	if c.Board != w.board || len(c.Cards) != 1 || c.Cards[0].Title != "Order bulbs" || c.By != w.ids["ann"] {
		t.Fatalf("%+v", c)
	}
	// eve's entry goes: she hears Gone.
	acl := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 200).body["acl"].([]any)
	for _, e := range acl {
		e := e.(map[string]any)
		if e["subject"].(map[string]any)["kind"] == "user" && int64(e["subject"].(map[string]any)["id"].(float64)) == w.ids["eve"] {
			must(t, w.dan.do("DELETE", fmt.Sprintf("/api/v1/deck/boards/%d/acl/%d", w.board, int64(e["id"].(float64))), nil), 204)
		}
	}
	for {
		c = next(eve)
		if c.Gone {
			break
		}
	}
	must(t, w.eve.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 404)
	select {
	case ev := <-carol.C:
		if ev.Type == deck.Event {
			t.Fatalf("carol heard of a board she cannot read: %s", ev.Data)
		}
	case <-time.After(300 * time.Millisecond):
	}
}

// TestDeckDueReminders: a card due in a moment tells its assignee when it
// falls due, through the scheduler; a card whose due date moved later is
// not reminded at the old time; done cards are not reminded.
func TestDeckDueReminders(t *testing.T) {
	w := newDeckWorld(t)
	w.e.runJobs()
	due := time.Now().Add(1500 * time.Millisecond).UTC()
	must(t, w.dan.do("PUT", fmt.Sprintf("/api/v1/deck/cards/%d/assignees", w.card), map[string]any{"assignees": []any{map[string]any{"kind": "user", "id": w.ids["ann"]}}}), 200)
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), map[string]any{"dueAt": due}), 200)
	moved := w.newCard(t, w.dan, w.todo, "Later one")
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", moved), map[string]any{"dueAt": due}), 200)
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", moved), map[string]any{"dueAt": due.Add(time.Hour)}), 200)
	done := w.newCard(t, w.dan, w.todo, "Done one")
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", done), map[string]any{"dueAt": due}), 200)
	must(t, w.dan.do("PATCH", fmt.Sprintf("/api/v1/deck/cards/%d", done), map[string]any{"done": true}), 200)

	deadline := time.Now().Add(10 * time.Second)
	for {
		r := must(t, w.ann.do("GET", "/api/v1/notifications", nil), 200)
		if strings.Contains(string(r.raw), `is due`) {
			if !strings.Contains(string(r.raw), `Order seeds`) {
				t.Fatalf("%s", r.raw)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no reminder: %s", r.raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Dan (maker of the others, assigned nothing) got no reminder for them.
	time.Sleep(500 * time.Millisecond)
	if r := must(t, w.dan.do("GET", "/api/v1/notifications", nil), 200); strings.Contains(string(r.raw), "is due") {
		t.Fatalf("dan was reminded: %s", r.raw)
	}
	// Ann was told of her assignment too.
	if r := must(t, w.ann.do("GET", "/api/v1/notifications", nil), 200); !strings.Contains(string(r.raw), "assigned you") {
		t.Fatalf("%s", r.raw)
	}
	// Upcoming lists the card for ann (assigned) and the unassigned
	// "Later one" for everyone on the board.
	up := must(t, w.ann.do("GET", "/api/v1/deck/upcoming", nil), 200)
	if !strings.Contains(string(up.raw), "Order seeds") || !strings.Contains(string(up.raw), "Later one") || strings.Contains(string(up.raw), "Done one") {
		t.Fatalf("%s", up.raw)
	}
	if up := must(t, w.eve.do("GET", "/api/v1/deck/upcoming", nil), 200); strings.Contains(string(up.raw), "Order seeds") {
		t.Fatalf("eve's upcoming shows ann's card: %s", up.raw)
	}
}

// TestDeckImportExport brings in a real Deck export, then
// writes the board out and in again: the same stacks, cards, labels,
// assignees, due dates and comments.
func TestDeckImportExport(t *testing.T) {
	w := newDeckWorld(t)
	w.e.user("bea", false, "user")
	raw, err := os.ReadFile("../deck/testdata/deck-export-1.19.json")
	if err != nil {
		t.Fatal(err)
	}
	r := must(t, w.dan.do("POST", "/api/v1/deck/import", raw), 200).body
	boards := r["boards"].([]any)
	if len(boards) != 2 {
		t.Fatalf("%v", r)
	}
	if fmt.Sprint(r["unmatched"]) != "[admin]" {
		t.Fatalf("unmatched: %v", r["unmatched"])
	}
	var garden int64
	for _, b := range boards {
		if b.(map[string]any)["title"] == "Garden plan" {
			garden = num(t, b.(map[string]any), "id")
		}
	}
	shape := func(id int64) string {
		v := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", id), nil), 200).body
		labels := map[float64]string{}
		for _, l := range v["labels"].([]any) {
			l := l.(map[string]any)
			labels[l["id"].(float64)] = l["title"].(string)
		}
		var b strings.Builder
		for _, s := range v["stacks"].([]any) {
			s := s.(map[string]any)
			fmt.Fprintf(&b, "[%s]", s["title"])
			for _, c := range v["cards"].([]any) {
				c := c.(map[string]any)
				if c["stackId"] != s["id"] {
					continue
				}
				fmt.Fprintf(&b, " %s", c["title"])
				for _, l := range c["labels"].([]any) {
					fmt.Fprintf(&b, " #%s", labels[l.(float64)])
				}
				for _, a := range c["assignees"].([]any) {
					fmt.Fprintf(&b, " @%s", a.(map[string]any)["name"])
				}
				if d, ok := c["dueAt"]; ok {
					fmt.Fprintf(&b, " due %s", d)
				}
				fmt.Fprintf(&b, " (%v comments) %q;", c["comments"], c["description"])
			}
		}
		return b.String()
	}
	got := shape(garden)
	want := `[To do] Order seeds #Finished @bea due 2026-12-01T10:00:00Z (1 comments) "Buy from the shop\n\n- [ ] tomatoes\n- [x] basil\n- [ ] beans"; Fix the fence (0 comments) "";[Doing] Build raised bed (0 comments) "**Wood**: larch";[Done]`
	if got != want {
		t.Fatalf("imported:\n%s\nwant\n%s", got, want)
	}
	// bea had the board in the export (edit): she has it here.
	bea := w.e.client()
	must(t, bea.signin("bea", pw), 200)
	must(t, bea.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", garden), nil), 200)
	// The comment's author is not on this server: their name stays.
	cards := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", garden), nil), 200).body["cards"].([]any)
	seeds := num(t, cards[0].(map[string]any), "id")
	cm := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/comments", seeds), nil), 200)
	if !strings.Contains(string(cm.raw), `"admin: Which shop? @bea"`) || !strings.Contains(string(cm.raw), `"username":"bea"`) {
		t.Fatalf("%s", cm.raw)
	}
	// Round trip: export, import, the same board.
	out := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d/export", garden), nil), 200)
	if !strings.Contains(out.header.Get("Content-Disposition"), "Garden plan.json") {
		t.Fatalf("%v", out.header)
	}
	again := must(t, w.dan.do("POST", "/api/v1/deck/import", out.raw), 200).body["boards"].([]any)
	if got2 := shape(num(t, again[0].(map[string]any), "id")); got2 != want {
		t.Fatalf("round trip:\n%s\nwant\n%s", got2, want)
	}
	// Duplicate: the same cards, no comments.
	dup := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/duplicate", garden), nil), 201).body, "id")
	if got3 := shape(dup); got3 != strings.ReplaceAll(want, "(1 comments)", "(0 comments)") {
		t.Fatalf("duplicate:\n%s", got3)
	}
	// Not a Deck file.
	if r := w.dan.do("POST", "/api/v1/deck/import", []byte(`{"hello":1}`)); r.status != 422 {
		t.Fatalf("%d", r.status)
	}
}

// TestDeckTrashAndMoves: delete and restore boards, stacks and cards;
// move a card to another board (labels matched by title).
func TestDeckTrashAndMoves(t *testing.T) {
	w := newDeckWorld(t)
	d := w.dan
	must(t, d.do("DELETE", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 204)
	trash := must(t, d.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d/trash", w.board), nil), 200)
	if !strings.Contains(string(trash.raw), "Order seeds") {
		t.Fatalf("%s", trash.raw)
	}
	must(t, d.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 404)
	must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/restore", w.card), nil), 200)
	must(t, d.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 200)
	// A deleted stack takes its cards along, and brings them back.
	must(t, d.do("DELETE", fmt.Sprintf("/api/v1/deck/stacks/%d", w.todo), nil), 204)
	must(t, d.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 404)
	must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/restore", w.todo), nil), 204)
	must(t, d.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 200)
	// The board: gone for everyone, back on restore.
	must(t, d.do("DELETE", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 204)
	must(t, w.ann.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 404)
	// Only a manager restores it (ann, an editor, knows the board).
	must(t, w.ann.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/restore", w.board), nil), 403)
	must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/restore", w.board), nil), 200)
	must(t, w.ann.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 200)

	// To another board: dan's own "Later" label (every board starts with
	// Deck's four) follows by title.
	view := must(t, d.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 200).body
	var later float64
	for _, l := range view["labels"].([]any) {
		if l.(map[string]any)["title"] == "Later" {
			later = l.(map[string]any)["id"].(float64)
		}
	}
	must(t, d.do("PUT", fmt.Sprintf("/api/v1/deck/cards/%d/labels", w.card), map[string]any{"labels": []float64{later}}), 200)
	other := num(t, must(t, d.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Other", "color": "0082c9"}), 201).body, "id")
	ost := num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", other), map[string]any{"title": "Inbox"}), 200).body, "id")
	// ann may edit the first board but not the other: refused.
	if r := w.ann.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/move", w.card), map[string]any{"stackId": ost, "after": 0}); r.status != 404 {
		t.Fatalf("ann moved a card to a board she cannot see: %d", r.status)
	}
	moved := must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/move", w.card), map[string]any{"stackId": ost, "after": 0}), 200).body["cards"].([]any)[0].(map[string]any)
	if int64(moved["boardId"].(float64)) != other || len(moved["labels"].([]any)) != 1 || moved["labels"].([]any)[0].(float64) == later {
		t.Fatalf("%v", moved)
	}
	must(t, w.ann.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 404)
	// Search finds it on its new board, for dan only.
	if r := must(t, d.do("GET", "/api/v1/deck/search?q=order", nil), 200); !strings.Contains(string(r.raw), `"board":"Other"`) {
		t.Fatalf("%s", r.raw)
	}
	if r := must(t, w.ann.do("GET", "/api/v1/deck/search?q=order", nil), 200); strings.Contains(string(r.raw), "Order seeds") {
		t.Fatalf("%s", r.raw)
	}
}

// TestDeckAttachments: a file from Files on a card opens for every
// member, read as the person who attached it; saving it copies it into
// one's own Files; a file its attacher deletes is gone.
func TestDeckAttachments(t *testing.T) {
	w := newDeckWorld(t)
	must(t, w.dan.do("PUT", "/api/v1/files/content?path=/plan.txt", []byte("the plan")), 200)
	att := must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card), map[string]any{"path": "/plan.txt"}), 201).body
	id := num(t, att, "id")
	if r := must(t, w.eve.do("GET", fmt.Sprintf("/api/v1/deck/attachments/%d/content", id), nil), 200); string(r.raw) != "the plan" {
		t.Fatalf("%q", r.raw)
	}
	saved := must(t, w.eve.do("POST", fmt.Sprintf("/api/v1/deck/attachments/%d/save", id), map[string]any{"folder": "/"}), 200).body
	if saved["path"] != "/plan.txt" {
		t.Fatalf("%v", saved)
	}
	if r := must(t, w.eve.do("GET", "/api/v1/files/content?path=/plan.txt", nil), 200); string(r.raw) != "the plan" {
		t.Fatalf("%q", r.raw)
	}
	// Upload from the device: into ann's Files, under Deck/<board>.
	up := must(t, w.ann.do("PUT", fmt.Sprintf("/api/v1/deck/cards/%d/upload?name=photo.txt", w.card), []byte("pic")), 201).body
	if up["path"] != "/Deck/Garden/photo.txt" || num(t, up, "fileId") != fileID(t, w.ann, "/Deck/Garden/photo.txt") {
		t.Fatalf("%v", up)
	}
	must(t, w.dan.do("DELETE", "/api/v1/files?path=/plan.txt", nil), 204)
	list := must(t, w.eve.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card), nil), 200)
	if !strings.Contains(string(list.raw), `"gone":true`) {
		t.Fatalf("%s", list.raw)
	}
	must(t, w.eve.do("GET", fmt.Sprintf("/api/v1/deck/attachments/%d/content", id), nil), 410)
	// The card counts its files.
	c := must(t, w.dan.do("GET", fmt.Sprintf("/api/v1/deck/cards/%d", w.card), nil), 200).body
	if c["attachments"].(float64) != 2 {
		t.Fatalf("%v", c)
	}
}

// The attachment and the Files item have different grants. A board
// reader can read the attached bytes without learning a Files address.
func TestDeckAttachmentSelectedFile(t *testing.T) {
	w := newDeckWorld(t)
	card := fmt.Sprintf("/api/v1/deck/cards/%d/attachments", w.card)
	must(t, w.dan.put("/Plan.txt", "original"), 200)
	file := fileID(t, w.dan, "/Plan.txt")
	byID := "/api/v1/files/by-id/" + itoa(file)
	selection := map[string]any{"path": "/Plan.txt", "expectedFileId": file}
	att := must(t, w.dan.do("POST", card, selection), 201)
	if num(t, att.body, "fileId") != file || att.body["path"] != "/Plan.txt" {
		t.Fatalf("attached: %s", att.raw)
	}
	content := "/api/v1/deck/attachments/" + itoa(num(t, att.body, "id")) + "/content"
	must(t, w.dan.do("POST", "/api/v1/files/move", map[string]string{"from": "/Plan.txt", "to": "/Moved.txt"}), 200)
	must(t, w.dan.put("/Plan.txt", "private replacement"), 200)
	must(t, w.dan.put("/Moved.txt", "latest plan"), 200)
	if r := must(t, w.dan.do("POST", card, selection), 409); r.code() != "deck_file_changed" {
		t.Fatalf("stale selection: %s", r.raw)
	}
	attachment := func(c *client) map[string]any {
		t.Helper()
		r := must(t, c.do("GET", card, nil), 200)
		rows := list(r, "attachments")
		if len(rows) != 1 {
			t.Fatalf("unexpected attachments: %s", r.raw)
		}
		return obj(rows[0])
	}
	if a := attachment(w.dan); num(t, a, "fileId") != file || a["path"] != "/Moved.txt" || a["name"] != "Moved.txt" || num(t, a, "size") != int64(len("latest plan")) {
		t.Fatalf("owner after move: %v", a)
	}
	if r := must(t, w.dan.do("GET", byID, nil), 200); r.body["path"] != "/Moved.txt" || num(t, r.body, "id") != file {
		t.Fatalf("wrong Files item: %s", r.raw)
	}
	// A namesake in the reader's Files is unrelated.
	must(t, w.eve.put("/Plan.txt", "personal notes"), 200)
	boardOnly := func() {
		t.Helper()
		if a := attachment(w.eve); a["gone"] != false || a["fileId"] != nil || a["path"] != nil {
			t.Fatalf("board grant exposed a Files target: %v", a)
		}
		must(t, w.eve.do("GET", byID, nil), 404)
		if r := must(t, w.eve.do("GET", content, nil), 200); string(r.raw) != "latest plan" {
			t.Fatalf("unexpected board bytes: %q", r.raw)
		}
	}
	boardOnly()
	grant := shareTo(t, w.dan, map[string]any{"path": "/Moved.txt", "type": "user", "withId": w.ids["eve"], "permissions": 1})
	if a := attachment(w.eve); num(t, a, "fileId") != file || a["path"] != "/Moved.txt" {
		t.Fatalf("direct read grant: %v", a)
	}
	if r := must(t, w.eve.do("GET", byID, nil), 200); num(t, r.body, "permissions") != 1 {
		t.Fatalf("wrong Files rights: %s", r.raw)
	}
	must(t, w.dan.do("DELETE", "/api/v1/shares/"+itoa(num(t, grant.body, "id")), nil), 204)
	boardOnly()
	must(t, w.dan.do("DELETE", "/api/v1/files?path=/Moved.txt", nil), 204)
	must(t, w.dan.put("/Moved.txt", "unattached"), 200)
	if a := attachment(w.dan); a["gone"] != true || a["fileId"] != nil || a["path"] != nil {
		t.Fatalf("gone attachment: %v", a)
	}
	must(t, w.eve.do("GET", content, nil), 410)
}
