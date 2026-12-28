package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/appointments"
	"hearth/internal/config"
	"hearth/internal/talk"
)

// Talk meetings (internal/talk meetings.go; decisions.md, "Talk meetings
// for events and bookings"): an event's switch makes one and puts its
// link in the event; it is in nobody's room list; a Hearth person joins
// by the link as themselves and anyone else as a guest, both in the same
// call once let in from the lobby (the organiser and the event's Hearth
// people come straight in, may let others in or turn them away, and "Let
// people in directly" opens the door); moving the event moves it, turning
// the switch off, cancelling or
// deleting the event ends it, and so does its time running out (the
// ending job), which deletes the room and everything in it; a booking
// page's bookings each get one that follows the booking.

// meetingRow is a meeting's row as the database has it.
type meetingRow struct {
	room          *int64
	starts        time.Time
	ends, expires *time.Time
	ended         *time.Time
}

func readMeeting(t *testing.T, e *env, token string) meetingRow {
	t.Helper()
	var m meetingRow
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT room_id, starts_at, ends_at, expires_at, ended_at FROM talk_meetings WHERE token = $1`, token).
		Scan(&m.room, &m.starts, &m.ends, &m.expires, &m.ended); err != nil {
		t.Fatalf("meeting %s: %v", token, err)
	}
	return m
}

// lkSubject is the identity and name a LiveKit token was made for.
func lkSubject(t *testing.T, token string) (string, string) {
	t.Helper()
	var c jwt.MapClaims
	if _, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return []byte(lkSecret), nil }); err != nil {
		t.Fatal(err)
	}
	name, _ := c["name"].(string)
	sub, _ := c["sub"].(string)
	return sub, name
}

func TestTalkMeetings(t *testing.T) {
	e, lk := callsEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	e.setProfile("alice", "Alice Organiser", "alice@example.org")
	e.setProfile("bob", "Bob Member", "bob@example.org")
	e.setProfile("carol", "Carol Outsider", "carol@example.org")
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	cal := int(cals[0].(map[string]any)["id"].(float64))
	events := fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal)
	day := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")

	// The switch: the event comes back naming its meeting, the link in
	// its location, address and description, and the meeting has the
	// event's times (the calendar's hook), ending an hour after, and Bob,
	// invited by his address here, among the people who skip the lobby.
	ev := must(t, a.do("POST", events, map[string]any{"title": "Planning", "start": day + "T10:00:00", "end": day + "T11:00:00",
		"timeZone": "UTC", "description": "Agenda first.", "talkMeeting": "new",
		"attendees": []map[string]any{{"email": "bob@example.org"}, {"email": "someone@elsewhere.test"}}}), 201).body
	tok, _ := ev["talkMeeting"].(string)
	link := e.base + "/meet/" + tok
	if len(tok) != 22 || ev["url"] != link || ev["location"] != link || ev["description"] != "Agenda first.\n\nJoin the Talk meeting: "+link {
		t.Fatalf("event: %v", ev)
	}
	m := readMeeting(t, e, tok)
	start, _ := time.Parse(time.RFC3339, day+"T10:00:00Z")
	if m.room == nil || !m.starts.Equal(start) || m.ends == nil || !m.ends.Equal(start.Add(time.Hour)) || !m.expires.Equal(start.Add(2*time.Hour)) {
		t.Fatalf("meeting %+v", m)
	}
	var invitees []int64
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT invitees FROM talk_meetings WHERE token = $1`, tok).Scan(&invitees)
	if fmt.Sprint(invitees) != fmt.Sprintf("[%d]", b.p.User) {
		t.Fatalf("invitees %v, want bob %d", invitees, b.p.User)
	}
	// In nobody's room list: not the organiser's, and not even for a
	// member the room might gain later (the list leaves the kind out).
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO talk_members (room_id, user_id, role) VALUES ($1, $2, 'member')`, *m.room, b.p.User); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []*talker{a, b} {
		for _, r := range must(t, tk.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
			if r.(map[string]any)["kind"] == "meeting" || int64(r.(map[string]any)["id"].(float64)) == *m.room {
				t.Fatalf("a meeting in the room list: %v", r)
			}
		}
	}

	// By the link: Hearth people as themselves (the organiser may change
	// it), a visitor without a name is asked for one.
	meet := "/api/v1/talk/meet/" + tok
	av := must(t, a.do("GET", meet, nil), 200).body
	bv := must(t, b.do("GET", meet, nil), 200).body
	anon := e.client()
	nv := must(t, anon.do("GET", meet, nil), 200).body
	if av["organising"] != true || av["me"] != "Alice Organiser" || bv["organising"] != false || bv["me"] != "Bob Member" ||
		nv["me"] != "" || nv["title"] != "Planning" || nv["organiser"] != "Alice Organiser" || nv["ended"] != false || nv["calls"] != true {
		t.Fatalf("views:\n%v\n%v\n%v", av, bv, nv)
	}
	if res, _ := anon.raw("POST", meet+"/call", bytes.NewReader([]byte(`{"video":true}`)), map[string]string{"Content-Type": "application/json"}); res.StatusCode != 401 {
		t.Fatalf("a call with no name: %d", res.StatusCode)
	}
	if r := anon.do("POST", meet+"/guest", map[string]any{"name": "   "}); r.status != 400 && r.status != 422 {
		t.Fatalf("a blank name: %d", r.status)
	}
	g := must(t, anon.do("POST", meet+"/guest", map[string]any{"name": "Gail  Guest"}), 200).body
	gt := g["token"].(string)
	guest := map[string]string{"X-Talk-Guest": gt, "Content-Type": "application/json"}
	res, raw := anon.raw("GET", meet, nil, guest)
	if res.StatusCode != 200 || !strings.Contains(string(raw), `"me":"Gail Guest"`) {
		t.Fatalf("guest's view %d %s", res.StatusCode, raw)
	}
	// A meeting's guest is nobody in a Standard chat's guest routes.
	if res, _ := anon.raw("GET", "/api/v1/talk/guest/room", nil, guest); res.StatusCode != 401 {
		t.Fatalf("a meeting's guest in the chat routes: %d", res.StatusCode)
	}

	// The call: Bob starts it, the guest joins the same one; LiveKit's
	// tokens name Bob by his id and the guest by theirs negated.
	j := must(t, b.do("POST", meet+"/call", map[string]any{"video": true}), 200).body
	call := j["call"].(map[string]any)
	callID := int64(call["id"].(float64))
	if sub, name := lkSubject(t, j["token"].(string)); sub != fmt.Sprint(b.p.User) || name != "Bob Member" || j["url"] != "wss://calls.example.test" {
		t.Fatalf("bob's token: %s %s %v", sub, name, j)
	}
	// The guest and Carol (here, but not invited) wait in the lobby;
	// those in the call hear of each newcomer once.
	knock := func() (int, string) {
		res, raw := anon.raw("POST", meet+"/call", bytes.NewReader([]byte(`{"video":true}`)), guest)
		return res.StatusCode, string(raw)
	}
	if st, raw := knock(); st != 409 || !strings.Contains(raw, "talk_meeting_lobby") {
		t.Fatalf("guest's first knock %d %s", st, raw)
	}
	knock()
	must(t, c.do("POST", meet+"/call", map[string]any{"video": true}), 409)
	lobbyNote := fmt.Sprintf("hearth-call-%d/%s", callID, talk.LobbyTopic)
	if got := lk.told(); strings.Count(got, lobbyNote) != 2 {
		t.Fatalf("LiveKit told %s, want two of %s", got, lobbyNote)
	}
	var gid int64
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT id FROM talk_guests WHERE room_id = $1`, *m.room).Scan(&gid)
	// The organiser and Bob see both waiting, longest first; Carol and the
	// guest see only where they stand.
	for _, tk := range []*talker{a, b} {
		v := must(t, tk.do("GET", meet, nil), 200).body
		w, _ := v["waiting"].([]any)
		if v["admits"] != true || len(w) != 2 || w[0].(map[string]any)["who"] != float64(-gid) || w[1].(map[string]any)["name"] != "Carol Outsider" {
			t.Fatalf("an admitter's view: %v", v)
		}
	}
	if v := must(t, c.do("GET", meet, nil), 200).body; v["lobby"] != "waiting" || v["admits"] != false || v["waiting"] != nil {
		t.Fatalf("carol's view: %v", v)
	}
	// The guest cancels: off the list at once, and those in the call hear
	// of it; not a second time. They ask again and are back.
	stop := func() {
		if res, raw := anon.raw("POST", meet+"/stop-waiting", nil, guest); res.StatusCode != 204 {
			t.Fatalf("stop waiting: %d %s", res.StatusCode, raw)
		}
	}
	stop()
	stop()
	if w := must(t, a.do("GET", meet, nil), 200).body["waiting"].([]any); len(w) != 1 || w[0].(map[string]any)["name"] != "Carol Outsider" {
		t.Fatalf("waiting after the guest cancelled: %v", w)
	}
	if got := lk.told(); strings.Count(got, lobbyNote) != 3 {
		t.Fatalf("LiveKit told %s, want three of %s", got, lobbyNote)
	}
	knock()
	if w := must(t, a.do("GET", meet, nil), 200).body["waiting"].([]any); len(w) != 2 {
		t.Fatalf("waiting after the guest asked again: %v", w)
	}
	if res, _ := e.client().raw("POST", meet+"/stop-waiting", nil, nil); res.StatusCode != 204 {
		t.Fatalf("stop waiting by nobody: %d", res.StatusCode)
	}
	// Only the organiser and the event's people let others in.
	must(t, c.do("POST", meet+"/lobby", map[string]any{"who": []int64{-gid}, "admit": true}), 403)
	if res, _ := anon.raw("POST", meet+"/lobby", bytes.NewReader([]byte(`{"admit":true}`)), guest); res.StatusCode != 401 && res.StatusCode != 403 {
		t.Fatalf("a guest letting people in: %d", res.StatusCode)
	}
	// Bob lets the guest in, Alice turns Carol away.
	must(t, b.do("POST", meet+"/lobby", map[string]any{"who": []int64{-gid}, "admit": true}), 200)
	if v := must(t, a.do("POST", meet+"/lobby", map[string]any{"who": []int64{c.p.User}, "admit": false}), 200).body; v["waiting"] != nil {
		t.Fatalf("still waiting: %v", v["waiting"])
	}
	must(t, c.do("POST", meet+"/call", map[string]any{"video": true}), 403)
	st, raw0 := knock()
	if st != 200 || !strings.Contains(raw0, fmt.Sprintf(`"id":%d`, callID)) {
		t.Fatalf("guest's join %d %s", st, raw0)
	}
	// Let in: a late cancel changes nothing.
	stop()
	if st, _ := knock(); st != 200 {
		t.Fatalf("guest's join after a late cancel: %d", st)
	}
	raw = []byte(raw0)
	var gj struct{ Token string }
	_ = json.Unmarshal(raw, &gj)
	if sub, name := lkSubject(t, gj.Token); sub != fmt.Sprint(-gid) || name != "Gail Guest" {
		t.Fatalf("guest's token: %s %s", sub, name)
	}
	// LiveKit says both are in; the page shows the call with both.
	if st := hookAs(t, anon, lkSecret, "participant_joined", callID, b.p.User); st != 204 {
		t.Fatalf("hook %d", st)
	}
	hookAs(t, anon, lkSecret, "participant_joined", callID, -gid)
	people := must(t, a.do("GET", meet, nil), 200).body["call"].(map[string]any)["people"].([]any)
	if len(people) != 2 {
		t.Fatalf("people in the call: %v", people)
	}
	// The guest hangs up: the call goes on with Bob.
	res, raw = anon.raw("POST", fmt.Sprintf("%s/calls/%d/leave", meet, callID), nil, guest)
	if res.StatusCode != 200 || strings.Contains(string(raw), "endedAt") {
		t.Fatalf("guest's leave %d %s", res.StatusCode, raw)
	}

	// "Let people in directly": the organiser's alone; on, a newcomer
	// comes straight in.
	must(t, b.do("PUT", meet+"/door", map[string]any{"open": true}), 403)
	if v := must(t, a.do("PUT", meet+"/door", map[string]any{"open": true}), 200).body; v["door"] != true {
		t.Fatalf("door: %v", v)
	}
	hank := e.client()
	ht := must(t, hank.do("POST", meet+"/guest", map[string]any{"name": "Hank"}), 200).body["token"].(string)
	if res, raw := hank.raw("POST", meet+"/call", bytes.NewReader([]byte(`{"video":false}`)), map[string]string{"X-Talk-Guest": ht, "Content-Type": "application/json"}); res.StatusCode != 200 {
		t.Fatalf("through the open door %d %s", res.StatusCode, raw)
	}

	// Only the organiser sets when it stops.
	until := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	must(t, b.do("PUT", meet+"/until", map[string]any{"until": until}), 403)
	if v := must(t, a.do("PUT", meet+"/until", map[string]any{"until": until}), 200).body; v["untilSet"] != true {
		t.Fatalf("until: %v", v)
	}
	must(t, a.do("PUT", meet+"/until", map[string]any{}), 200)

	// Moving the event moves the meeting.
	uri := ev["uri"].(string)
	got := must(t, a.do("GET", events+"/"+uri, nil), 200).body
	got["start"], got["end"] = day+"T14:00:00", day+"T15:30:00"
	must(t, a.do("PUT", events+"/"+uri, map[string]any{"event": got, "etag": got["etag"]}), 200)
	if m := readMeeting(t, e, tok); !m.starts.Equal(start.Add(4*time.Hour)) || !m.expires.Equal(start.Add(6*time.Hour+30*time.Minute)) {
		t.Fatalf("moved meeting %+v", m)
	}

	// Its time runs out: the job ends it, LiveKit's room is closed, the
	// room and everything in it is gone, the link says it ended.
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_meetings SET expires_at = now() - interval '1 minute' WHERE token = $1`, tok); err != nil {
		t.Fatal(err)
	}
	if n, err := e.app.Talk.EndDueMeetings(t.Context()); err != nil || n != 1 {
		t.Fatalf("ended %d %v", n, err)
	}
	var left int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM talk_rooms WHERE id = $1) + (SELECT count(*) FROM talk_messages WHERE room_id = $1)
		+ (SELECT count(*) FROM talk_guests WHERE room_id = $1) + (SELECT count(*) FROM talk_calls WHERE room_id = $1)
		+ (SELECT count(*) FROM talk_members WHERE room_id = $1) + (SELECT count(*) FROM talk_meeting_waits WHERE room_id = $1)`, *m.room).Scan(&left)
	if left != 0 || !strings.Contains(lk.closed(), fmt.Sprintf("hearth-call-%d", callID)) {
		t.Fatalf("after the end: %d rows left, LiveKit closed %s", left, lk.closed())
	}
	if v := must(t, anon.do("GET", meet, nil), 200).body; v["ended"] != true || v["call"] != nil {
		t.Fatalf("ended view %v", v)
	}
	must(t, b.do("POST", meet+"/call", map[string]any{"video": false}), 410)
	must(t, anon.do("POST", meet+"/guest", map[string]any{"name": "Late"}), 410)
	// Its row is forgotten after the days kept, and the link is then
	// just not there.
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_meetings SET ended_at = now() - interval '366 days' WHERE token = $1`, tok); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Talk.EndDueMeetings(t.Context()); err != nil {
		t.Fatal(err)
	}
	must(t, anon.do("GET", meet, nil), 404)

	// Cancelling an event ends its meeting; so does deleting one, and
	// turning the switch off (the link leaves the event, what the person
	// wrote stays).
	mk := func(title string) (string, map[string]any) {
		ev := must(t, a.do("POST", events, map[string]any{"title": title, "start": day + "T16:00:00", "end": day + "T17:00:00",
			"timeZone": "UTC", "description": "Notes.", "talkMeeting": "new"}), 201).body
		return ev["talkMeeting"].(string), ev
	}
	ended := func(tok string) bool { return readMeeting(t, e, tok).ended != nil }
	t1, e1 := mk("Cancelled one")
	e1["status"] = "CANCELLED"
	must(t, a.do("PUT", events+"/"+e1["uri"].(string), map[string]any{"event": e1, "etag": e1["etag"]}), 200)
	t2, e2 := mk("Deleted one")
	must(t, a.do("DELETE", events+"/"+e2["uri"].(string), nil), 204)
	t3, e3 := mk("Switched off")
	e3["talkMeeting"] = ""
	off := must(t, a.do("PUT", events+"/"+e3["uri"].(string), map[string]any{"event": e3, "etag": e3["etag"]}), 200).body
	if !ended(t1) || !ended(t2) || !ended(t3) {
		t.Fatalf("ended: cancelled %v, deleted %v, switched off %v", ended(t1), ended(t2), ended(t3))
	}
	if off["talkMeeting"] != nil || off["description"] != "Notes." || off["location"] != nil || off["url"] != nil {
		t.Fatalf("switched off: %v", off)
	}
	// A token typed into another event is not taken: nobody else's
	// meeting can be named, moved or ended from their own calendar.
	t4, _ := mk("Alice's own")
	bcal := int(must(t, b.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	bev := must(t, b.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", bcal), map[string]any{"title": "Mine", "start": day + "T08:00:00",
		"end": day + "T09:00:00", "timeZone": "UTC", "talkMeeting": t4}), 201).body
	if bev["talkMeeting"] != nil {
		t.Fatalf("bob's event took alice's token: %v", bev)
	}
	if err := e.app.Talk.EndMeetingOf(t.Context(), b.p.User, t4); !errors.Is(err, talk.ErrNotOrganiser) || ended(t4) {
		t.Fatalf("bob ending alice's meeting: %v", err)
	}

	// A booking page's bookings: each gets a meeting with its times,
	// which moves with the booking and ends when it is cancelled.
	ctx := context.Background()
	owner, err := e.app.PIM.UserByID(ctx, a.p.User)
	if err != nil {
		t.Fatal(err)
	}
	var week [7][]appointments.Span
	for d := range week {
		week[d] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	page, err := e.app.Appointments.CreatePage(ctx, owner, appointments.PageInput{Title: "Office hours", Active: true, CalendarID: int64(cal),
		Rules: appointments.Rules{Durations: []int{30}, Zone: "UTC", Weekly: week, Horizon: 30, Step: 30, TalkMeeting: true}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Hour).Add(72 * time.Hour)
	bk, btok, err := e.app.Appointments.Book(ctx, page.Slug, appointments.BookInput{Start: at, Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	var mt string
	_ = e.app.Pool.QueryRow(ctx, `SELECT meeting FROM appt_bookings WHERE id = $1`, bk.ID).Scan(&mt)
	if bm := readMeeting(t, e, mt); !bm.starts.Equal(at) || !bm.ends.Equal(at.Add(30*time.Minute)) {
		t.Fatalf("booking's meeting %+v", bm)
	}
	if _, err := e.app.Appointments.Reschedule(ctx, btok, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if bm := readMeeting(t, e, mt); !bm.starts.Equal(at.Add(time.Hour)) || bm.ended != nil {
		t.Fatalf("moved booking's meeting %+v", bm)
	}
	if _, err := e.app.Appointments.CancelByToken(ctx, btok); err != nil {
		t.Fatal(err)
	}
	if !ended(mt) {
		t.Fatal("a cancelled booking's meeting goes on")
	}
}

// TestMeetingPageWayBack: the meeting's page knows whether whoever opened
// it goes to Meetings afterwards: signed in, and Meetings is offered.
func TestMeetingPageWayBack(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Talk.Enabled = true })
	e.user("ada", true, "")
	admin, visitor := e.client(), e.client()
	must(t, admin.signin("ada", pw), 200)
	back := func(c *client) bool {
		_, page := c.get("/join/abcdefghijklmnopqrstuv?left=1")
		if !strings.Contains(page, `"meeting":true`) {
			t.Fatal("not a meeting's page")
		}
		return strings.Contains(page, `"meetings":true`)
	}
	if !back(admin) || back(visitor) {
		t.Fatal("Meetings is for the signed-in only")
	}
	must(t, admin.do("PUT", "/api/v1/admin/apps/meetings", map[string]any{"on": false}), 200)
	if back(admin) {
		t.Fatal("sent to Meetings, which is off")
	}
}
