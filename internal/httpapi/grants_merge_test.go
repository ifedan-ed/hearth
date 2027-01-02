package httpapi_test

import (
	"fmt"
	"slices"
	"testing"
)

// TestTwoManagersSave: two managers change the same permissions from the
// same list. With the list each was shown (before) both changes hold, for a
// space, a person's table and who may answer a form; without it (an older
// page, a phone app) the list sent replaces the whole, as it always did.
func TestTwoManagersSave(t *testing.T) {
	e := newEnv(t)
	dan, ann, ben, eve := e.user("dan", false, "user"), e.user("ann", false, "user"), e.user("ben", false, "user"), e.user("eve", false, "user")
	d, a := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, a.signin("ann", pw), 200)
	g := func(id int64, level string) map[string]any {
		return map[string]any{"kind": "user", "id": id, "level": level}
	}
	who := func(r resp) []int64 {
		var ids []int64
		for _, x := range r.body["grants"].([]any) {
			ids = append(ids, int64(x.(map[string]any)["id"].(float64)))
		}
		slices.Sort(ids)
		return ids
	}

	space := num(t, must(t, d.do("POST", "/api/v1/spaces", map[string]any{"title": "Garden club", "template": "blank"}), 201).body, "id")
	table := num(t, must(t, d.do("POST", "/api/v1/tables", map[string]any{"title": "Seeds", "template": "custom"}), 201).body, "id")
	form := num(t, must(t, d.do("POST", "/api/v1/forms", map[string]any{"title": "Who comes"}), 201).body, "id")
	must(t, d.do("PUT", fmt.Sprintf("/api/v1/forms/%d/settings", form), map[string]any{"state": "open", "audience": "people"}), 200)
	for _, c := range []struct {
		name, path string
		extra      map[string]any
		second     *client
		level      string
	}{
		{"space", fmt.Sprintf("/api/v1/spaces/%d/permissions", space), map[string]any{"object": map[string]any{"kind": "space", "id": space}}, a, "full"},
		{"table", fmt.Sprintf("/api/v1/tables/%d/permissions", table), nil, a, "full"},
		// Who may answer manages nothing: the owner from two windows.
		{"form", fmt.Sprintf("/api/v1/forms/%d/people", form), nil, d, "read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			put := func(by *client, before, grants []map[string]any) resp {
				body := map[string]any{"grants": grants}
				if before != nil {
					body["before"] = before
				}
				for k, v := range c.extra {
					body[k] = v
				}
				return must(t, by.do("PUT", c.path, body), 200)
			}
			shown := []map[string]any{g(dan.ID, c.level), g(ann.ID, c.level), g(ben.ID, "read")}
			put(d, nil, shown)
			// Dan takes Ben away; Ann, who still sees Ben, adds Eve.
			put(d, shown, shown[:2])
			got := who(put(c.second, shown, append(slices.Clone(shown), g(eve.ID, "read"))))
			if want := []int64{dan.ID, ann.ID, eve.ID}; !slices.Equal(got, slices.Sorted(slices.Values(want))) {
				t.Fatalf("both changes: %v, want %v", got, want)
			}
			if got := who(put(d, nil, shown)); len(got) != 3 || !slices.Contains(got, ben.ID) || slices.Contains(got, eve.ID) {
				t.Fatalf("without before the list replaces the whole: %v", got)
			}
		})
	}
}
