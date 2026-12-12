package httpapi_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestNotebookLinkPage: a link to a notebook says so, and its outline
// lists the sections and pages in Notes' order with paths the link's
// content address serves; the sharing panel hears that links here are
// view only, and an edit link is refused. A signed-in visitor who has
// the notebook shared with them directly is pointed at it in their Notes
// (the section with it, for a section's link); one who has the link only,
// and the owner, stay on the link's page.
func TestNotebookLinkPage(t *testing.T) {
	w := newNotesWorld(t)
	e, d := w.e, w.dan
	nb, general := w.notebook(t, d, "Trip")
	w.page(t, d, general, "Bags")
	w.page(t, d, general, "Hotels")
	days := num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": "Day plans"}), 201).body, "id")
	w.page(t, d, days, "Day one")

	if r := must(t, d.do("GET", "/api/v1/shares?path=/Notebooks/Trip", nil), 200); r.body["linksViewOnly"] != true {
		t.Errorf("shares of the notebook: %s", r.raw)
	}
	if r := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Notebooks/Trip", "type": "link", "permissions": 15}), 422); r.code() != "notebook_link_view_only" {
		t.Errorf("edit link: %s", r.raw)
	}
	token := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Notebooks/Trip", "type": "link"}), 201).body["token"].(string)
	secToken := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Notebooks/Trip/Day plans", "type": "link"}), 201).body["token"].(string)

	v := e.client() // a visitor, not signed in
	if r := must(t, v.do("GET", "/api/v1/public/"+token, nil), 200); r.body["notebook"] != "notebook" || r.body["canUpload"] != false {
		t.Errorf("link: %s", r.raw)
	}
	var o struct {
		Sections []struct {
			Name  string
			Pages []struct {
				Title string
				Path  string
				Level int
			}
		}
	}
	r := must(t, v.do("GET", "/api/v1/public/"+token+"/notebook", nil), 200)
	if err := json.Unmarshal(r.raw, &o); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range o.Sections {
		for _, p := range s.Pages {
			got = append(got, s.Name+"/"+p.Title)
			if res, b := v.raw("GET", "/api/v1/public/"+token+"/content?path="+strings.ReplaceAll(p.Path, " ", "%20"), nil, nil); res.StatusCode != 200 || len(b) == 0 {
				t.Errorf("page %s at %s: %d", p.Title, p.Path, res.StatusCode)
			}
		}
	}
	if strings.Join(got, ",") != "Day plans/Day one,General/Bags,General/Hotels" {
		t.Errorf("outline: %v (%s)", got, r.raw)
	}
	if r := must(t, v.do("GET", "/api/v1/public/"+secToken+"/notebook", nil), 200); !strings.Contains(string(r.raw), `"name":"Day plans"`) || !strings.Contains(string(r.raw), `"title":"Day one"`) {
		t.Errorf("section's outline: %s", r.raw)
	}

	// Signed in: eve has the link only, then the notebook shared with her.
	page := func(c *client, tok string) string {
		_, b := c.raw("GET", "/s/"+tok, nil, nil)
		return string(b)
	}
	if b := page(w.eve, token); strings.Contains(b, `"notes":`) {
		t.Errorf("eve without a share is sent to Notes: %s", b)
	}
	direct := num(t, shareTo(t, d, map[string]any{"path": "/Notebooks/Trip", "type": "user", "withId": w.eveID, "permissions": 15}).body, "id")
	if b := page(w.eve, token); !strings.Contains(b, fmt.Sprintf(`"notes":"/notes/shared/%d"`, direct)) {
		t.Errorf("eve with a share is not sent to Notes: %s", b)
	}
	if b := page(w.eve, secToken); !strings.Contains(b, fmt.Sprintf(`"notes":"/notes/shared/%d?section=%d"`, direct, days)) {
		t.Errorf("eve, section's link: %s", b)
	}
	if b := page(d, token); strings.Contains(b, `"notes":`) {
		t.Errorf("the owner is sent to Notes: %s", b)
	}
}
