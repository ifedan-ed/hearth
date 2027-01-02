package httpapi_test

import "testing"

// A change that leaves a field out keeps it: ticking a calendar off in the
// list sends its name, colour, order and hidden alone.
func TestCollectionChangeKeepsWhatItLeavesOut(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	c := must(t, a.do("POST", "/api/v1/pim/collections", map[string]any{"kind": "calendar", "name": "Ward", "description": "Rounds and clinics",
		"color": "#336699", "order": 4, "timeZone": "Europe/Berlin", "components": []string{"VEVENT"}}), 201)
	path := "/api/v1/pim/collections/" + itoa(int64(c.body["id"].(float64)))
	kept := func(want map[string]any) {
		t.Helper()
		got := must(t, a.do("GET", path, nil), 200)
		for k, v := range want {
			if got.body[k] != v {
				t.Errorf("%s is %v, want %v", k, got.body[k], v)
			}
		}
		if comps := got.body["components"].([]any); len(comps) != 1 || comps[0] != "VEVENT" {
			t.Errorf("components are %v", comps)
		}
	}

	must(t, a.do("PATCH", path, map[string]any{"name": "Ward", "color": "#336699", "order": 4, "hidden": true}), 200)
	kept(map[string]any{"description": "Rounds and clinics", "timeZone": "Europe/Berlin", "hidden": true})
	must(t, a.do("PATCH", path, map[string]any{"name": "Ward 3"}), 200)
	kept(map[string]any{"name": "Ward 3", "description": "Rounds and clinics", "color": "#336699", "order": 4.0, "timeZone": "Europe/Berlin", "hidden": true})
	// What is sent empty is emptied.
	must(t, a.do("PATCH", path, map[string]any{"name": "Ward 3", "description": "", "hidden": false}), 200)
	kept(map[string]any{"description": "", "timeZone": "Europe/Berlin", "hidden": false})
}

// A team renamed without its description keeps it.
func TestTeamRenameKeepsDescription(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	made := must(t, a.do("POST", "/api/v1/teams", map[string]string{"name": "Books", "description": "First Mondays"}), 201)
	path := "/api/v1/teams/" + itoa(int64(made.body["team"].(map[string]any)["id"].(float64)))
	r := must(t, a.do("PATCH", path, map[string]string{"name": "Book club"}), 200)
	if team := r.body["team"].(map[string]any); team["name"] != "Book club" || team["description"] != "First Mondays" {
		t.Fatal(team)
	}
}
