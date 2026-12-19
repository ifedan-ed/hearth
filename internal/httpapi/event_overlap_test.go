package httpapi_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

func TestCalendarCreateRepeatedHour(t *testing.T) {
	ctx := t.Context()
	e := meetingCalendarEnv(t)
	user := e.user("clockowner", false, "user")
	owner, err := e.app.PIM.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := e.app.PIM.DefaultCalendar(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	client := e.client()
	must(t, client.signin("clockowner", pw), 200)
	events := fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal.ID)
	const wall = "2006-01-02T15:04:05"
	first := bookingRepeatedStart(t)
	zone := first.Location().String()
	end := first.Add(2 * time.Hour)

	// A repeated end must be resolved before validating the duration or
	// reserving a room. Both inputs could look valid at the second instant.
	in := pim.Event{Title: "Clock change", TimeZone: "UTC", EndTimeZone: zone,
		End: first.Format(wall), TalkMeeting: pim.MeetingPlugNmeetNew}
	for _, delay := range []time.Duration{0, 15 * time.Minute} {
		in.Start = first.Add(delay).UTC().Format(wall)
		must(t, client.do("POST", events, in), 422)
	}
	for _, input := range []pim.Event{
		{Title: "Missing start", TimeZone: "America/New_York", Start: "2027-03-14T02:30:00", End: "2027-03-14T04:30:00", TalkMeeting: pim.MeetingPlugNmeetNew},
		{Title: "Missing end", TimeZone: "UTC", EndTimeZone: "Europe/Berlin", Start: "2027-03-28T00:30:00", End: "2027-03-28T02:30:00"},
	} {
		if r := must(t, client.do("POST", events, input), 422); r.code() != "calendar_time_gap" {
			t.Fatal("missing clock time was not explained", r.code())
		}
	}
	var count int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM talk_meetings WHERE owner_id=$1", owner.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("invalid duration reserved a room", err)
	}

	in.TimeZone, in.EndTimeZone = zone, ""
	in.Start, in.End = first.Format(wall), end.Format(wall)
	saved := must(t, client.do("POST", events, in), 201).body
	if saved["start"] != first.UTC().Format(wall) || saved["end"] != end.UTC().Format(wall) || saved["timeZone"] != "UTC" {
		t.Fatal("the Calendar editor and saved times disagree")
	}
	views := fmt.Sprintf("/api/v1/pim/events?calendars=%d&from=%s&to=%s", cal.ID, first.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
	var result struct{ Events []pim.View }
	if err := json.Unmarshal(must(t, client.do("GET", views, nil), 200).raw, &result); err != nil ||
		len(result.Events) != 1 || !result.Events[0].Start.Equal(first) || !result.Events[0].End.Equal(end) {
		t.Fatal("calendar grid does not match the first occurrence", err)
	}
	q := store.New(e.app.Pool)
	meeting, _ := saved["talkMeeting"].(string)
	m, err := q.TalkMeetingByToken(ctx, meeting)
	if err != nil || m.PlugnmeetRoomID == nil || m.EndedAt != nil || !m.StartsAt.Equal(first) || m.EndsAt == nil || !m.EndsAt.Equal(end) {
		t.Fatal("room does not match the calendar", err)
	}
	// Plain calendar events still allow zero duration, and never negative.
	in.TalkMeeting = ""
	in.End = in.Start
	zero := must(t, client.do("POST", events, in), 201).body
	if zero["start"] != first.UTC().Format(wall) || zero["start"] != zero["end"] {
		t.Fatal("zero length changed")
	}
	in.End = first.Add(-15 * time.Minute).Format(wall)
	must(t, client.do("POST", events, in), 422)

	// A supplied UID belongs to another source. Edits must preserve its
	// saved interpretation, and the zone of a recurring series.
	in.End = end.Format(wall)
	for _, recurring := range []bool{false, true} {
		if recurring {
			in.UID, in.RRule = "", "FREQ=WEEKLY;COUNT=2"
		} else {
			in.UID = "clock@example.test"
		}
		legacy := must(t, client.do("POST", events, in), 201).body
		if legacy["start"] != in.Start || legacy["end"] != in.End || legacy["timeZone"] != zone {
			t.Fatal("an imported or repeating event lost its zone on creation")
		}
		uri := legacy["uri"].(string)
		read := func() pim.Occurrence {
			t.Helper()
			obj, err := e.app.PIM.Object(ctx, owner, cal, uri)
			occ, ok := pim.FirstOccurrence([]byte(obj.Data), time.UTC)
			if err != nil || !ok {
				t.Fatal("could not read saved occurrence", err)
			}
			return occ
		}
		before := read()
		legacy["title"] = "Updated title"
		updated := must(t, client.do("PUT", events+"/"+uri, map[string]any{"event": legacy, "etag": legacy["etag"]}), 200).body
		after := read()
		if !before.Start.Equal(after.Start) || !before.End.Equal(after.End) || updated["timeZone"] != zone ||
			updated["uid"] != legacy["uid"] || updated["rrule"] != legacy["rrule"] {
			t.Fatal("an edit changed an existing instant, zone, UID or recurrence rule")
		}
	}
}
