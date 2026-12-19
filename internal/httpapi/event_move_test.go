package httpapi_test

import (
	"fmt"
	"testing"
)

func TestEventMoveVersion(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	cs := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	src := int(cs[0].(map[string]any)["id"].(float64))
	dst := int(must(t, a.do("POST", "/api/v1/pim/collections", map[string]any{
		"kind": "calendar", "name": "Work", "components": []string{"VEVENT"},
	}), 201).body["id"].(float64))
	base := fmt.Sprintf("/api/v1/pim/calendars/%d/events", src)
	ev := must(t, a.do("POST", base, map[string]any{
		"title": "Planning", "start": "2027-01-04T08:00:00", "end": "2027-01-04T09:00:00", "timeZone": "UTC",
	}), 201).body
	old := ev["etag"].(string)
	path := base + "/" + ev["uri"].(string)
	target := fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s", dst, ev["uri"])
	ev["title"] = "Revised"
	updated := must(t, a.do("PUT", path, map[string]any{"event": ev, "scope": "all"}), 200).body
	must(t, a.do("POST", path+"/move", map[string]any{"to": dst, "etag": old}), 412)
	must(t, a.do("GET", target, nil), 404)
	must(t, a.do("GET", path, nil), 200)
	move := map[string]any{"to": dst, "etag": updated["etag"]}
	got := must(t, a.do("POST", path+"/move", move), 200).body
	if got["title"] != "Revised" || got["etag"] != updated["etag"] {
		t.Fatalf("moved event changed: %v", got)
	}
	must(t, a.do("POST", path+"/move", move), 412)
	must(t, a.do("GET", path, nil), 404)
	must(t, a.do("GET", target, nil), 200)
	// Older clients can still move a resource without specifying a tag.
	must(t, a.do("POST", target+"/move", map[string]any{"to": src}), 200)
	must(t, a.do("GET", path, nil), 200)
}
