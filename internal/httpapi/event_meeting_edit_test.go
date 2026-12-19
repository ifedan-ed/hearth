package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

func meetingEditor(t *testing.T, e *env) (*client, pim.User, pim.Collection, string) {
	t.Helper()
	user := e.user("meetingowner", false, "user")
	owner, err := e.app.PIM.UserByID(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := e.client()
	must(t, c.signin("meetingowner", pw), 200)
	id := int64(must(t, c.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	calendar, err := e.app.PIM.Collection(t.Context(), owner, id)
	if err != nil {
		t.Fatal(err)
	}
	return c, owner, calendar, fmt.Sprintf("/api/v1/pim/calendars/%d/events", id)
}

// Count ended rows too. A preflight refusal must allocate nothing, and
// after a failed save both the meeting and its backing room must close.
func checkCalendarRooms(t *testing.T, e *env, owner int64, wantTotal, wantLive int) {
	t.Helper()
	var total, active, rooms int
	err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*),
		count(*) FILTER (WHERE ended_at IS NULL OR room_id IS NOT NULL),
		(SELECT count(*) FROM talk_rooms WHERE kind='meeting' AND created_by=$1)
		FROM talk_meetings WHERE owner_id=$1`, owner).Scan(&total, &active, &rooms)
	if err != nil || total != wantTotal || active != wantLive || rooms != wantLive {
		t.Fatalf("got %d meetings, %d active and %d rooms, want %d total and %d live: %v", total, active, rooms, wantTotal, wantLive, err)
	}
}

func TestPlugNmeetRecurringEdits(t *testing.T) {
	e := meetingCalendarEnv(t)
	c, owner, calendar, root := meetingEditor(t, e)
	day := time.Now().UTC().AddDate(0, 0, 7)
	start := day.Format("2006-01-02")
	rid := day.AddDate(0, 0, 1).Format("2006-01-02") + "T09:00:00Z"
	series := must(t, c.do("POST", root, map[string]any{
		"title": "Planning", "start": start + "T09:00:00", "end": start + "T10:00:00",
		"timeZone": "UTC", "rrule": "FREQ=DAILY;COUNT=4",
	}), 201).body
	path := root + "/" + series["uri"].(string)
	one := must(t, c.do("GET", path+"?recurrenceId="+rid, nil), 200).body
	one["title"] = "One date"
	one = must(t, c.do("PUT", path, map[string]any{"event": one, "scope": "this", "recurrenceId": rid, "etag": one["etag"]}), 200).body
	one["talkMeeting"] = pim.MeetingPlugNmeetNew
	delete(one, "rrule")
	for _, scope := range []string{"this", "following", "all"} {
		r := must(t, c.do("PUT", path, map[string]any{"event": one, "scope": scope, "recurrenceId": rid, "etag": one["etag"]}), 422)
		if r.code() != "plugnmeet_series" {
			t.Fatalf("wrong refusal for %s: %s", scope, r.code())
		}
	}
	// No recurrence clues at all in the update. The stored series still
	// controls whether this event is eligible for an external room.
	delete(one, "recurrenceId")
	one["rrule"] = ""
	if r := must(t, c.do("PUT", path, map[string]any{"event": one, "scope": "all"}), 422); r.code() != "plugnmeet_series" {
		t.Fatal("clearing the submitted rule bypassed stored recurrence")
	}
	one["talkMeeting"] = pim.MeetingNew
	refused := must(t, c.do("PUT", path, map[string]any{"event": one, "scope": "this", "recurrenceId": rid}), 422)
	if refused.code() != "meeting_occurrence" {
		t.Fatal("a fresh Talk room could be created on an override alone")
	}
	for _, action := range []string{"All events", "This and following", "Add Talk meeting"} {
		if !strings.Contains(refused.body["message"].(string), action) {
			t.Errorf("missing guidance about %s", action)
		}
	}
	// A missing occurrence ID must not silently turn "this event" into
	// a room shared with the entire series.
	if r := must(t, c.do("PUT", path, map[string]any{"event": one, "scope": "this"}), 422); r.code() != "meeting_occurrence" {
		t.Fatal("an incomplete single-date request was applied to the whole series")
	}
	current := must(t, c.do("GET", path, nil), 200).body
	if current["etag"] != one["etag"] || current["rrule"] != series["rrule"] {
		t.Fatal("a refused edit changed the series")
	}
	// Other calendar clients also send explicit dates or individual
	// invitations without any master. Neither needs an RRULE.
	for kind, part := range map[string]string{"dates": "RDATE:20270504T090000Z", "detached": "RECURRENCE-ID:20270502T090000Z"} {
		data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:" + kind +
			"\r\nDTSTAMP:20270101T000000Z\r\nDTSTART:20270502T090000Z\r\nDTEND:20270502T100000Z\r\n" + part +
			"\r\nSUMMARY:Imported\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		o, _, err := e.app.PIM.PutObject(t.Context(), owner, calendar, kind+".ics", []byte(data), pim.Put{IfNoneMatch: true})
		if err != nil {
			t.Fatal(err)
		}
		target := root + "/" + o.URI
		ev := must(t, c.do("GET", target, nil), 200).body
		ev["talkMeeting"] = pim.MeetingPlugNmeetNew
		if r := must(t, c.do("PUT", target, map[string]any{"event": ev, "scope": "all"}), 422); r.code() != "plugnmeet_series" {
			t.Errorf("%s was not recognised as a recurring event", kind)
		}
		if kind == "detached" {
			ev["talkMeeting"] = pim.MeetingNew
			if r := must(t, c.do("PUT", target, map[string]any{"event": ev, "scope": "all"}), 422); r.code() != "meeting_detached" {
				t.Fatal("unbound Talk room on a detached invitation")
			}
		}
	}
	checkCalendarRooms(t, e, owner.ID, 0, 0)
	// After explicitly saving a one-off it can get a plugNmeet meeting.
	current["rrule"] = ""
	single := must(t, c.do("PUT", path, map[string]any{"event": current, "scope": "all", "etag": current["etag"]}), 200).body
	single["talkMeeting"] = pim.MeetingPlugNmeetNew
	must(t, c.do("PUT", path, map[string]any{"event": single, "etag": current["etag"]}), 412)
	checkCalendarRooms(t, e, owner.ID, 0, 0)
	saved := must(t, c.do("PUT", path, map[string]any{"event": single, "scope": "all"}), 200).body
	if m := readMeeting(t, e, saved["talkMeeting"].(string)); m.ends == nil || m.expires == nil || m.ended != nil {
		t.Fatal("single event's meeting was not scheduled")
	}
	checkCalendarRooms(t, e, owner.ID, 1, 1)
}

// Force the second write of one split to violate the collection's unique
// UID constraint. The real HTTP, meeting and PIM transactions still run.
type conflictingMeetingUID string

func (uid conflictingMeetingUID) BeforeStore(_ context.Context, _ pim.User, _ pim.Collection, old *pim.Object, data []byte, _ string) ([]byte, error) {
	if old != nil || !strings.Contains(string(data), "SUMMARY:Colliding split") {
		return data, nil
	}
	cal, err := pim.ParseICS(data)
	if err != nil {
		return nil, err
	}
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent {
			c.Props.Get(ical.PropUID).Value = string(uid)
		}
	}
	return pim.EncodeICS(cal)
}

func TestTalkMeetingSplitRollback(t *testing.T) {
	e := meetingCalendarEnv(t)
	c, owner, _, root := meetingEditor(t, e)
	day := time.Now().UTC().AddDate(0, 0, 6)
	start := day.Format("2006-01-02")
	rid := day.AddDate(0, 0, 1).Format("2006-01-02") + "T09:00:00Z"
	series := must(t, c.do("POST", root, map[string]any{
		"title": "Planning", "start": start + "T09:00:00", "end": start + "T10:00:00",
		"timeZone": "UTC", "rrule": "FREQ=DAILY;COUNT=4",
	}), 201).body
	path := root + "/" + series["uri"].(string)
	one := must(t, c.do("GET", path+"?recurrenceId="+rid, nil), 200).body
	one["talkMeeting"] = pim.MeetingNew
	one["title"] = "Colliding split"
	e.app.PIM.AddGuard(conflictingMeetingUID(series["uid"].(string)))
	save := func() resp {
		return c.do("PUT", path, map[string]any{"event": one, "scope": "following", "recurrenceId": rid, "etag": series["etag"]})
	}
	if r := must(t, save(), 409); r.code() != "uid_conflict" {
		t.Fatal("expected second insert to fail on its UID")
	}
	checkCalendarRooms(t, e, owner.ID, 1, 0)
	if old := must(t, c.do("GET", path, nil), 200).body; old["etag"] != series["etag"] || old["rrule"] != series["rrule"] || old["talkMeeting"] != nil {
		t.Fatal("a rolled-back split changed the series")
	}
	// A new external room must be retired on a failed one-off insert too.
	r := must(t, c.do("POST", root, map[string]any{
		"uid": series["uid"], "title": "Duplicate", "start": start + "T14:00:00", "end": start + "T15:00:00",
		"timeZone": "UTC", "talkMeeting": pim.MeetingPlugNmeetNew,
	}), 409)
	if r.code() != "uid_conflict" {
		t.Fatal("expected a duplicate UID")
	}
	checkCalendarRooms(t, e, owner.ID, 2, 0)
	one["title"] = "Revised planning"
	next := must(t, save(), 200).body
	checkCalendarRooms(t, e, owner.ID, 3, 1)
	token := next["talkMeeting"].(string)
	if m := readMeeting(t, e, token); m.room == nil || m.ended != nil || m.ends == nil || m.expires == nil {
		t.Fatal("the successful retry did not bind a fresh room to the second half")
	}
	// A refused split must never end the existing series' room.
	path = root + "/" + next["uri"].(string)
	rid = day.AddDate(0, 0, 2).Format("2006-01-02") + "T09:00:00Z"
	one = must(t, c.do("GET", path+"?recurrenceId="+rid, nil), 200).body
	one["title"] = "Another change"
	r = must(t, c.do("PUT", path, map[string]any{"event": one, "scope": "following", "recurrenceId": rid, "etag": next["etag"]}), 422)
	if r.code() != "meeting_series_split" || readMeeting(t, e, token).ended != nil {
		t.Fatal("a refused split changed the saved room")
	}
	checkCalendarRooms(t, e, owner.ID, 3, 1)
	one["talkMeeting"] = ""
	without := must(t, c.do("PUT", path, map[string]any{"event": one, "scope": "following", "recurrenceId": rid, "etag": next["etag"]}), 200)
	if without.body["talkMeeting"] != nil || without.body["url"] != nil || readMeeting(t, e, token).ended != nil {
		t.Fatal("removing the link on the new half affected the original room")
	}
	checkCalendarRooms(t, e, owner.ID, 3, 1)
}
