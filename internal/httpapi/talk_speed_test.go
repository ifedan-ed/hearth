package httpapi_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// Talk's server budgets (docs/plans/talk.md section 8; docs/performance.md,
// "Talk"), as failing tests:
//
//   - a send is at most 3 statements (the room's access check, the
//     sender's key, the send) and its p95 under 30 ms;
//   - a page of 50 is one statement for the messages (two with the
//     signers) and its p95 under 30 ms, in a room of 1,000,000 messages
//     with TALK_SCALE=1;
//   - the room list's statements do not grow with the number of rooms.
//
// The p95s held are the server's part (the service as the handler calls
// it); the whole request through the API is logged beside them. CI runs
// the budget tests again without -race (.forgejo/workflows/ci.yml).

func p95(d []time.Duration) time.Duration {
	slices.Sort(d)
	return d[len(d)*95/100]
}

func TestTalkSpeedBudgets(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "first", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	key := a.keys[roomKeyName(room, 1)]
	ctx := t.Context()
	person := talk.Person{ID: a.p.User, Username: "alice"}

	// Statements of a send: the access check plus the service's own.
	body := a.p.Seal(key, talktest.Head{Kind: 1, Room: room, Generation: 1}, []byte(`{"v":1,"text":"count me"}`))
	before := db.QueryCount()
	if _, err := e.app.Talk.Authorize(ctx, a.p.User, room); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Talk.Send(ctx, person, room, body, nil); err != nil {
		t.Fatal(err)
	}
	if n := db.QueryCount() - before; n > 3 {
		t.Fatalf("a send took %d statements; the budget is 3", n)
	}

	// The room list's statements with 1 room and with 60: the same.
	listCost := func() int64 {
		before := db.QueryCount()
		if _, err := e.app.Talk.Rooms(ctx, talk.Person{ID: b.p.User}, 0); err != nil {
			t.Fatal(err)
		}
		return db.QueryCount() - before
	}
	one := listCost()
	for i := range 59 {
		r := createRoom(t, a, "group", fmt.Sprintf("Room %d", i), b.p.User)
		must(t, a.send(t, r, 1, "hello", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	}
	if many := listCost(); many != one {
		t.Fatalf("the room list took %d statements for 1 room and %d for 60", one, many)
	}
	t.Logf("room list: %d statements", one)

	// In a large room (TALK_SCALE=1: 1,000,000 messages, generated in SQL
	// as copies of one sealed message; the server never opens bodies).
	n := 5000
	if os.Getenv("TALK_SCALE") == "1" {
		n = 1_000_000
	}
	big := createRoom(t, a, "group", "Big", b.p.User)
	must(t, a.send(t, big, 1, "seed", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	bigKey := a.keys[roomKeyName(big, 1)]
	sample := a.p.Seal(bigKey, talktest.Head{Kind: 1, Room: big, Generation: 1}, []byte(`{"v":1,"text":"`+strings.Repeat("words ", 12)+`"}`))
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO talk_messages (room_id, seq, sender_id, client_id, kind, gen, body)
		SELECT $1, g, $2, decode(lpad(to_hex(g), 32, '0'), 'hex'), 1, 1, $3 FROM generate_series(2, $4::bigint + 1) g`,
		big, a.p.User, sample, n); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `UPDATE talk_rooms SET last_seq = $2 + 1 WHERE id = $1`, big, n); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `ANALYZE talk_messages`); err != nil {
		t.Fatal(err)
	}
	// The server's part (the service, as a request's handler calls it),
	// which the budgets name, and the whole request through the API
	// beside it for the record.
	var pages, sends, apiPages, apiSends []time.Duration
	for i := range 100 {
		before := int64(n) - int64(i)*5000%int64(n)
		t0 := time.Now()
		if _, err := e.app.Talk.Messages(ctx, a.p.User, big, before, -1, 50); err != nil {
			t.Fatal(err)
		}
		pages = append(pages, time.Since(t0))
		t0 = time.Now()
		must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages?before=%d&limit=50", big, before), nil), 200)
		apiPages = append(apiPages, time.Since(t0))
	}
	for i := range 100 {
		m := a.p.Seal(bigKey, talktest.Head{Kind: 1, Room: big, Generation: 1}, []byte(fmt.Sprintf(`{"v":1,"text":"%d"}`, i)))
		t0 := time.Now()
		if _, err := e.app.Talk.Authorize(ctx, a.p.User, big); err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.Talk.Send(ctx, person, big, m, nil); err != nil {
			t.Fatal(err)
		}
		sends = append(sends, time.Since(t0))
		m = a.p.Seal(bigKey, talktest.Head{Kind: 1, Room: big, Generation: 1}, []byte(fmt.Sprintf(`{"v":1,"text":"api %d"}`, i)))
		t0 = time.Now()
		must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", big), map[string]any{"body": m}), 200)
		apiSends = append(apiSends, time.Since(t0))
	}
	pp, sp := p95(pages), p95(sends)
	t.Logf("room of %d messages: page of 50 p95 %v (through the API %v), send p95 %v (through the API %v)", n, pp, p95(apiPages), sp, p95(apiSends))
	// Times are held without the race detector only (raceOn, as Photos'
	// budgets); the statement counts and the plan either way.
	if !raceOn && (pp > 30*time.Millisecond || sp > 30*time.Millisecond) {
		t.Fatalf("over budget (30 ms): page p95 %v, send p95 %v", pp, sp)
	}
	// The page's plan is the primary key's range, never a scan.
	var plan string
	rows, err := e.app.Pool.Query(ctx, `EXPLAIN SELECT seq, sender_id, kind, ref, gen, body, created_at FROM talk_messages
		WHERE room_id = $1 AND seq < $2 ORDER BY seq DESC LIMIT 51`, big, n/2)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var l string
		_ = rows.Scan(&l)
		plan += l + "\n"
	}
	rows.Close()
	if !strings.Contains(plan, "Index Scan Backward using talk_messages_pkey") {
		t.Fatalf("the page's plan:\n%s", plan)
	}
}
