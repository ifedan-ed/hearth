package httpapi_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// limitFrom reads "minutes source group" of a person as Administration
// shows it.
func limitFrom(t *testing.T, admin *client, id int64) string {
	t.Helper()
	q := must(t, admin.do("GET", "/api/v1/admin/users/"+itoa(id), nil), 200).body["effectiveMeetingLimit"].(map[string]any)
	g, _ := q["group"].(string)
	return strings.TrimSpace(fmt.Sprintf("%v %v %s", q["limit"], q["source"], g))
}

// How long meetings may last (internal/quota meetings.go): the admin API
// sets it for the site, a group and a person, and the same rule as for
// storage picks one.
func TestMeetingLimitSettings(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	ana := e.user("ana", false, "user")
	bob := e.user("bob", false, "user")
	admin, member := e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, member.signin("bob", pw), 200)

	if v := must(t, admin.do("GET", "/api/v1/admin/meetings", nil), 200).body["meetingLimit"]; v != float64(-1) {
		t.Fatalf("the site's limit at first: %v", v)
	}
	if got := limitFrom(t, admin, ana.ID); got != "-1 none" {
		t.Fatalf("nothing set: %s", got)
	}
	must(t, member.do("PUT", "/api/v1/admin/meeting-limit", map[string]any{"minutes": 5}), 403)
	must(t, admin.do("PUT", "/api/v1/admin/meeting-limit", map[string]any{"minutes": 0}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/meeting-limit", map[string]any{"minutes": 120}), 204)
	if v := must(t, admin.do("GET", "/api/v1/admin/meetings", nil), 200).body["meetingLimit"]; v != float64(120) {
		t.Fatalf("the site's limit: %v", v)
	}
	group := func(name string, minutes int) int64 {
		t.Helper()
		id := int64(must(t, admin.do("POST", "/api/v1/admin/groups", map[string]string{"name": name}), 201).body["id"].(float64))
		must(t, admin.do("PUT", "/api/v1/admin/groups/"+itoa(id)+"/meeting-limit", map[string]any{"minutes": minutes}), 204)
		return id
	}
	short, long := group("Short", 30), group("Long", 45)
	must(t, admin.do("PUT", "/api/v1/admin/groups/999999/meeting-limit", map[string]any{"minutes": 1}), 404)
	if l := must(t, admin.do("GET", "/api/v1/admin/groups", nil), 200); !strings.Contains(string(l.raw), `"meetingLimit":45`) {
		t.Fatalf("groups: %s", l.raw)
	}
	own := func(minutes int, status int) {
		t.Helper()
		must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(ana.ID), map[string]any{"meetingLimit": minutes}), status)
	}
	must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(ana.ID), map[string]any{"groupIds": []int64{short, long}}), 200)
	for _, step := range []struct {
		own  int
		want string
	}{{-1, "45 group Long"}, {20, "20 own"}, {-2, "-1 own"}, {-1, "45 group Long"}} {
		own(step.own, 200)
		if got := limitFrom(t, admin, ana.ID); got != step.want {
			t.Fatalf("own %d: %s, want %s", step.own, got, step.want)
		}
	}
	own(0, 422)
	own(-3, 422)
	if got := limitFrom(t, admin, bob.ID); got != "120 default" {
		t.Fatalf("bob: %s", got)
	}
	must(t, admin.do("PUT", "/api/v1/admin/meeting-limit", map[string]any{"minutes": -1}), 204)
	if got := limitFrom(t, admin, bob.ID); got != "-1 none" {
		t.Fatalf("bob after the site's limit went: %s", got)
	}
}

// A meeting's call ends when it has run for the organiser's limit, its
// link opens again, and nothing else ends: not a call under the limit, an
// interview's, or a chat's.
func TestMeetingLimitEndsCalls(t *testing.T) {
	e, lk := callsEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	limit := func(id int64, minutes any) {
		t.Helper()
		if _, err := e.app.Pool.Exec(t.Context(), `UPDATE users SET meeting_minutes = $2 WHERE id = $1`, id, minutes); err != nil {
			t.Fatal(err)
		}
	}
	// Bob's own limit is no matter of Alice's meetings.
	limit(a.p.User, 30)
	limit(b.p.User, 5)
	begin := func(title string) (string, int64) {
		t.Helper()
		end := time.Now().Add(20 * time.Minute)
		m, err := e.app.Talk.CreateMeeting(t.Context(), a.p.User, title, time.Now(), &end)
		if err != nil {
			t.Fatal(err)
		}
		c := must(t, a.do("POST", "/api/v1/talk/meet/"+m.Token+"/call", map[string]any{"video": false}), 200).body["call"].(map[string]any)
		id := int64(c["id"].(float64))
		hookAs(t, e.client(), lkSecret, "participant_joined", id, a.p.User)
		return m.Token, id
	}
	ran := func(call int64, minutes int) time.Time {
		t.Helper()
		var at time.Time
		if err := e.app.Pool.QueryRow(t.Context(), `UPDATE talk_calls SET started_at = now() - make_interval(mins => $2) WHERE id = $1 RETURNING started_at`, call, minutes).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	view := func(token string) map[string]any {
		t.Helper()
		return must(t, a.do("GET", "/api/v1/talk/meet/"+token, nil), 200).body
	}
	over := func(call int64) bool {
		t.Helper()
		var done bool
		if err := e.app.Pool.QueryRow(t.Context(), `SELECT ended_at IS NOT NULL FROM talk_calls WHERE id = $1`, call).Scan(&done); err != nil {
			t.Fatal(err)
		}
		return done
	}
	long, longCall := begin("Long")
	short, shortCall := begin("Short")
	interview, interviewCall := begin("Interview")
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_meetings SET interview = true WHERE token = $1`, interview); err != nil {
		t.Fatal(err)
	}
	// A chat's call, far over.
	room := createRoom(t, a, "group", "Standup", b.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	must(t, a.send(t, room, 1, "hello", members), 200)
	seq := a.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"x"}`)
	chat := int64(must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", room), map[string]any{"seq": seq, "video": false}), 200).body["call"].(map[string]any)["id"].(float64))

	// The view says when the call ends: the limit's end, or nothing when
	// the link stops before (80 minutes from now).
	at := ran(longCall, 29)
	if got, _ := time.Parse(time.RFC3339, fmt.Sprint(view(long)["callEnds"])); !got.Equal(at.Add(30 * time.Minute)) {
		t.Fatalf("callEnds %v, want %v", view(long)["callEnds"], at.Add(30*time.Minute))
	}
	limit(a.p.User, 200)
	if v := view(long); v["callEnds"] != nil || v["until"] == nil {
		t.Fatalf("the link stops first: %v", v)
	}
	limit(a.p.User, nil)
	if v := view(long); v["callEnds"] != nil {
		t.Fatalf("no limit: %v", v["callEnds"])
	}
	ran(longCall, 600)
	job := func() {
		t.Helper()
		if n, err := e.app.Talk.EndDueMeetings(t.Context()); err != nil || n != 0 {
			t.Fatalf("meetings ended %d %v", n, err)
		}
	}
	job()
	if over(longCall) {
		t.Fatal("ended without a limit")
	}

	limit(a.p.User, 30)
	ran(longCall, 31)
	ran(shortCall, 29)
	ran(interviewCall, 300)
	ran(chat, 300)
	if v := view(interview); v["callEnds"] != nil {
		t.Fatalf("an interview's call has a limit: %v", v["callEnds"])
	}
	job()
	if !over(longCall) || over(shortCall) || over(interviewCall) || over(chat) {
		t.Fatalf("over: long %v short %v interview %v chat %v", over(longCall), over(shortCall), over(interviewCall), over(chat))
	}
	if got := lk.closed(); !strings.Contains(got, fmt.Sprintf("hearth-call-%d", longCall)) || strings.Contains(got, fmt.Sprintf("hearth-call-%d", shortCall)) {
		t.Fatalf("LiveKit closed %s", got)
	}
	// The link still opens, and a new call has the whole time again.
	if v := view(long); v["ended"] != false || v["call"] != nil || v["callEnds"] != nil {
		t.Fatalf("after the call: %v", v)
	}
	c := must(t, a.do("POST", "/api/v1/talk/meet/"+long+"/call", map[string]any{"video": false}), 200).body["call"].(map[string]any)
	if int64(c["id"].(float64)) == longCall || view(long)["callEnds"] == nil {
		t.Fatalf("a second call: %v", c)
	}
	if view(short)["call"] == nil {
		t.Fatal("the short meeting's call is gone")
	}
}

// Calendar refuses a meeting longer than its organiser's may last, for a
// new one, a longer time and a move, and leaves the rest of an event
// saved before the limit to be changed.
func TestMeetingLimitPlanning(t *testing.T) {
	e, _ := callsEnv(t)
	a := newTalker(t, e, "alice")
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	events := fmt.Sprintf("/api/v1/pim/calendars/%d/events", int(cals[0].(map[string]any)["id"].(float64)))
	day := time.Now().UTC().AddDate(0, 0, 7)
	at := func(days int, clock string) string {
		return day.AddDate(0, 0, days).Format("2006-01-02") + "T" + clock + ":00"
	}
	add := func(title, start, end string, extra map[string]any) map[string]any {
		in := map[string]any{"title": title, "start": start, "end": end, "timeZone": "UTC", "talkMeeting": "new"}
		for k, v := range extra {
			in[k] = v
		}
		return in
	}
	old := must(t, a.do("POST", events, add("Old", at(0, "10:00"), at(0, "12:00"), nil)), 201).body
	weekly := must(t, a.do("POST", events, add("Weekly", at(0, "14:00"), at(0, "16:00"), map[string]any{"rrule": "FREQ=DAILY;COUNT=4"})), 201).body

	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO meeting_limit (minutes) VALUES (60) ON CONFLICT (id) DO UPDATE SET minutes = EXCLUDED.minutes`); err != nil {
		t.Fatal(err)
	}
	refused := func(r resp) {
		t.Helper()
		if r.status != 422 || r.code() != "meeting_too_long" || !strings.Contains(string(r.raw), "Meetings can last at most ") {
			t.Fatalf("not refused: %d %s", r.status, r.raw)
		}
	}
	refused(a.do("POST", events, add("New", at(1, "10:00"), at(1, "11:01"), nil)))
	fits := must(t, a.do("POST", events, add("New", at(1, "10:00"), at(1, "11:00"), nil)), 201).body
	// Without a meeting an event is as long as it likes.
	must(t, a.do("POST", events, add("Conference", at(1, "09:00"), at(1, "17:00"), map[string]any{"talkMeeting": ""})), 201)

	put := func(ev map[string]any, body map[string]any, change map[string]any) resp {
		t.Helper()
		next := map[string]any{}
		for k, v := range ev {
			next[k] = v
		}
		for k, v := range change {
			next[k] = v
		}
		in := map[string]any{"event": next, "etag": ev["etag"]}
		for k, v := range body {
			in[k] = v
		}
		return a.do("PUT", events+"/"+ev["uri"].(string), in)
	}
	refused(put(fits, nil, map[string]any{"end": at(1, "12:00")}))
	fits = must(t, put(fits, nil, map[string]any{"start": at(2, "10:00"), "end": at(2, "11:00")}), 200).body
	if fits["start"] != at(2, "10:00") {
		t.Fatalf("moved to %v", fits["start"])
	}
	refused(put(old, nil, map[string]any{"start": at(3, "10:00"), "end": at(3, "12:00")}))
	old = must(t, put(old, nil, map[string]any{"title": "Renamed"}), 200).body
	must(t, put(old, nil, map[string]any{"end": at(0, "11:00")}), 200)

	// One day of a series: its own time is what is compared.
	rid := ""
	list := must(t, a.do("GET", fmt.Sprintf("/api/v1/pim/events?from=%sZ&to=%sZ", at(0, "00:00"), at(5, "00:00")), nil), 200)
	for _, raw := range list.body["events"].([]any) {
		o := raw.(map[string]any)
		if o["uri"] == weekly["uri"] && strings.HasPrefix(fmt.Sprint(o["start"]), at(1, "14:00")[:10]) {
			rid, _ = o["recurrenceId"].(string)
		}
	}
	if rid == "" {
		t.Fatalf("no second day in %s", list.raw)
	}
	second := must(t, a.do("GET", events+"/"+weekly["uri"].(string)+"?recurrenceId="+url.QueryEscape(rid), nil), 200).body
	one := map[string]any{"scope": "this", "recurrenceId": rid}
	refused(put(second, one, map[string]any{"end": at(1, "17:00")}))
	must(t, put(second, one, map[string]any{"title": "Weekly, moved room"}), 200)

	// A meeting for right now is planned for no longer than the limit.
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO meeting_limit (minutes) VALUES (20) ON CONFLICT (id) DO UPDATE SET minutes = EXCLUDED.minutes`); err != nil {
		t.Fatal(err)
	}
	m, err := e.app.Talk.StartNow(t.Context(), a.p.User, "Quick", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := readMeeting(t, e, m.Token); got.ends == nil || got.ends.Sub(got.starts) != 20*time.Minute {
		t.Fatalf("a meeting right now: %+v", got)
	}
	// A plugNmeet or provider choice is checked before anything is made.
	refused(a.do("POST", events, add("Provider", at(1, "10:00"), at(1, "10:30"), map[string]any{"talkMeeting": "new-plugnmeet"})))
	refused(a.do("POST", events, add("Provider", at(1, "10:00"), at(1, "10:30"), map[string]any{"talkMeeting": "new:zoom:" + strings.Repeat("A", 43)})))
}
