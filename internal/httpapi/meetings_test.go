package httpapi_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/meetings"
)

// The Meetings page (internal/meetings; decisions.md, "Meetings, one
// page"): who has which meeting in their lists, what the organiser alone is
// told, how a recording is given, and how a long history is paged.

func meetingTitles(t *testing.T, c *talker, path string) []string {
	t.Helper()
	out := []string{}
	for _, m := range must(t, c.do("GET", "/api/v1/meetings/"+path, nil), 200).body["meetings"].([]any) {
		out = append(out, m.(map[string]any)["title"].(string))
	}
	return out
}

func meetingNamed(t *testing.T, c *talker, path, title string) map[string]any {
	t.Helper()
	for _, m := range must(t, c.do("GET", "/api/v1/meetings/"+path, nil), 200).body["meetings"].([]any) {
		if m := m.(map[string]any); m["title"] == title {
			return m
		}
	}
	t.Fatalf("%s is not in %s: %v", title, path, meetingTitles(t, c, path))
	return nil
}

func sameMeetings(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) && len(got)+len(want) > 0 {
		t.Fatalf("%s: %q, want %q", what, got, want)
	}
}

func TestMeetingsPage(t *testing.T) {
	e, lk := callsEnv(t)
	ctx := t.Context()
	a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol")
	e.setProfile("alice", "Alice Organiser", "alice@example.org")
	e.setProfile("bob", "Bob Member", "bob@example.org")
	e.setProfile("carol", "Carol Outsider", "carol@example.org")
	cal := func(tk *talker) string {
		id := must(t, tk.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64)
		return fmt.Sprintf("/api/v1/pim/calendars/%d/events", int(id))
	}
	at := func(days int, clock string) string {
		return time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02") + "T" + clock + ":00"
	}
	event := func(tk *talker, title string, days int, more map[string]any) map[string]any {
		in := map[string]any{"title": title, "start": at(days, "10:00"), "end": at(days, "11:00"), "timeZone": "UTC"}
		for k, v := range more {
			in[k] = v
		}
		return must(t, tk.do("POST", cal(tk), in), 201).body
	}
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	bob := []map[string]any{{"email": "bob@example.org"}}

	sameMeetings(t, "nothing yet", meetingTitles(t, a, "coming"))
	sameMeetings(t, "nothing yet", meetingTitles(t, a, "past"))

	// Coming: Hearth's own, for the organiser and the one invited; an
	// event's own link; a series by its next time. Not an event without a
	// link, one cancelled, or a web page's address.
	plan := event(a, "Planning", 3, map[string]any{"talkMeeting": "new", "attendees": bob})
	event(a, "Dentist", 1, nil)
	event(a, "Conference", 1, map[string]any{"url": "https://conference.example.org/2027"})
	event(a, "Kitchen", 2, map[string]any{"location": "https://us02web.zoom.us/j/5550100?pwd=x"})
	event(a, "Weekly review", 4, map[string]any{"url": "https://teams.microsoft.com/l/meetup-join/19"})
	event(a, "Called off", 2, map[string]any{"location": "https://meet.google.com/abc-defg-hij", "status": "CANCELLED"})
	event(a, "Weekly", -13, map[string]any{"talkMeeting": "new", "rrule": "FREQ=WEEKLY", "attendees": bob})
	event(c, "Own", 1, map[string]any{"description": "Join: https://example.webex.com/meet/carol."})
	sameMeetings(t, "alice's coming", meetingTitles(t, a, "coming"), "Weekly", "Kitchen", "Planning", "Weekly review")
	sameMeetings(t, "bob's coming", meetingTitles(t, b, "coming"), "Weekly", "Planning")
	sameMeetings(t, "carol's coming", meetingTitles(t, c, "coming"), "Own")
	p := meetingNamed(t, a, "coming", "Planning")
	if p["organising"] != true || p["service"] != "talk" || p["state"] != "open" || p["token"] != plan["talkMeeting"] || p["now"] != false {
		t.Fatalf("alice's planning: %v", p)
	}
	key := p["key"].(string)
	if m := meetingNamed(t, b, "coming", "Planning"); m["organising"] != false || m["organiser"] != "Alice Organiser" || m["key"] != key {
		t.Fatalf("bob's planning: %v", m)
	}
	w := meetingNamed(t, a, "coming", "Weekly")
	if w["repeats"] != true || w["start"] != at(1, "10:00")+"Z" || w["end"] != at(1, "11:00")+"Z" {
		t.Fatalf("a series by its next time: %v", w)
	}
	if m := meetingNamed(t, a, "coming", "Kitchen"); m["service"] != "zoom" || m["url"] != "https://us02web.zoom.us/j/5550100?pwd=x" || m["token"] != nil {
		t.Fatalf("an event's own link: %v", m)
	}

	// One of them: the people invited, each one's own calendar event.
	// Nobody else's, whatever the key: as one that is not there.
	d := must(t, a.do("GET", "/api/v1/meetings/"+key, nil), 200).body
	if d["past"] != false || len(d["invited"].([]any)) != 1 || !strings.HasSuffix(d["event"].(string), "/"+plan["uri"].(string)+"/") || d["canDelete"] != false {
		t.Fatalf("one meeting: %v", d)
	}
	if bd := must(t, b.do("GET", "/api/v1/meetings/"+key, nil), 200).body; bd["counted"] != false || bd["came"] != nil {
		t.Fatalf("bob's view: %v", bd)
	}
	kitchen := meetingNamed(t, a, "coming", "Kitchen")["key"].(string)
	for _, k := range []string{key, kitchen, "m999999", "e999999", "b1", "m1.1", "x1", "m", "m-1", "none"} {
		if r := c.do("GET", "/api/v1/meetings/"+k, nil); r.status != 404 {
			t.Fatalf("carol's %s: %d", k, r.status)
		}
	}
	must(t, b.do("GET", "/api/v1/meetings/"+kitchen, nil), 404)

	// Held: Bob and a guest come (Bob twice), Carol by the link alone,
	// which lists nothing for her. While someone is in it, it is on now.
	tok := plan["talkMeeting"].(string)
	meet := "/api/v1/talk/meet/" + tok
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	call := int64(must(t, b.do("POST", meet+"/call", map[string]any{"video": true}), 200).body["call"].(map[string]any)["id"].(float64))
	anon := e.client()
	must(t, anon.do("POST", meet+"/guest", map[string]any{"name": "Gail Guest"}), 200)
	var gid int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT id FROM talk_guests WHERE name = 'Gail Guest'`).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	for _, who := range []int64{b.p.User, -gid, b.p.User, c.p.User} {
		if st := hookAs(t, anon, lkSecret, "participant_joined", call, who); st != 204 {
			t.Fatalf("hook %d", st)
		}
	}
	sql(`UPDATE talk_meetings SET starts_at = now() - interval '2 hours', ends_at = now() - interval '1 minute', expires_at = now() + interval '59 minutes' WHERE token = $1`, tok)
	if m := meetingNamed(t, a, "coming", "Planning"); m["now"] != true {
		t.Fatalf("past its end with people in it: %v", m)
	}
	sameMeetings(t, "not over yet", meetingTitles(t, a, "past"))
	must(t, a.do("DELETE", "/api/v1/meetings/"+key, nil), 409)
	lk.inRoom(call)
	sql(`UPDATE talk_calls SET ended_at = now(), people = '{}' WHERE id = $1`, call)
	sameMeetings(t, "over", meetingTitles(t, a, "past"), "Planning")
	sameMeetings(t, "over for bob", meetingTitles(t, b, "past"), "Planning")
	sameMeetings(t, "carol came by the link alone", meetingTitles(t, c, "past"))
	if m := meetingNamed(t, a, "past", "Planning"); m["people"] != 3.0 || m["state"] != "ended" {
		t.Fatalf("alice's past: %v", m)
	}
	if m := meetingNamed(t, b, "past", "Planning"); m["people"] != nil {
		t.Fatalf("bob is told how many came: %v", m)
	}
	d = must(t, a.do("GET", "/api/v1/meetings/"+key, nil), 200).body
	if got := fmt.Sprint(d["came"]); d["counted"] != true || got != "[map[name:Bob Member] map[name:Carol Outsider] map[guest:true name:Gail Guest]]" {
		t.Fatalf("who came: %v", d)
	}
	// The end deletes the room and its guests; who came stays.
	sql(`UPDATE talk_meetings SET expires_at = now() - interval '1 minute' WHERE token = $1`, tok)
	if _, err := e.app.Talk.EndDueMeetings(ctx); err != nil {
		t.Fatal(err)
	}
	if m := meetingNamed(t, a, "past", "Planning"); m["people"] != 3.0 {
		t.Fatalf("after the end: %v", m)
	}

	// Recording was allowed: the organiser reads that a video may still
	// come, until one has; the person invited does not.
	likely := func(tk *talker) any {
		return must(t, tk.do("GET", "/api/v1/meetings/"+key, nil), 200).body["recordingLikely"]
	}
	if likely(a) != false {
		t.Fatal("a video may come of a meeting that allowed none")
	}
	sql(`UPDATE talk_meetings SET bigbluebutton_recording = true WHERE token = $1`, tok)
	if likely(a) != true || likely(b) != false {
		t.Fatalf("a video may come: alice %v, bob %v", likely(a), likely(b))
	}

	// Its recording: the organiser's file; Bob's once it is shared.
	au := files.User{ID: a.p.User, Username: "alice"}
	done, err := e.app.Files.WriteEntry(ctx, au, "/Planning.mp4", strings.NewReader("video"), 5, files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sql(`INSERT INTO plugnmeet_recordings (connection_id, record_id, room_id, owner_id, meeting_id, title, recorded_at, state, file_id, file_name, due_at)
		SELECT 'x', 'one', 'r', owner_id, id, title, now(), 'saved', $2::bigint, 'Planning.mp4', NULL::timestamptz FROM talk_meetings WHERE token = $1`, tok, done.Node.ID)
	recs := func(tk *talker) []any {
		return must(t, tk.do("GET", "/api/v1/meetings/"+key, nil), 200).body["files"].([]any)
	}
	if r := recs(a); len(r) != 1 || r[0].(map[string]any)["waiting"] != 1.0 || r[0].(map[string]any)["shared"] != 0.0 || len(recs(b)) != 0 {
		t.Fatalf("recordings before sharing: %v, bob %v", r, recs(b))
	}
	if likely(a) != false {
		t.Fatal("still waiting for the video that came")
	}
	if m := meetingNamed(t, b, "past", "Planning"); m["recordings"] != nil {
		t.Fatalf("bob is told of a recording: %v", m)
	}
	share := fmt.Sprintf("/api/v1/meetings/%s/recordings/%d/share", key, done.Node.ID)
	must(t, b.do("POST", share, nil), 404)
	must(t, c.do("POST", share, nil), 404)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/meetings/%s/recordings/%d/share", key, done.Node.ID+1000), nil), 404)
	for range 2 { // again changes nothing
		if r := must(t, a.do("POST", share, nil), 200).body["files"].([]any); r[0].(map[string]any)["waiting"] != 0.0 || r[0].(map[string]any)["shared"] != 1.0 {
			t.Fatalf("after sharing: %v", r)
		}
	}
	if sh := must(t, a.do("GET", "/api/v1/shares?path=/Planning.mp4", nil), 200).body["shares"].([]any); len(sh) != 1 || sh[0].(map[string]any)["permissions"] != float64(files.PermRead) {
		t.Fatalf("the share is not an ordinary one, view only: %v", sh)
	}
	if len(recs(b)) != 1 || meetingNamed(t, b, "past", "Planning")["recordings"] != 1.0 {
		t.Fatal("bob does not see the shared recording")
	}

	// A series' past times are those people came to.
	weekly := meetingNamed(t, a, "coming", "Weekly")
	wt := weekly["token"].(string)
	wc := int64(must(t, a.do("POST", "/api/v1/talk/meet/"+wt+"/call", map[string]any{"video": false}), 200).body["call"].(map[string]any)["id"].(float64))
	hookAs(t, anon, lkSecret, "participant_joined", wc, a.p.User)
	if m := meetingNamed(t, a, "coming", "Weekly"); m["now"] != true {
		t.Fatalf("the series is on now: %v", m)
	}
	sql(`UPDATE talk_calls SET ended_at = now(), people = '{}' WHERE id = $1`, wc)
	sql(`UPDATE talk_meeting_times SET held_at = date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' - interval '6 days' + interval '9 hours 55 minutes', seen_at = now() - interval '6 days'
		WHERE meeting_id = (SELECT id FROM talk_meetings WHERE token = $1)`, wt)
	wc = int64(must(t, a.do("POST", "/api/v1/talk/meet/"+wt+"/call", map[string]any{"video": false}), 200).body["call"].(map[string]any)["id"].(float64))
	hookAs(t, anon, lkSecret, "participant_joined", wc, a.p.User)
	sameMeetings(t, "the time going on is not past", meetingTitles(t, a, "past"), "Planning", "Weekly")
	sql(`UPDATE talk_calls SET ended_at = now(), people = '{}' WHERE id = $1`, wc)
	sameMeetings(t, "two times held", meetingTitles(t, a, "past"), "Weekly", "Planning", "Weekly")
	sameMeetings(t, "two times held, for bob", meetingTitles(t, b, "past"), "Weekly", "Planning", "Weekly")
	held := must(t, a.do("GET", "/api/v1/meetings/past", nil), 200).body["meetings"].([]any)[2].(map[string]any)
	if held["start"] != at(-6, "10:00")+"Z" || held["end"] != at(-6, "11:00")+"Z" || held["people"] != 1.0 {
		t.Fatalf("a time held, as planned: %v", held)
	}
	must(t, c.do("GET", "/api/v1/meetings/"+held["key"].(string), nil), 404)
	must(t, b.do("DELETE", "/api/v1/meetings/"+held["key"].(string), nil), 403)
	must(t, a.do("DELETE", "/api/v1/meetings/"+held["key"].(string), nil), 204)
	sameMeetings(t, "one time deleted", meetingTitles(t, a, "past"), "Weekly", "Planning")

	// Cancelled before it began: in nobody's list.
	off := event(a, "Off", 5, map[string]any{"talkMeeting": "new", "attendees": bob})
	must(t, a.do("DELETE", cal(a)+"/"+off["uri"].(string), nil), 204)
	for _, tk := range []*talker{a, b} {
		if l := append(meetingTitles(t, tk, "coming"), meetingTitles(t, tk, "past")...); slices.Contains(l, "Off") {
			t.Fatalf("a cancelled meeting is listed: %v", l)
		}
	}

	// Started now, by a service that is there.
	now := must(t, a.do("POST", "/api/v1/meetings", map[string]any{"title": "Quick word", "service": "talk"}), 201).body
	if m := meetingNamed(t, a, "coming", "Quick word"); m["now"] != true || m["token"] != now["token"] || meetingTitles(t, a, "coming")[0] != "Quick word" {
		t.Fatalf("started now: %v", m)
	}
	for _, s := range []string{"", "zoom", "new:zoom", "new:zoom:" + strings.Repeat("x", 43), "plugnmeet", "new:bigbluebutton:" + strings.Repeat("0", 64)} {
		if r := a.do("POST", "/api/v1/meetings", map[string]any{"title": "No", "service": s}); r.status < 400 || r.status == 500 {
			t.Fatalf("service %q: %d", s, r.status)
		}
	}
	sameMeetings(t, "find", meetingTitles(t, a, "past?q=plann"), "Planning")
	sameMeetings(t, "find nothing by a pattern", meetingTitles(t, a, "past?q=%25"))

	// Bob's account goes: with it his lists, his place among the invited
	// and his line among who came.
	sql(`DELETE FROM users WHERE id = $1`, b.p.User)
	d = must(t, a.do("GET", "/api/v1/meetings/"+key, nil), 200).body
	if len(d["came"].([]any)) != 2 || len(d["invited"].([]any)) != 0 || strings.Contains(fmt.Sprint(d), "Bob") {
		t.Fatalf("after bob's account went: %v", d)
	}

	// Deleted by its organiser: gone with who came; the file, the event and
	// the audit log's entry stay.
	must(t, a.do("DELETE", "/api/v1/meetings/"+key, nil), 204)
	must(t, a.do("GET", "/api/v1/meetings/"+key, nil), 404)
	must(t, a.do("GET", cal(a)+"/"+plan["uri"].(string), nil), 200)
	var left, noted int
	if err := e.app.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM talk_meetings WHERE token = $1), (SELECT count(*) FROM audit_log WHERE action = $2)`, tok, meetings.AuditDeleted).Scan(&left, &noted); err != nil {
		t.Fatal(err)
	}
	if left != 0 || noted != 2 {
		t.Fatalf("%d rows left, %d audit entries, want 0 and 2", left, noted)
	}
	if n, err := e.app.Files.ByIDs(ctx, au, []int64{done.Node.ID}); err != nil || len(n) != 1 {
		t.Fatalf("the recording's file: %v %v", n, err)
	}
	// Someone whose own account goes takes their meetings along.
	sql(`DELETE FROM users WHERE id = $1`, a.p.User)
}

// Every line can be taken off its person's own page (Remove): an event of
// their calendar and a meeting they were invited to, coming or past, a
// series with all its times. It stays gone, for them alone, and what it
// names stays. What they organise is ended or deleted instead, also when
// it was ended before its time was up.
func TestMeetingsRemove(t *testing.T) {
	e, _ := callsEnv(t)
	ctx := t.Context()
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	e.setProfile("bob", "Bob Member", "bob@example.org")
	calendar := func(tk *talker) string {
		return fmt.Sprint(int64(must(t, tk.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64)))
	}
	cal := "/api/v1/pim/calendars/" + calendar(a) + "/events"
	event := func(title string, days int, more map[string]any) string {
		day := time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02")
		in := map[string]any{"title": title, "start": day + "T10:00:00", "end": day + "T11:00:00", "timeZone": "UTC"}
		for k, v := range more {
			in[k] = v
		}
		return cal + "/" + must(t, a.do("POST", cal, in), 201).body["uri"].(string)
	}
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(tk *talker, key string, want int) {
		t.Helper()
		must(t, tk.do("POST", "/api/v1/meetings/"+key+"/remove", nil), want)
	}
	link := func(rule string) map[string]any {
		return map[string]any{"location": "https://teams.microsoft.com/l/meetup-join/19", "rrule": rule}
	}
	key := func(tk *talker, path, title string) string {
		t.Helper()
		return meetingNamed(t, tk, path, title)["key"].(string)
	}

	// Events with a link of their own: one to come, one that repeats, one over.
	one, weekly := event("One", 2, link("")), event("Weekly", 1, link("FREQ=WEEKLY"))
	event("Over", -3, link(""))
	event("Stays", 3, link(""))
	sameMeetings(t, "coming", meetingTitles(t, a, "coming"), "Weekly", "One", "Stays")
	for path, titles := range map[string][]string{"coming": {"One", "Weekly"}, "past": {"Over"}} {
		for _, title := range titles {
			k := key(a, path, title)
			remove(b, k, 404)
			remove(a, k, 204)
			must(t, a.do("GET", "/api/v1/meetings/"+k, nil), 404)
			remove(a, k, 404)
		}
	}
	sameMeetings(t, "coming after", meetingTitles(t, a, "coming"), "Stays")
	sameMeetings(t, "past after", meetingTitles(t, a, "past"))
	// They stay in Calendar, and off the page when changed or moved to
	// another calendar.
	ev := must(t, a.do("GET", one, nil), 200).body
	ev["title"] = "One, renamed"
	must(t, a.do("PUT", one, map[string]any{"event": ev, "scope": "all"}), 200)
	other := must(t, a.do("POST", "/api/v1/pim/collections", map[string]any{"kind": "calendar", "name": "Other"}), 201).body["id"].(float64)
	must(t, a.do("POST", weekly+"/move", map[string]any{"to": other}), 200)
	sameMeetings(t, "coming after changes", meetingTitles(t, a, "coming"), "Stays")

	// Meetings made here, with Bob invited: his list alone changes.
	with := func(rule string) map[string]any {
		return map[string]any{"talkMeeting": "new", "rrule": rule, "attendees": []map[string]any{{"email": "bob@example.org"}}}
	}
	event("Plan", 4, with(""))
	event("Series", -13, with("FREQ=WEEKLY"))
	sql(`INSERT INTO talk_meeting_times (meeting_id, held_at) SELECT id, now() - d * interval '1 day' FROM talk_meetings, unnest(ARRAY[13, 6]) d WHERE title = 'Series'`)
	sameMeetings(t, "bob's past", meetingTitles(t, b, "past"), "Series", "Series")
	remove(b, key(b, "past", "Series"), 204)
	sameMeetings(t, "bob's past without one time", meetingTitles(t, b, "past"), "Series")
	sameMeetings(t, "the series goes on for bob", meetingTitles(t, b, "coming"), "Series", "Plan")
	remove(b, key(b, "coming", "Series"), 204)
	remove(b, key(b, "coming", "Plan"), 204)
	sameMeetings(t, "bob's coming, all removed", meetingTitles(t, b, "coming"))
	sameMeetings(t, "bob's past, the series removed", meetingTitles(t, b, "past"))
	sameMeetings(t, "alice's coming", meetingTitles(t, a, "coming"), "Series", "Stays", "Plan")
	sameMeetings(t, "alice's past", meetingTitles(t, a, "past"), "Series", "Series")
	remove(a, key(a, "coming", "Plan"), 409)
	remove(a, key(a, "past", "Series"), 409)

	// Ended by its organiser before its time was up: over, and deleted at once.
	tok := must(t, a.do("POST", "/api/v1/meetings", map[string]any{"title": "Quick word", "service": "talk"}), 201).body["token"].(string)
	sql(`INSERT INTO talk_meeting_times (meeting_id) SELECT id FROM talk_meetings WHERE token = $1`, tok)
	must(t, a.do("POST", "/api/v1/talk/meet/"+tok+"/end", nil), 204)
	k := key(a, "past", "Quick word")
	if d := must(t, a.do("GET", "/api/v1/meetings/"+k, nil), 200).body; d["canDelete"] != true {
		t.Fatalf("ended early: %v", d)
	}
	must(t, a.do("DELETE", "/api/v1/meetings/"+k, nil), 204)
	sameMeetings(t, "deleted", meetingTitles(t, a, "past"), "Series", "Series")

	// What was removed goes with the event, the meeting and the person.
	left := func(want int) {
		t.Helper()
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM meetings_removed`).Scan(&n); err != nil || n != want {
			t.Fatalf("%d rows of what was removed, want %d: %v", n, want, err)
		}
	}
	left(6)
	must(t, a.do("DELETE", one, nil), 204)
	left(5)
	sql(`DELETE FROM talk_meetings WHERE title = 'Series'`)
	left(3)
	sql(`DELETE FROM users WHERE id = $1`, b.p.User)
	left(2)
}

// A long history comes a page at a time, each meeting once and newest
// first over all the places meetings are kept, equal times included.
func TestMeetingsPaging(t *testing.T) {
	e, _ := callsEnv(t)
	ctx := t.Context()
	a := newTalker(t, e, "alice")
	e.user("bob", false, "user")
	cal := int64(must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	// 6,000 meetings of a year: her own, those she was invited to, and
	// others' that are not hers; then bookings at her own link (one
	// cancelled) and an event with a link of its own at the same times.
	for _, q := range []string{
		`INSERT INTO talk_meetings (token, owner_id, title, starts_at, ends_at, expires_at, ended_at, invitees)
		 SELECT lpad(i::text, 22, '0'), CASE WHEN i % 3 = 0 THEN $1 ELSE (SELECT id FROM users WHERE username = 'bob') END, 'Meeting ' || i,
		   now() - i * interval '80 minutes', now() - i * interval '80 minutes' + interval '30 minutes', now(), now(), CASE WHEN i % 3 = 1 THEN ARRAY[$1::bigint] ELSE '{}' END
		 FROM generate_series(1, 6000) i`,
		`INSERT INTO appt_bookings (owner_id, title, starts_at, ends_at, name, email, zone, answers, status, token_hash, event_uid, event_uri, booked_link)
		 SELECT $1::bigint, 'Booked', m.starts_at, m.ends_at, 'Sam ' || m.id, 'sam@hearth.test', 'UTC', '[]', CASE WHEN m.title = 'Meeting 9' THEN 'cancelled' ELSE 'booked' END,
		   sha256(m.token::bytea), 'appt-' || m.id, m.id || '.ics', 'https://meet.example.net/alice'
		 FROM talk_meetings m WHERE m.title IN ('Meeting 3', 'Meeting 6', 'Meeting 9', 'Meeting 30')`,
	} {
		if _, err := e.app.Pool.Exec(ctx, q, a.p.User); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now().UTC().Add(-3 * 80 * time.Minute)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{"title": "Linked", "start": start.Format("2006-01-02T15:04:05"),
		"end": start.Add(time.Hour).Format("2006-01-02T15:04:05"), "timeZone": "UTC", "location": "https://us02web.zoom.us/j/1"}), 201)
	if _, err := e.app.Pool.Exec(ctx, `ANALYZE talk_meetings`); err != nil {
		t.Fatal(err)
	}
	// Forty of the newest she was invited to are off her page: the pages
	// stay full without them.
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO meetings_removed (user_id, meeting_id)
		SELECT $1::bigint, id FROM talk_meetings WHERE invitees @> ARRAY[$1::bigint] ORDER BY starts_at DESC LIMIT 40`, a.p.User); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	last, after, pages := time.Now(), "", 0
	began := time.Now()
	var links, booked int
	for {
		r := must(t, a.do("GET", "/api/v1/meetings/past?after="+after, nil), 200).body
		pages++
		if n := len(r["meetings"].([]any)); n != 30 && r["next"] != nil {
			t.Fatalf("page %d has %d", pages, n)
		}
		for _, x := range r["meetings"].([]any) {
			m := x.(map[string]any)
			at, err := time.Parse(time.RFC3339Nano, m["start"].(string))
			if err != nil || at.After(last.Add(time.Second)) || seen[m["key"].(string)] {
				t.Fatalf("page %d out of order or twice: %v after %v", pages, m, last)
			}
			last, seen[m["key"].(string)] = at, true
			if m["service"] == "zoom" {
				links++
			}
			if strings.HasPrefix(m["title"].(string), "Booked: Sam") {
				booked++
			}
		}
		if after, _ = r["next"].(string); after == "" {
			break
		}
	}
	t.Logf("%d meetings in %d pages, %v a page", len(seen), pages, time.Since(began)/time.Duration(pages))
	if len(seen) != 4000-40+3+1 || links != 1 || booked != 3 {
		t.Fatalf("%d meetings, %d with a link, %d booked", len(seen), links, booked)
	}
	must(t, a.do("GET", "/api/v1/meetings/past?after=nonsense", nil), 422)
	sameMeetings(t, "the oldest is found", meetingTitles(t, a, "past?q=Meeting%205998"), "Meeting 5998")
}
