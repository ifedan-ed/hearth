package httpapi_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// The calendar API end to end: make an event, see it in a view, change
// one occurrence, answer for oneself, share read-only, export and import,
// free/busy and suggestions.
func TestCalendarAPI(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	e.user("bob", false, "user")
	a, b := e.client(), e.client()
	must(t, a.signin("ada", pw), 200)
	must(t, b.signin("bob", pw), 200)
	must(t, a.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada", "email": "ada@example.org"}), 200)
	bobID := int(must(t, b.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Bob Builder", "email": "bob@example.org"}), 200).body["id"].(float64))

	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	cal := int(cals[0].(map[string]any)["id"].(float64))
	ev := must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{
		"title": "Yoga", "start": "2026-06-01T18:00:00", "end": "2026-06-01T19:00:00", "timeZone": "Europe/Berlin",
		"rrule": "FREQ=WEEKLY;COUNT=4", "attendees": []map[string]any{{"email": "bob@example.org", "name": "Bob Builder"}},
	}), 201).body
	uri := ev["uri"].(string)
	if ev["organizer"].(map[string]any)["email"] != "ada@example.org" {
		t.Fatalf("organizer %v", ev["organizer"])
	}
	q := "/api/v1/pim/events?from=" + url.QueryEscape("2026-06-01T00:00:00Z") + "&to=" + url.QueryEscape("2026-07-01T00:00:00Z")
	views := must(t, a.do("GET", q, nil), 200).body["events"].([]any)
	if len(views) != 4 || views[0].(map[string]any)["start"] != "2026-06-01T16:00:00Z" {
		t.Fatalf("%v", views)
	}
	rid := views[1].(map[string]any)["recurrenceId"].(string)
	one := must(t, a.do("GET", fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s?recurrenceId=%s", cal, uri, url.QueryEscape(rid)), nil), 200).body
	one["start"], one["end"] = "2026-06-08T19:00:00", "2026-06-08T20:00:00"
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s", cal, uri), map[string]any{
		"event": one, "scope": "this", "recurrenceId": rid}), 200)
	views = must(t, a.do("GET", q, nil), 200).body["events"].([]any)
	if views[1].(map[string]any)["start"] != "2026-06-08T17:00:00Z" {
		t.Fatalf("moved occurrence %v", views[1])
	}

	// Bob is invited in Ada's event. The scheduling hooks have already put
	// a copy in his calendar; importing Ada's export there updates that
	// copy (or makes it, where scheduling is not wired) and lets him answer.
	exp := must(t, a.do("GET", fmt.Sprintf("/api/v1/pim/calendars/%d/export", cal), nil), 200)
	if !strings.HasPrefix(exp.header.Get("Content-Type"), "text/calendar") || !strings.Contains(string(exp.raw), "RECURRENCE-ID") {
		t.Fatalf("export: %s", exp.raw)
	}
	bcals := must(t, b.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	bcal := int(bcals[0].(map[string]any)["id"].(float64))
	res := must(t, b.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/import", bcal), exp.raw), 200).body
	if res["created"].(float64)+res["updated"].(float64) != 1 {
		t.Fatalf("import %v", res)
	}
	bviews := must(t, b.do("GET", q, nil), 200).body["events"].([]any)
	if len(bviews) != 4 || bviews[0].(map[string]any)["myPartStat"] != "NEEDS-ACTION" {
		t.Fatalf("%v", bviews)
	}
	// Bob's copy has the address scheduling gave it, not Ada's.
	buri := bviews[0].(map[string]any)["uri"].(string)
	ans := must(t, b.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s/respond", bcal, buri), map[string]any{"partStat": "ACCEPTED"}), 200).body
	for _, at := range ans["attendees"].([]any) {
		if at.(map[string]any)["email"] == "bob@example.org" && at.(map[string]any)["partStat"] != "ACCEPTED" {
			t.Fatalf("%v", ans["attendees"])
		}
	}

	// Free/busy: Bob is busy at the Yoga times; a stranger is unknown.
	fb := must(t, a.do("POST", "/api/v1/pim/free-busy", map[string]any{"attendees": []string{"bob@example.org", "x@elsewhere.org"},
		"from": "2026-06-01T00:00:00Z", "to": "2026-06-02T00:00:00Z"}), 200).body["attendees"].([]any)
	if len(fb[0].(map[string]any)["busy"].([]any)) != 1 || fb[1].(map[string]any)["known"] != false {
		t.Fatalf("%v", fb)
	}
	sug := must(t, a.do("GET", "/api/v1/pim/attendees?q=bob", nil), 200).body["people"].([]any)
	if len(sug) != 1 || sug[0].(map[string]any)["email"] != "bob@example.org" {
		t.Fatalf("%v", sug)
	}

	// Shared read-only: Bob sees Ada's calendar and cannot write it.
	must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/collections/%d/shares", cal), map[string]any{"type": "user", "withId": bobID, "writable": false}), 200)
	must(t, b.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{"title": "x", "start": "2026-06-02T10:00:00", "end": "2026-06-02T11:00:00"}), 403)
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s", cal, uri), nil), 403)

	// Deleting one occurrence, then the series.
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s?scope=this&recurrenceId=%s", cal, uri, url.QueryEscape(views[2].(map[string]any)["recurrenceId"].(string))), nil), 204)
	if n := len(must(t, a.do("GET", q+fmt.Sprintf("&calendars=%d", cal), nil), 200).body["events"].([]any)); n != 3 {
		t.Fatalf("after deleting one: %d", n)
	}
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s", cal, uri), nil), 204)
	must(t, a.do("GET", fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s", cal, uri), nil), 404)
}
