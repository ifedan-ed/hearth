package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// Someone waits at a meeting's door: the organiser is notified unless
// someone who may let them in is really in the Talk call, whose page shows
// it. A guest in the call may not. Whoever could and leaves while the
// visitor still waits counts no more at the next knock. Once while anyone
// waits, and read when it is decided.
func TestMeetingLobbyTellsOrganiser(t *testing.T) {
	e, _ := callsEnv(t)
	host, owner, cal, _ := meetingEditor(t, e)
	member := e.user("member", false, "user")
	day := time.Now().UTC().AddDate(0, 0, 7).Format(time.DateOnly)
	ev := must(t, host.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal.ID), map[string]any{
		"title": "Planning", "start": day + "T10:00:00", "end": day + "T11:00:00", "timeZone": "UTC", "talkMeeting": "new"}), 201).body
	token := ev["talkMeeting"].(string)
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_meetings SET invitees = ARRAY[$1::bigint] WHERE token = $2`, member.ID, token); err != nil {
		t.Fatal(err)
	}
	meet := "/api/v1/talk/meet/" + token
	link := pim.MeetingPath("", false) + token

	// A guest's token goes with every request.
	type visit struct {
		*client
		token string
	}
	visitor := func(name string) visit {
		t.Helper()
		c := e.client()
		g := must(t, c.do("POST", meet+"/guest", map[string]any{"name": name}), 200)
		return visit{c, g.body["token"].(string)}
	}
	ask := func(c visit, status int) resp {
		t.Helper()
		c.extra = http.Header{"X-Talk-Guest": {c.token}}
		return must(t, c.do("POST", meet+"/call", map[string]any{"video": false}), status)
	}
	// heard is the notifications so far, and how many are unread.
	heard := func() (all, unread int, last string) {
		t.Helper()
		for _, x := range must(t, host.do("GET", "/api/v1/notifications", nil), 200).body["items"].([]any) {
			if n := x.(map[string]any); n["link"] == link {
				if all++; all == 1 {
					last = fmt.Sprint(n["subject"])
				}
				if n["readAt"] == nil {
					unread++
				}
			}
		}
		return all, unread, last
	}
	expect := func(when string, all, unread int, name string) {
		t.Helper()
		a, u, last := heard()
		if a != all || u != unread || name != "" && !strings.HasPrefix(last, name+" (guest) is waiting") {
			t.Fatalf("%s: %d notifications, %d unread, the last %q; want %d and %d, %s", when, a, u, last, all, unread, name)
		}
	}
	decide := func() { t.Helper(); must(t, host.do("POST", meet+"/lobby", map[string]any{"admit": false}), 200) }

	// Nobody in a call.
	early := visitor("Early")
	ask(early, 409)
	ask(early, 409)
	expect("nobody there", 1, 1, "Early")
	decide()
	expect("decided", 1, 0, "")

	// A guest came straight in, alone; then the door is shut.
	must(t, host.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	call := int64(ask(visitor("Gail"), 200).body["call"].(map[string]any)["id"].(float64))
	var gail int64
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT g.id FROM talk_guests g JOIN talk_meetings m ON m.room_id = g.room_id WHERE m.token = $1 AND g.name = 'Gail'`, token).Scan(&gail); err != nil {
		t.Fatal(err)
	}
	hook := func(event string, who int64) {
		t.Helper()
		if st := hookAs(t, e.client(), lkSecret, event, call, who); st != 204 {
			t.Fatalf("%s: %d", event, st)
		}
	}
	hook("participant_joined", -gail)
	must(t, host.do("PUT", meet+"/door", map[string]any{"open": false}), 200)
	sam := visitor("Sam")
	ask(sam, 409)
	expect("only a guest in the call", 2, 1, "Sam")
	ask(sam, 409)
	ask(visitor("Tom"), 409)
	expect("someone waits already", 2, 1, "Sam")
	decide()
	expect("decided", 2, 0, "")

	// The organiser, then an invited member, in the call: they see it
	// there. Gone from the call, the same visitor's next knock is told.
	for i, who := range []struct {
		name string
		id   int64
	}{{"Uma", owner.ID}, {"Vera", member.ID}} {
		hook("participant_joined", who.id)
		c := visitor(who.name)
		ask(c, 409)
		ask(c, 409)
		expect(who.name+", with someone inside who may let them in", 2+i, 0, "")
		hook("participant_left", who.id)
		ask(c, 409)
		ask(c, 409)
		expect(who.name+", after they left", 3+i, 1, who.name)
		decide()
	}
}
