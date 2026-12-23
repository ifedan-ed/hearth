package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"hearth/internal/spaces"
	"hearth/internal/users"
)

// told are the subjects of a person's notifications holding words.
func told(t *testing.T, c *client, words string) []string {
	t.Helper()
	var out []string
	for _, n := range list(must(t, c.do("GET", "/api/v1/notifications", nil), 200), "items") {
		if s := obj(n)["subject"].(string); strings.Contains(s, words) {
			out = append(out, s)
		}
	}
	return out
}

// sameAnswer fails unless two answers are alike in all a client can read
// of them: the status, the body, and the headers but the date and the
// request's own id.
func sameAnswer(t *testing.T, what string, a, b resp) {
	t.Helper()
	if a.status != b.status || !bytes.Equal(a.raw, b.raw) {
		t.Errorf("%s: %d %s, and for one that does not exist %d %s", what, a.status, a.raw, b.status, b.raw)
	}
	names := func(h http.Header) []string {
		var out []string
		for k, v := range h {
			switch k {
			case "Date", "X-Request-Id", "Server-Timing":
			default:
				out = append(out, k+": "+strings.Join(v, ","))
			}
		}
		slices.Sort(out)
		return out
	}
	if x, y := names(a.header), names(b.header); !slices.Equal(x, y) {
		t.Errorf("%s: headers %v, and for one that does not exist %v", what, x, y)
	}
}

// A link to a private thing answers someone it is not for exactly as a
// link to nothing: the space by its address and its number, everything
// under it, what is private inside a space one can read, asking to join,
// and the other things people link to.
func TestPrivateAnswersLikeMissing(t *testing.T) {
	w := newSpaceWorld(t)
	const none = 999999
	listID := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Payroll"}), 201).body, "id")
	page := num(t, must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": "Plans"}), 201).body, "id")

	sameAnswer(t, "space by address", w.stranger.do("GET", "/api/v1/space-at/crew", nil), w.stranger.do("GET", "/api/v1/space-at/no-such-space", nil))
	sameAnswer(t, "team's space", w.stranger.do("GET", fmt.Sprintf("/api/v1/space-of-team/%d", w.team), nil), w.stranger.do("GET", fmt.Sprintf("/api/v1/space-of-team/%d", none), nil))
	sameAnswer(t, "asking to join", w.stranger.do("POST", "/api/v1/space-at/crew/join", nil), w.stranger.do("POST", "/api/v1/space-at/no-such-space/join", nil))
	missing := fmt.Sprintf("/api/v1/spaces/%d", none)
	for _, rest := range []string{"", "/contents", "/members", "/set-up", "/join-requests", "/search?q=payroll", "/pages",
		fmt.Sprintf("/pages/%d", page), fmt.Sprintf("/lists/%d", listID), fmt.Sprintf("/lists/%d/form", listID), "/public-links"} {
		sameAnswer(t, "space"+rest, w.stranger.do("GET", w.base+rest, nil), w.stranger.do("GET", missing+rest, nil))
	}

	// A list with permissions of its own, for someone who reads the space.
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "list", "id": listID},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}}), 200)
	sameAnswer(t, "private list", w.visitor.do("GET", fmt.Sprintf("%s/lists/%d", w.base, listID), nil), w.visitor.do("GET", fmt.Sprintf("%s/lists/%d", w.base, none), nil))
	sameAnswer(t, "private list as a table", w.visitor.do("GET", fmt.Sprintf("/api/v1/tables/%d", listID), nil), w.visitor.do("GET", fmt.Sprintf("/api/v1/tables/%d", none), nil))

	// What else people link to.
	made := func(path string, body map[string]any) int64 {
		return num(t, must(t, w.owner.do("POST", path, body), 201).body, "id")
	}
	for path, id := range map[string]int64{
		"/api/v1/deck/boards/%d": made("/api/v1/deck/boards", map[string]any{"title": "Private", "color": "0082c9"}),
		"/api/v1/tables/%d":      made("/api/v1/tables", map[string]any{"title": "Private", "template": "custom"}),
		"/api/v1/forms/%d":       made("/api/v1/forms", map[string]any{"title": "Private"}),
		"/api/v1/teams/%d":       w.team,
	} {
		sameAnswer(t, path, w.stranger.do("GET", fmt.Sprintf(path, id), nil), w.stranger.do("GET", fmt.Sprintf(path, none), nil))
	}
}

// Asking to join: the managers are told once, let someone in with a role
// or decline; a decline is said to nobody and stops further requests; no
// answer to the person tells whether there is a space.
func TestSpaceJoinRequests(t *testing.T) {
	w := newSpaceWorld(t)
	nora := w.e.user("nora", false, "user")
	nc := w.e.client()
	must(t, nc.signin("nora", pw), 200)
	ask := func(c *client, slug string) resp {
		t.Helper()
		r := must(t, c.do("POST", "/api/v1/space-at/"+slug+"/join", nil), 204)
		w.e.app.Spaces.Wait()
		return r
	}
	ask(w.stranger, "crew")
	ask(w.stranger, "crew")
	ask(nc, "crew")
	// Someone in it already asks for nothing.
	ask(w.visitor, "crew")
	if got := told(t, w.owner, "asks to join"); len(got) != 2 || !slices.Contains(got, "stan asks to join Crew") {
		t.Fatalf("the owner was told %v", got)
	}
	if got := told(t, w.member, "asks to join"); len(got) != 0 {
		t.Fatalf("a member who does not manage the space was told %v", got)
	}
	waiting := list(must(t, w.owner.do("GET", w.base+"/join-requests", nil), 200), "requests")
	if len(waiting) != 2 || obj(waiting[0])["username"] != "stan" || obj(waiting[1])["username"] != "nora" {
		t.Fatalf("waiting: %v", waiting)
	}
	stan := int64(obj(waiting[0])["id"].(float64))

	// Full control is not given this way; editing is.
	must(t, w.owner.do("POST", fmt.Sprintf("%s/join-requests/%d", w.base, stan), map[string]any{"approve": true}), 422)
	must(t, w.owner.do("POST", fmt.Sprintf("%s/join-requests/%d", w.base, stan), map[string]any{"approve": true, "level": "edit"}), 204)
	if r := must(t, w.stranger.do("GET", w.base, nil), 200); r.body["level"] != "edit" {
		t.Fatalf("let in as %v", r.body["level"])
	}
	if got := told(t, w.stranger, "You are now in Crew"); len(got) != 1 {
		t.Fatalf("let in, and told %v", got)
	}
	// Answered already.
	must(t, w.owner.do("POST", fmt.Sprintf("%s/join-requests/%d", w.base, stan), map[string]any{}), 404)

	// Declined: nothing is said, and asking again reaches nobody until 30
	// days have gone.
	must(t, w.owner.do("POST", fmt.Sprintf("%s/join-requests/%d", w.base, nora.ID), map[string]any{}), 204)
	ask(nc, "crew")
	if got := told(t, w.owner, "nora asks"); len(got) != 1 {
		t.Fatalf("after a decline the owner was told %v", got)
	}
	if n := list(must(t, nc.do("GET", "/api/v1/notifications", nil), 200), "items"); len(n) != 0 {
		t.Fatalf("a decline told the person: %v", n)
	}
	must(t, nc.do("GET", w.base, nil), 404)
	if _, err := w.e.app.Pool.Exec(context.Background(), `UPDATE space_join_requests SET declined_at = now() - interval '31 days'`); err != nil {
		t.Fatal(err)
	}
	ask(nc, "crew")
	if got := told(t, w.owner, "nora asks"); len(got) != 2 {
		t.Fatalf("a month after a decline the owner was told %v", got)
	}

	// Guests cannot ask, whatever they name.
	w.e.user("gus", false, users.KindGuest)
	gc := w.e.client()
	if r := gc.signin("gus", pw); r.status == 200 {
		sameAnswer(t, "a guest", must(t, gc.do("POST", "/api/v1/space-at/crew/join", nil), 403), gc.do("POST", "/api/v1/space-at/no-such-space/join", nil))
	}

	// The count is the person's, over real and made-up addresses alike.
	last := 0
	for i := range spaces.JoinsPerDay + 1 {
		last = w.member.do("POST", fmt.Sprintf("/api/v1/space-at/guess-%d/join", i), nil).status
		if i < spaces.JoinsPerDay && last != 204 {
			t.Fatalf("request %d: %d", i+1, last)
		}
	}
	if last != 429 {
		t.Fatalf("past the day's requests: %d", last)
	}
	sameAnswer(t, "past the limit", w.member.do("POST", "/api/v1/space-at/crew/join", nil), w.member.do("POST", "/api/v1/space-at/no-such-space/join", nil))
}

// Setting a space up for a use twice adds nothing twice, keeps what people
// changed, brings back only what is gone, and leaves an edited home page
// alone unless told to replace it.
func TestSpaceSetUpAgain(t *testing.T) {
	w := newSpaceWorld(t)
	titles := func(base string) (out []string) {
		t.Helper()
		c := must(t, w.owner.do("GET", base+"/contents", nil), 200)
		for _, l := range list(c, "lists") {
			out = append(out, "list "+obj(l)["title"].(string))
		}
		for _, p := range list(c, "pages") {
			if obj(p)["kind"] == "wiki" {
				out = append(out, "wiki "+obj(p)["title"].(string))
			}
		}
		slices.Sort(out)
		return out
	}
	setUp := func(base string, home bool) {
		t.Helper()
		must(t, w.owner.do("POST", base+"/set-up", map[string]any{"use": "club", "replaceHome": home}), 200)
	}
	club := func(base string) (map[string]any, bool) {
		t.Helper()
		r := must(t, w.owner.do("GET", base+"/set-up", nil), 200)
		for _, u := range list(r, "uses") {
			if obj(u)["use"] == "club" {
				return obj(u), r.body["homeEdited"].(bool)
			}
		}
		t.Fatal("no club in the plan")
		return nil, false
	}
	home := func() (title string, version string, id int64) {
		t.Helper()
		p := must(t, w.owner.do("GET", "/api/v1/space-at/"+w.slug, nil), 200).body["page"].(map[string]any)
		return p["title"].(string), p["version"].(string), int64(p["id"].(float64))
	}
	all := []string{"list Events", "list Members", "list To do", "wiki How we run the club", "wiki New members"}

	// A team's plain space: nothing there yet, its home as it was made.
	if c, edited := club(w.base); c["setUp"] != false || len(c["missing"].([]any)) != 5 || len(c["present"].([]any)) != 0 || edited {
		t.Fatalf("a plain space: %v, home edited %v", c, edited)
	}
	setUp(w.base, true)
	if got := titles(w.base); !slices.Equal(got, all) {
		t.Fatalf("set up: %v", got)
	}
	if c, edited := club(w.base); c["setUp"] != true || len(c["missing"].([]any)) != 0 || edited {
		t.Fatalf("after setting up: %v, home edited %v", c, edited)
	}
	setUp(w.base, false)
	if got := titles(w.base); !slices.Equal(got, all) {
		t.Fatalf("set up twice: %v", got)
	}

	// A renamed list and an edited page are still the club's.
	var events, rules int64
	c := must(t, w.owner.do("GET", w.base+"/contents", nil), 200)
	for _, l := range list(c, "lists") {
		if obj(l)["title"] == "Events" {
			events = int64(obj(l)["id"].(float64))
		}
	}
	for _, p := range list(c, "pages") {
		if obj(p)["title"] == "New members" {
			rules = int64(obj(p)["id"].(float64))
		}
	}
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/lists/%d", w.base, events), map[string]any{"title": "Fixtures"}), 200)
	text := map[string]any{"blocks": []any{map[string]any{"id": "a", "kind": "text", "span": 3, "text": "Ours now"}}}
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/pages/%d", w.base, rules), map[string]any{"title": "Joining us", "content": text}), 200)
	// The home page too.
	_, _, homeID := home()
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/pages/%d", w.base, homeID), map[string]any{"title": "Our front page", "content": text}), 200)
	must(t, w.owner.do("POST", fmt.Sprintf("%s/pages/%d/publish", w.base, homeID), map[string]any{}), 200)
	if _, edited := club(w.base); !edited {
		t.Error("an edited home page is taken for the template's")
	}
	_, before, _ := home()
	setUp(w.base, false)
	want := []string{"list Fixtures", "list Members", "list To do", "wiki How we run the club", "wiki Joining us"}
	if got := titles(w.base); !slices.Equal(got, want) {
		t.Fatalf("after people's changes: %v", got)
	}
	if got := must(t, w.owner.do("GET", fmt.Sprintf("%s/pages/%d", w.base, rules), nil), 200); !strings.Contains(string(got.raw), "Ours now") {
		t.Errorf("an edited page was written over: %s", got.raw)
	}
	if title, version, _ := home(); title != "Our front page" || version != before {
		t.Errorf("the home page changed unasked: %s %s", title, version)
	}

	// A deleted list is missing, and comes back alone; the home page is
	// replaced when asked, its former version kept.
	must(t, w.owner.do("DELETE", fmt.Sprintf("%s/lists/%d", w.base, events), nil), 204)
	if c, _ := club(w.base); len(c["missing"].([]any)) != 1 || obj(c["missing"].([]any)[0])["title"] != "Events" || c["setUp"] != true {
		t.Fatalf("after deleting a list: %v", c)
	}
	setUp(w.base, true)
	want[0] = "list Events"
	if got := titles(w.base); !slices.Equal(got, want) {
		t.Fatalf("the missing list alone: %v", got)
	}
	if _, version, id := home(); version == before || id != homeID {
		t.Errorf("the home page asked for: version %s of page %d", version, id)
	}
	if v := must(t, w.owner.do("GET", fmt.Sprintf("%s/pages/%d/versions/%s", w.base, homeID, before), nil), 200); !strings.Contains(string(v.raw), "Ours now") {
		t.Errorf("the former home page is not in its history: %s", v.raw)
	}
	if _, edited := club(w.base); edited {
		t.Error("the template's new home page is taken for a person's")
	}

	// A space set up before its parts were recorded is known by their
	// names, and its home by how it was written.
	if _, err := w.e.app.Pool.Exec(context.Background(), `DELETE FROM space_use_parts`); err != nil {
		t.Fatal(err)
	}
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/pages/%d", w.base, rules), map[string]any{"title": "New members", "content": text}), 200)
	if c, edited := club(w.base); c["setUp"] != true || len(c["missing"].([]any)) != 0 || edited {
		t.Fatalf("an older set-up: %v, home edited %v", c, edited)
	}
	setUp(w.base, false)
	if got := titles(w.base); !slices.Equal(got, all) {
		t.Fatalf("an older set-up, again: %v", got)
	}

	// Two at once make one set.
	r := must(t, w.owner.do("POST", "/api/v1/spaces", map[string]any{"title": "Chess", "template": "blank"}), 201)
	id := num(t, r.body, "id")
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := w.e.app.Spaces.SetUp(context.Background(), spaces.Actor{ID: w.ownerID}, id, "club", true)
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := titles(fmt.Sprintf("/api/v1/spaces/%d", id)); !slices.Equal(got, all) {
		t.Fatalf("two at once: %v", got)
	}
}
