package httpapi_test

import (
	"fmt"
	"testing"
)

// "Add to calendar" suggestions against the person's calendar and tasks:
// found by time and a similar title, by the markup's UID, a deadline by
// its task; the meeting link read from the message.
func TestMailEventHints(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	cal := int(cals[0].(map[string]any)["id"].(float64))
	ev := must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{
		"title": "Dinner with Test", "start": "2027-12-14T19:30:00", "end": "2027-12-14T21:00:00", "timeZone": "Europe/London",
	}), 201).body
	must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{
		"uid": "res-ABC123", "title": "Flight BA 117", "start": "2027-06-01T08:00:00", "end": "2027-06-01T16:00:00", "timeZone": "Europe/London",
	}), 201)
	must(t, a.do("POST", "/api/v1/tasks", map[string]any{"list": cal, "task": map[string]any{"summary": "Renew passport", "due": "2027-03-01T17:00:00Z"}}), 201)

	r := must(t, a.do("POST", "/api/v1/mail/event-hints", map[string]any{
		"hints": []map[string]any{
			{"title": "Dinner next month?", "start": "2027-12-14T19:30", "timeZone": "Europe/London"},
			{"title": "Dinner next month?", "start": "2027-12-15T19:30", "timeZone": "Europe/London"},
			{"title": "Dentist", "start": "2027-12-14T19:35", "timeZone": "Europe/London"},
			{"uid": "res-ABC123", "title": "Flight", "start": "2027-06-01T09:00", "timeZone": "Europe/London"},
			{"title": "Your passport: renew passport", "start": "2027-03-01T17:00", "timeZone": "Europe/London", "kind": "deadline"},
		},
		"text": `Shall we? <a href="https://meet.google.com/abc-defg-hij">Join</a>`,
	}), 200).body
	found := r["found"].([]any)
	if p, _ := found[0].(map[string]any); p == nil || p["uri"] != ev["uri"] || p["day"] != "2027-12-14" || p["kind"] != "event" {
		t.Fatalf("same time and title: %v", found[0])
	}
	if found[1] != nil || found[2] != nil {
		t.Fatalf("another day or another title matched: %v %v", found[1], found[2])
	}
	if p, _ := found[3].(map[string]any); p == nil || p["day"] != "2027-06-01" {
		t.Fatalf("by UID: %v", found[3])
	}
	if p, _ := found[4].(map[string]any); p == nil || p["kind"] != "task" {
		t.Fatalf("deadline's task: %v", found[4])
	}
	if r["meeting"] != "https://meet.google.com/abc-defg-hij" {
		t.Fatalf("meeting %v", r["meeting"])
	}
	if c := must(t, a.do("POST", "/api/v1/mail/event-hints", map[string]any{"hints": []map[string]any{{"title": "x", "start": "2027-01-01T10:00", "timeZone": "Mars/Base"}}}), 422).code(); c != "bad_zone" {
		t.Fatalf("bad zone: %s", c)
	}
}
