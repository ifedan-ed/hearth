package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/interviews"
)

// Meetings' interview days (internal/interviews): what a link tells and
// opens, and to whom. The timetable and the mails are that package's tests.

type interviewDay struct {
	t    *testing.T
	c    *client
	base string
	d    map[string]any
}

func (i *interviewDay) do(method, path string, in any) map[string]any {
	i.t.Helper()
	r := i.c.do(method, i.base+path, in)
	if r.status != 200 && r.status != 201 {
		i.t.Fatalf("%s %s: %d %s", method, path, r.status, r.raw)
	}
	if r.body["applicants"] != nil {
		i.d = r.body
	}
	return r.body
}

func (i *interviewDay) applicant(n int) map[string]any {
	return i.d["applicants"].([]any)[n].(map[string]any)
}

func (i *interviewDay) room(n int) map[string]any { return i.d["rooms"].([]any)[n].(map[string]any) }

func (i *interviewDay) interviewer(room int) map[string]any {
	return i.room(room)["people"].([]any)[0].(map[string]any)
}

// ownPage is the API's address of somebody's page.
func ownPage(p map[string]any) string {
	_, token, _ := strings.Cut(p["link"].(string), interviews.PagePrefix)
	return "/api/v1/interview/" + token
}

func newInterviewDay(t *testing.T, e *env, c *client) *interviewDay {
	t.Helper()
	made := must(t, c.do("POST", "/api/v1/interviews", map[string]any{"title": "Residency interviews", "day": "2032-01-14", "zone": "America/New_York"}), 201)
	i := &interviewDay{t: t, c: c, base: fmt.Sprintf("/api/v1/interviews/%d", num(t, made.body, "id")), d: made.body}
	for n, who := range []string{"Dr. Priya Nair", "Dr. Sam Okafor"} {
		i.do("POST", "/rooms", map[string]any{"name": fmt.Sprintf("Room %d", n+1), "people": []any{map[string]any{"name": who, "email": fmt.Sprintf("doctor%d@example.org", n)}}})
	}
	i.do("POST", "/applicants", map[string]any{"people": []any{
		map[string]any{"name": "Amara Osei", "email": "amara@example.org"}, map[string]any{"name": "Lucas Meyer", "email": "lucas@example.org"},
		map[string]any{"name": "Hana Sato", "email": "hana@example.org"}}})
	return i
}

// TestInterviewLinksTellNothing: whatever a person's link answers, now and
// for what is added later, holds nothing of the other applicants, no
// address, no conflict of interest and no score.
func TestInterviewLinksTellNothing(t *testing.T) {
	e, _ := callsEnv(t)
	alex := newTalker(t, e, "alex")
	i := newInterviewDay(t, e, alex.client)
	// Hana never meets Dr. Nair; Lucas does not come after all.
	i.do("PUT", fmt.Sprintf("/applicants/%d", num(t, i.applicant(2), "id")), map[string]any{"name": "Hana Sato", "email": "hana@example.org", "out": false,
		"apart": []any{i.interviewer(0)["id"]}})
	i.do("POST", "/timetable", nil)
	// Everybody has a sheet with a mark and a note, sent, and an application.
	i.scoreAll(e)
	if n := i.applicant(2)["has"].(float64); n != 1 {
		t.Fatalf("Hana has %v interviews, one room is not for her", n)
	}
	now := time.Date(2032, 1, 14, 9, 30, 0, 0, mustZone(t, "America/New_York"))
	e.app.Interviews.SetClock(func() time.Time { return now })

	secret := []string{"Amara", "Lucas", "Hana", "Osei", "Meyer", "Sato", "@", "apart", "clash", "score", "undelivered", "/meet/", "Communication", "Teamwork", "criteri", "marks", "Private note", "%PDF"}
	for n, own := range []string{"Amara Osei", "Lucas Meyer", "Hana Sato"} {
		anon := e.client()
		page := ownPage(i.applicant(n))
		view := must(t, anon.do("GET", page, nil), 200)
		answers := map[string]string{"their page": string(view.raw)}
		if view.body["name"] != own || view.body["interviewer"] != false {
			t.Fatalf("%s's page: %s", own, view.raw)
		}
		// Every call of the day, theirs or not, and leaving it.
		for _, p := range i.d["places"].([]any) {
			p := p.(map[string]any)
			item := fmt.Sprintf("%s/items/r%d-%d", page, int(p["room"].(float64)), int(p["round"].(float64)))
			r := anon.do("POST", item+"/call", map[string]any{"video": true})
			theirs := p["applicant"] == i.applicant(n)["id"]
			if want := map[bool]int{true: 200, false: 404}[theirs]; r.status != want && !(theirs && r.code() == "interview_not_now") {
				t.Fatalf("%s into %s: %d %s", own, item, r.status, r.raw)
			}
			answers["a call"] += string(r.raw)
			for _, what := range []string{"/finish", "/more"} {
				// An interviewer's, whoever asks with an applicant's link.
				answers["an interviewer's part"] += string(must(t, anon.do("POST", item+what, nil), 404).raw)
			}
			answers["leaving"] += string(anon.do("POST", item+"/calls/1/leave", nil).raw)
		}
		if n == 0 {
			// The person is shown to be a guest by their number, which is
			// all a call says of who is in it.
			if !strings.Contains(answers["a call"], `"people"`) {
				t.Fatalf("no call was joined: %s", answers["a call"])
			}
		}
		answers["writing"] = string(must(t, anon.do("POST", page+"/messages", map[string]any{"text": "A question of my own"}), 204).raw)
		// A sheet or an application, their own or another's, by any way in.
		for _, a := range i.d["applicants"].([]any) {
			about := fmt.Sprintf("%s/applicants/%d", page, num(t, a.(map[string]any), "id"))
			answers["a sheet"] += string(must(t, anon.do("GET", about+"/sheet", nil), 404).raw)
			answers["a sheet"] += string(must(t, anon.do("PUT", about+"/sheet", map[string]any{"marks": map[string]any{"1": 5}, "notes": "", "done": true}), 404).raw)
			answers["an application"] += string(must(t, anon.do("GET", about+"/application", nil), 404).raw)
		}
		answers["arriving"] = string(must(t, anon.do("POST", page+"/here", nil), 200).raw)
		boot := anon.do("GET", strings.TrimPrefix(page, "/api/v1"), nil)
		answers["the page itself"] = string(boot.raw)
		if boot.header.Get("Referrer-Policy") != "no-referrer" || boot.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("the page's headers: %v", boot.header)
		}
		for what, text := range answers {
			for _, word := range secret {
				if !strings.Contains(own, word) && strings.Contains(text, word) {
					t.Errorf("%s of %s says %q: %s", what, own, word, text)
				}
			}
		}
	}
	// What one wrote to the organiser is on nobody else's page.
	for n := range 3 {
		if text := string(must(t, e.client().do("GET", ownPage(i.applicant(n)), nil), 200).raw); strings.Contains(text, "A question of") {
			t.Fatalf("somebody's message on a page: %s", text)
		}
	}
	// An interviewer reads the names of their own applicants, and no address.
	text := string(must(t, e.client().do("GET", ownPage(i.interviewer(0)), nil), 200).raw)
	if !strings.Contains(text, "Amara Osei") || strings.Contains(text, "Hana") || strings.Contains(text, "@") {
		t.Fatalf("Dr. Nair's page: %s", text)
	}
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	z, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// TestInterviewCalls: each interview has a call of its own, open to its
// people at its time and to nobody else; the organiser reaches every call;
// none of them is in the Meetings page's lists.
func TestInterviewCalls(t *testing.T) {
	e, _ := callsEnv(t)
	alex, ben := newTalker(t, e, "alex"), newTalker(t, e, "ben")
	i := newInterviewDay(t, e, alex.client)
	i.do("POST", "/timetable", nil)
	zone := mustZone(t, "America/New_York")
	now := time.Date(2032, 1, 14, 0, 0, 0, 0, zone)
	e.app.Interviews.SetClock(func() time.Time { return now })
	place := func(room, round int) (item string, who map[string]any) {
		t.Helper()
		for _, p := range i.d["places"].([]any) {
			p := p.(map[string]any)
			if p["room"] == i.room(room)["id"] && int(p["round"].(float64)) == round {
				for n := range 3 {
					if i.applicant(n)["id"] == p["applicant"] {
						who = i.applicant(n)
					}
				}
				return fmt.Sprintf("/items/r%d-%d", int(p["room"].(float64)), round), who
			}
		}
		t.Fatalf("nothing in room %d round %d", room, round)
		return "", nil
	}
	join := func(p map[string]any, item string, status int) int64 {
		t.Helper()
		r := must(t, e.client().do("POST", ownPage(p)+item+"/call", map[string]any{"video": true}), status)
		if status != 200 {
			return 0
		}
		return num(t, r.body, "call.id")
	}
	first, applicant := place(0, 0)
	second, next := place(0, 1)
	nair, okafor := i.interviewer(0), i.interviewer(1)

	// 9:15: too early for both. Without the welcome the interviewer comes
	// in at 9:21, ten minutes early; the applicant does not.
	now = time.Date(2032, 1, 14, 9, 15, 0, 0, zone)
	join(nair, first, 409)
	now = now.Add(6 * time.Minute)
	join(nair, first, 409)
	i.do("PUT", "", map[string]any{"title": "Residency interviews", "day": "2032-01-14", "zone": "America/New_York", "starts": 570, "length": 20, "gap": 5, "each": 0, "events": []any{}})
	call := join(nair, first, 200)
	join(applicant, first, 409)
	// The next one not yet, while this one can go on.
	now = time.Date(2032, 1, 14, 9, 49, 0, 0, zone)
	join(nair, second, 409)
	now = time.Date(2032, 1, 14, 9, 21, 0, 0, zone)
	// 9:30: the applicant, into the same call. Nobody else.
	now = now.Add(9 * time.Minute)
	if got := join(applicant, first, 200); got != call {
		t.Fatalf("the applicant is in call %d, the interviewer in %d", got, call)
	}
	join(okafor, first, 404)
	join(next, first, 404)
	join(next, second, 409)
	// A second visit is the same guest, not another.
	join(applicant, first, 200)
	var guests int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_guests WHERE name = $1`, applicant["name"]).Scan(&guests); err != nil || guests != 1 {
		t.Fatalf("%d guests for one applicant, %v", guests, err)
	}
	// 9:55, the next round: another call, and the first is closed to both.
	now = time.Date(2032, 1, 14, 9, 55, 0, 0, zone)
	if got := join(next, second, 200); got == call {
		t.Fatal("the next applicant came into the call of the one before")
	}
	join(applicant, first, 409)
	join(nair, first, 409)

	// The organiser's way in, for each of them; nobody else's.
	link := i.do("POST", first+"/join", nil)["link"].(string)
	if !strings.Contains(link, "/meet/") {
		t.Fatalf("link %s", link)
	}
	must(t, ben.do("POST", i.base+first+"/join", nil), 404)
	must(t, ben.do("GET", i.base, nil), 404)
	must(t, ben.do("POST", i.base+"/timetable", nil), 404)
	must(t, ben.do("DELETE", i.base, nil), 404)
	sameMeetings(t, "coming", meetingTitles(t, alex, "coming"))
	sameMeetings(t, "past", meetingTitles(t, alex, "past"))

	// Taken off the day while waiting: their page says so and opens nothing,
	// and the others' times stay.
	before := fmt.Sprint(i.d["rounds"])
	i.do("PUT", fmt.Sprintf("/applicants/%d", num(t, next, "id")), map[string]any{"name": next["name"], "email": next["email"], "out": true, "apart": []any{}})
	if after := fmt.Sprint(i.d["rounds"]); after != before {
		t.Fatalf("rounds were %s, are %s", before, after)
	}
	join(next, second, 404)
	if p := must(t, e.client().do("GET", ownPage(next), nil), 200).body; p["out"] != true || len(p["items"].([]any)) != 0 {
		t.Fatalf("the page of somebody who does not come: %v", p)
	}

	// Deleted: every link is gone, and the calls with it.
	must(t, alex.do("DELETE", i.base, nil), 204)
	must(t, e.client().do("GET", ownPage(applicant), nil), 404)
	var open int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_meetings WHERE interview AND ended_at IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d calls left open, %v", open, err)
	}
}

// TestInterviewRounds: an interviewer adds two minutes out of the time
// between, never more than there is, and finishes an interview, which closes
// its call to everybody and opens the next one to its interviewers.
func TestInterviewRounds(t *testing.T) {
	e, _ := callsEnv(t)
	alex := newTalker(t, e, "alex")
	i := newInterviewDay(t, e, alex.client)
	i.do("PUT", "", map[string]any{"title": "Interviews", "day": "2032-01-14", "zone": "UTC", "starts": 570, "length": 20, "gap": 3, "each": 0, "events": []any{}})
	i.do("POST", "/timetable", nil)
	now := time.Date(2032, 1, 14, 9, 45, 0, 0, time.UTC)
	e.app.Interviews.SetClock(func() time.Time { return now })
	anon := e.client()
	nair := ownPage(i.interviewer(0))
	items := func(r resp) []any { t.Helper(); return must(t, r, 200).body["items"].([]any) }
	line := func(r resp, n int) map[string]any { t.Helper(); return items(r)[n].(map[string]any) }
	first := line(anon.do("GET", nair, nil), 0)
	item := nair + "/items/" + first["id"].(string)
	if first["more"] != 2.0 || first["end"] != "2032-01-14T09:50:00Z" {
		t.Fatalf("the interview going on: %v", first)
	}
	// Dr. Okafor is in the other room; nobody leads what has not begun.
	must(t, anon.do("POST", ownPage(i.interviewer(1))+"/items/"+first["id"].(string)+"/finish", nil), 404)
	must(t, anon.do("POST", nair+"/items/"+line(anon.do("GET", nair, nil), 1)["id"].(string)+"/finish", nil), 409)

	if m := line(anon.do("POST", item+"/more", nil), 0); m["end"] != "2032-01-14T09:52:00Z" || m["more"] != 1.0 {
		t.Fatalf("two more: %v", m)
	}
	if m := line(anon.do("POST", item+"/more", nil), 0); m["end"] != "2032-01-14T09:53:00Z" || m["more"] != nil {
		t.Fatalf("one more: %v", m)
	}
	if r := must(t, anon.do("POST", item+"/more", nil), 409); r.code() != "interview_no_spare" {
		t.Fatalf("past the next one's start: %s", r.raw)
	}
	if m := line(anon.do("GET", nair, nil), 1); m["start"] != "2032-01-14T09:53:00Z" || m["opens"] != "2032-01-14T09:53:00Z" {
		t.Fatalf("the next one: %v", m)
	}

	call := map[string]any{"video": true}
	must(t, anon.do("POST", item+"/call", call), 200)
	now = now.Add(2 * time.Minute)
	after := anon.do("POST", item+"/finish", nil)
	if m := line(after, 0); m["finished"] != true || m["closes"] != "2032-01-14T09:47:00Z" {
		t.Fatalf("finished: %v", m)
	}
	if m := line(after, 1); m["opens"] != "2032-01-14T09:47:00Z" {
		t.Fatalf("the next one opens at once: %v", m)
	}
	must(t, anon.do("POST", item+"/call", call), 409)
	must(t, anon.do("POST", nair+"/items/"+line(after, 1)["id"].(string)+"/call", call), 200)
	var open int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_meetings WHERE interview AND ended_at IS NULL`).Scan(&open); err != nil || open != 1 {
		t.Fatalf("%d calls open, want the next one's alone; %v", open, err)
	}

	// Arrived, on that day only.
	if p := must(t, anon.do("POST", nair+"/here", nil), 200).body; p["here"] != true {
		t.Fatalf("arrived: %v", p)
	}
	i.do("PUT", "", map[string]any{"title": "Interviews", "day": "2032-01-15", "zone": "UTC", "starts": 570, "length": 20, "gap": 3, "each": 0, "events": []any{}})
	p := must(t, anon.do("GET", nair, nil), 200).body
	if m := p["items"].([]any)[0].(map[string]any); p["here"] != false || m["finished"] != false {
		t.Fatalf("moved to another day: %v", p)
	}
	// It takes place again there, and is finished again.
	now = now.AddDate(0, 0, 1)
	if m := line(anon.do("POST", item+"/finish", nil), 0); m["finished"] != true || m["closes"] != "2032-01-15T09:47:00Z" {
		t.Fatalf("finished on the other day: %v", m)
	}
}

// TestInterviewOverview: the organiser sees who is in which call, who has
// come and who has not; writes to a room; brings somebody waiting in for
// somebody missing; and ends a round. Nobody else can.
func TestInterviewOverview(t *testing.T) {
	e, _ := callsEnv(t)
	alex, ben := newTalker(t, e, "alex"), newTalker(t, e, "ben")
	i := newInterviewDay(t, e, alex.client)
	i.do("PUT", "", map[string]any{"title": "Interviews", "day": "2032-01-14", "zone": "UTC", "starts": 570, "length": 20, "gap": 5, "each": 0, "events": []any{}})
	i.do("POST", "/timetable", nil)
	now := time.Date(2032, 1, 14, 9, 36, 0, 0, time.UTC)
	e.app.Interviews.SetClock(func() time.Time { return now })
	anon := e.client()
	see := func() map[string]any { t.Helper(); return must(t, alex.do("GET", i.base+"/now", nil), 200).body }
	room := func(o map[string]any, n int) map[string]any { return o["rooms"].([]any)[n].(map[string]any) }
	state := func(p any) string { return p.(map[string]any)["state"].(string) }

	// Two rooms, three applicants: one of them waits in the first round.
	o := see()
	first, second := room(o, 0), room(o, 1)
	if o["round"] != 0.0 || o["nextRound"] != "2032-01-14T09:55:00Z" || first["on"] != true || state(first["applicant"]) != "missing" || len(o["between"].([]any)) != 1 {
		t.Fatalf("9:36: %v", o)
	}
	byID := func(id any) map[string]any {
		t.Helper()
		for n := range 3 {
			if i.applicant(n)["id"] == id {
				return i.applicant(n)
			}
		}
		t.Fatalf("no applicant %v", id)
		return nil
	}
	missing := byID(first["applicant"].(map[string]any)["id"])
	waits := byID(o["between"].([]any)[0].(map[string]any)["id"])
	other := byID(second["applicant"].(map[string]any)["id"])

	// The interviewer in the call, the one who waits on their page, and that
	// page closed.
	nair := ownPage(i.interviewer(0))
	call := num(t, must(t, anon.do("POST", nair+"/items/"+first["item"].(string)+"/call", map[string]any{"video": true}), 200).body, "call.id")
	var guest int64
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT id FROM talk_guests WHERE name = 'Dr. Priya Nair'`).Scan(&guest); err != nil {
		t.Fatal(err)
	}
	if st := hookAs(t, anon, lkSecret, "participant_joined", call, -guest); st != 204 {
		t.Fatalf("hook %d", st)
	}
	must(t, anon.do("POST", ownPage(waits)+"/here", nil), 200)
	o = see()
	if got := state(room(o, 0)["interviewers"].([]any)[0]); got != "call" {
		t.Fatalf("Dr. Nair is %s", got)
	}
	if got := state(o["between"].([]any)[0]); got != "here" {
		t.Fatalf("the one who waits is %s", got)
	}
	now = now.Add(2 * time.Minute)
	if got := state(see()["between"].([]any)[0]); got != "away" {
		t.Fatalf("their page closed: %s", got)
	}

	// Words: to a room, and back.
	words := func(p map[string]any) string {
		t.Helper()
		return fmt.Sprint(must(t, anon.do("GET", ownPage(p), nil), 200).body["words"])
	}
	must(t, alex.do("POST", i.base+"/messages", map[string]any{"room": first["room"], "text": "Five minutes more"}), 204)
	if !strings.Contains(words(missing), "Five minutes more") || !strings.Contains(words(i.interviewer(0)), "Five minutes more") ||
		strings.Contains(words(other), "Five") || strings.Contains(words(waits), "Five") {
		t.Fatal("a room's message went to others, or not to the room")
	}
	must(t, anon.do("POST", ownPage(waits)+"/messages", map[string]any{"text": "  Is it my turn?\u0000 "}), 204)
	if w := see()["words"].([]any); len(w) != 1 || w[0].(map[string]any)["text"] != "Is it my turn?" || w[0].(map[string]any)["name"] != waits["name"] {
		t.Fatalf("what they wrote: %v", w)
	}

	// Somebody waiting is brought in for the one missing: another call. The
	// one missing would have their place in this room later, but is in the
	// other room then: they are one interview short, and in no two rooms.
	i.do("POST", fmt.Sprintf("/rooms/%v/applicant", first["room"]), map[string]any{"applicant": waits["id"]})
	o = see()
	if got := room(o, 0)["applicant"].(map[string]any)["id"]; got != waits["id"] {
		t.Fatalf("room 1 has %v: %v", got, o)
	}
	for _, p := range i.d["places"].([]any) {
		p := p.(map[string]any)
		if p["clash"] != nil {
			t.Fatalf("a clash: %v", i.d["places"])
		}
	}
	if m := byID(missing["id"]); m["has"] != 1.0 || m["wants"] != 2.0 {
		t.Fatalf("the one missing: %v", m)
	}
	must(t, anon.do("POST", ownPage(missing)+"/items/"+first["item"].(string)+"/call", map[string]any{"video": true}), 404)
	if again := num(t, must(t, anon.do("POST", nair+"/items/"+first["item"].(string)+"/call", map[string]any{"video": true}), 200).body, "call.id"); again == call {
		t.Fatal("the one brought in comes into the call of the one before")
	}
	// The two rooms change applicants.
	i.do("POST", fmt.Sprintf("/rooms/%v/applicant", second["room"]), map[string]any{"applicant": waits["id"]})
	o = see()
	if a, b := room(o, 0)["applicant"].(map[string]any)["id"], room(o, 1)["applicant"].(map[string]any)["id"]; a != other["id"] || b != waits["id"] {
		t.Fatalf("changed rooms: %v and %v", a, b)
	}

	// The end of a round; a second time there is none.
	end := fmt.Sprintf("/rooms/%v/end", first["room"])
	i.do("POST", end, nil)
	if r := room(see(), 0); r["on"] != false {
		t.Fatalf("after the end: %v", r)
	}
	must(t, alex.do("POST", i.base+end, nil), 409)

	must(t, ben.do("POST", i.base+"/messages", map[string]any{"text": "x"}), 404)
	must(t, ben.do("POST", i.base+end, nil), 404)
	must(t, ben.do("POST", fmt.Sprintf("%s/rooms/%v/applicant", i.base, first["room"]), map[string]any{"applicant": waits["id"]}), 404)
	must(t, ben.do("GET", i.base+"/now", nil), 404)
}

// TestInterviewMoveKeepsSheets: a score sheet belongs to its interviewer and
// its applicant, whatever the organiser moves on the day; and with blind
// scores nothing of the day as it stands says which number is whose.
func TestInterviewMoveKeepsSheets(t *testing.T) {
	e, _ := callsEnv(t)
	alex := newTalker(t, e, "alex")
	i := newInterviewDay(t, e, alex.client)
	i.do("PUT", "", map[string]any{"title": "Interviews", "day": "2032-01-14", "zone": "UTC", "starts": 570, "length": 20, "gap": 5, "each": 0, "events": []any{}})
	i.do("POST", "/timetable", nil)
	now := time.Date(2032, 1, 14, 9, 36, 0, 0, time.UTC)
	e.app.Interviews.SetClock(func() time.Time { return now })
	anon := e.client()
	see := func() map[string]any { t.Helper(); return must(t, alex.do("GET", i.base+"/now", nil), 200).body }
	o := see()
	first := o["rooms"].([]any)[0].(map[string]any)
	moved := first["applicant"].(map[string]any)
	comes := o["between"].([]any)[0].(map[string]any)
	nair := ownPage(i.interviewer(0))
	about := func(p map[string]any) string { return fmt.Sprintf("%s/applicants/%d/sheet", nair, num(t, p, "id")) }
	save := func(p map[string]any, mark int, done bool) resp {
		return anon.do("PUT", about(p), map[string]any{"marks": map[string]any{"1": mark}, "notes": "", "done": done})
	}

	// Begun, not sent; then the applicant is moved out for somebody else.
	must(t, save(moved, 4, false), 200)
	i.do("POST", fmt.Sprintf("/rooms/%v/applicant", first["room"]), map[string]any{"applicant": comes["id"]})
	page := must(t, anon.do("GET", nair, nil), 200).body
	for _, it := range page["items"].([]any) {
		if it.(map[string]any)["applicant"] == moved["id"] {
			t.Fatalf("the one moved out still has an interview there: %v", page["items"])
		}
	}
	if l, _ := page["sheets"].([]any); len(l) != 1 || l[0].(map[string]any)["applicant"] != moved["id"] {
		t.Fatalf("the sheet begun is not on the page: %v", page["sheets"])
	}
	// The new one's sheet is empty; the other goes on and is sent.
	if s := must(t, anon.do("GET", about(comes), nil), 200).body; len(s["marks"].(map[string]any)) != 0 || s["applicant"] != comes["name"] {
		t.Fatalf("the sheet on the one brought in: %v", s)
	}
	if s := must(t, anon.do("GET", about(moved), nil), 200).body; s["marks"].(map[string]any)["1"] != 4.0 || s["applicant"] != moved["name"] {
		t.Fatalf("the sheet on the one moved out: %v", s)
	}
	must(t, save(moved, 5, true), 200)
	must(t, save(comes, 2, true), 200)
	marks := map[string]any{}
	for _, r := range must(t, alex.do("GET", i.base+"/scores", nil), 200).body["rows"].([]any) {
		r := r.(map[string]any)
		marks[r["name"].(string)] = r["average"]
	}
	if marks[moved["name"].(string)] != 5.0 || marks[comes["name"].(string)] != 2.0 {
		t.Fatalf("the marks went to others: %v", marks)
	}
	// Somebody never met there has no sheet in this room by asking for one.
	must(t, anon.do("PUT", ownPage(i.interviewer(1))+"/applicants/999999/sheet", map[string]any{"marks": map[string]any{"1": 3}, "notes": "", "done": true}), 404)

	// Blind: the overview is as it was, and names no number.
	must(t, alex.do("PATCH", i.base+"/scores", map[string]any{"blind": true}), 200)
	o = see()
	raw := string(must(t, alex.do("GET", i.base+"/now", nil), 200).raw)
	for _, word := range []string{"blind", "score", "sheet", "sent", "Applicant 1", "Applicant 2", "Applicant 3", `"number"`, "average"} {
		if strings.Contains(raw, word) {
			t.Errorf("the overview says %q: %s", word, raw)
		}
	}
	allowed := map[string]bool{"id": true, "name": true, "state": true, "next": true, "nextRoom": true}
	for _, p := range append(o["between"].([]any), o["rooms"].([]any)[0].(map[string]any)["applicant"]) {
		for k := range p.(map[string]any) {
			if !allowed[k] {
				t.Errorf("the overview says %q of an applicant", k)
			}
		}
	}
	table := string(must(t, alex.do("GET", i.base+"/scores", nil), 200).raw)
	for n := range 3 {
		if strings.Contains(table, i.applicant(n)["name"].(string)) {
			t.Errorf("the blind table names %v", i.applicant(n)["name"])
		}
	}
}

// TestInterviewSocialHour: the organiser splits a common session's call into
// rooms, and each person's page is told its own room, never who is in the
// others; an interview has no such rooms.
func TestInterviewSocialHour(t *testing.T) {
	e, _ := callsEnv(t)
	alex := newTalker(t, e, "alex")
	i := newInterviewDay(t, e, alex.client)
	i.do("PUT", "", map[string]any{"title": "Interviews", "day": "2032-01-14", "zone": "UTC", "starts": 570, "length": 20, "gap": 5, "each": 0, "events": []any{
		map[string]any{"id": 0, "title": "Welcome", "starts": 480, "length": 30, "who": "everyone", "video": true, "quiet": true},
		map[string]any{"id": 0, "title": "Social hour", "starts": 780, "length": 60, "who": "applicants", "video": true}}})
	i.do("POST", "/timetable", nil)
	now := time.Date(2032, 1, 14, 13, 1, 0, 0, time.UTC)
	e.app.Interviews.SetClock(func() time.Time { return now })
	anon := e.client()
	amara, lucas := ownPage(i.applicant(0)), ownPage(i.applicant(1))
	items := must(t, anon.do("GET", amara, nil), 200).body["items"].([]any)
	first, last := items[0].(map[string]any), items[len(items)-1].(map[string]any)
	if first["quiet"] != true || last["quiet"] != nil || last["title"] != "Social hour" {
		t.Fatalf("the common sessions: %v and %v", first, last)
	}
	social := "/items/" + last["id"].(string)
	call := num(t, must(t, anon.do("POST", amara+social+"/call", map[string]any{"video": true}), 200).body, "call.id")
	must(t, anon.do("POST", lucas+social+"/call", map[string]any{"video": true}), 200)
	guest := map[string]int64{}
	for _, n := range []string{"Amara Osei", "Lucas Meyer"} {
		var id int64
		if err := e.app.Pool.QueryRow(t.Context(), `SELECT id FROM talk_guests WHERE name = $1`, n).Scan(&id); err != nil {
			t.Fatal(err)
		}
		guest[n] = -id
		if st := hookAs(t, anon, lkSecret, "participant_joined", call, -id); st != 204 {
			t.Fatalf("hook %d", st)
		}
	}
	// The organiser, by the call's own link, as everywhere in Talk.
	link := i.do("POST", social+"/join", nil)["link"].(string)
	meet := "/api/v1/talk/meet/" + link[strings.LastIndex(link, "/")+1:]
	must(t, alex.do("POST", fmt.Sprintf("%s/calls/%d/breakouts", meet, call), map[string]any{"rooms": 2, "minutes": 10,
		"seats": []any{map[string]any{"who": guest["Amara Osei"], "room": 1}, map[string]any{"who": guest["Lucas Meyer"], "room": 2}}}), 200)

	rooms := fmt.Sprintf("%s/calls/%d/breakouts", social, call)
	got := must(t, anon.do("GET", amara+rooms, nil), 200)
	if got.body["open"] != true || got.body["room"] != 1.0 || got.body["host"] != false || got.body["endsAt"] == nil {
		t.Fatalf("Amara's room: %s", got.raw)
	}
	if strings.Contains(string(got.raw), "Lucas") || len(got.body["seats"].([]any)) != 0 {
		t.Fatalf("who is in the other room is said: %s", got.raw)
	}
	must(t, anon.do("POST", amara+rooms+"/join", map[string]any{"room": 1}), 200)
	must(t, anon.do("POST", amara+rooms+"/join", map[string]any{"room": 2}), 422)
	must(t, anon.do("POST", lucas+rooms+"/join", map[string]any{"room": 2}), 200)
	// Interviewers are not at the social hour, and an interview is not split.
	must(t, anon.do("GET", ownPage(i.interviewer(0))+rooms, nil), 404)
	must(t, anon.do("GET", fmt.Sprintf("%s/items/%s/calls/%d/breakouts", amara, items[1].(map[string]any)["id"], call), nil), 422)
}

// TestInterviewPeopleFile: names and addresses are read from what people
// have, whatever its columns are called.
func TestInterviewPeopleFile(t *testing.T) {
	e := newEnv(t)
	e.user("alex", false, "user")
	c := e.client()
	must(t, c.signin("alex", pw), 200)
	for what, file := range map[string]string{
		"headings":      "AAMC ID,Last Name,First Name,Email\n1,Osei,Amara,amara@example.org\n2,Meyer,Lucas,lucas@example.org\n",
		"one name":      "Name;E-mail\nAmara Osei;amara@example.org\nLucas Meyer;lucas@example.org\n",
		"no heading":    "Amara Osei\tamara@example.org\nLucas Meyer\tlucas@example.org\n",
		"address first": "amara@example.org,Amara Osei\nlucas@example.org,Lucas Meyer\n",
	} {
		r := must(t, c.do("POST", "/api/v1/interviews/read", []byte(file)), 200)
		got := []string{}
		for _, p := range r.body["people"].([]any) {
			p := p.(map[string]any)
			got = append(got, fmt.Sprint(p["name"], " ", p["email"]))
		}
		if fmt.Sprint(got) != "[Amara Osei amara@example.org Lucas Meyer lucas@example.org]" {
			t.Errorf("%s: %q", what, got)
		}
	}
	must(t, c.do("POST", "/api/v1/interviews/read", []byte("\x00\x01\x02")), 422)
}
