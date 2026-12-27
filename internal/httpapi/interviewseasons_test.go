package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Interview seasons (internal/interviews/season.go): one list of applicants
// over several interview days.

type interviewSeason struct {
	t    *testing.T
	c    *client
	base string
	d    map[string]any
}

func newInterviewSeason(t *testing.T, c *client) *interviewSeason {
	t.Helper()
	made := must(t, c.do("POST", "/api/v1/interview-seasons", map[string]any{"title": "Pediatrics 2031-32"}), 201)
	return &interviewSeason{t: t, c: c, base: fmt.Sprintf("/api/v1/interview-seasons/%d", num(t, made.body, "id")), d: made.body}
}

func (s *interviewSeason) do(method, path string, in any) map[string]any {
	s.t.Helper()
	s.d = must(s.t, s.c.do(method, s.base+path, in), 200).body
	return s.d
}

// one is an applicant on the list by the first name.
func (s *interviewSeason) one(name string) map[string]any {
	s.t.Helper()
	for _, a := range s.d["applicants"].([]any) {
		if a := a.(map[string]any); strings.HasPrefix(a["name"].(string), name) {
			return a
		}
	}
	s.t.Fatalf("%s is not on the list: %v", name, s.d["applicants"])
	return nil
}

// save changes an applicant; what is not in change stays.
func (s *interviewSeason) save(name string, change map[string]any) resp {
	s.t.Helper()
	a := s.one(name)
	body := map[string]any{"name": a["name"], "email": a["email"]}
	for k, v := range change {
		body[k] = v
	}
	r := s.c.do("PUT", fmt.Sprintf("%s/applicants/%.0f", s.base, a["id"]), body)
	if r.status == 200 {
		s.d = r.body
	}
	return r
}

// day makes one of its days, with a room.
func (s *interviewSeason) day(on string) *interviewDay {
	s.t.Helper()
	made := must(s.t, s.c.do("POST", "/api/v1/interviews", map[string]any{"title": "Interviews " + on, "day": on, "zone": "America/New_York", "season": s.d["id"]}), 201)
	i := &interviewDay{t: s.t, c: s.c, base: fmt.Sprintf("/api/v1/interviews/%d", num(s.t, made.body, "id")), d: made.body}
	i.do("POST", "/rooms", map[string]any{"name": "Room 1", "people": []any{map[string]any{"name": "Dr. Priya Nair", "email": "priya@example.org"}}})
	i.do("POST", "/rooms", map[string]any{"name": "Room 2", "people": []any{map[string]any{"name": "Dr. Sam Okafor", "email": "sam@example.org"}}})
	return i
}

func (i *interviewDay) again() *interviewDay { i.t.Helper(); i.do("GET", "", nil); return i }

func (i *interviewDay) named(name string) map[string]any {
	i.t.Helper()
	for n := range i.d["applicants"].([]any) {
		if strings.HasPrefix(i.applicant(n)["name"].(string), name) {
			return i.applicant(n)
		}
	}
	i.t.Fatalf("%s is not on the day: %v", name, i.d["applicants"])
	return nil
}

func people(names ...string) map[string]any {
	var list []any
	for _, n := range names {
		first, _, _ := strings.Cut(n, " ")
		list = append(list, map[string]any{"name": n, "email": strings.ToLower(first) + "@example.org"})
	}
	return map[string]any{"people": list}
}

// TestInterviewSeason: a season has one list for all its days. A day that was
// there before brings its applicants, somebody typed on a day is on the list,
// nobody is on two days to come, and a day by itself is as it always was.
func TestInterviewSeason(t *testing.T) {
	e := newEnv(t)
	e.user("alex", false, "user")
	e.user("ben", false, "user")
	c, ben := e.client(), e.client()
	must(t, c.signin("alex", pw), 200)
	must(t, ben.signin("ben", pw), 200)
	now := time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC)
	e.app.Interviews.SetClock(func() time.Time { return now })
	alone := newInterviewDay(t, e, c) // Amara, Lucas and Hana on 14 January
	s := newInterviewSeason(t, c)
	if alone.d["season"] != nil {
		t.Fatalf("a day by itself: %v", alone.d["season"])
	}
	s.do("POST", "/applicants", people("Noah Brandt", "Amara Osei", "Grace Lin"))
	s.do("POST", "/applicants", people("Noah Brandt"))
	if n := len(s.d["applicants"].([]any)); n != 3 || s.one("Noah")["state"] != "added" {
		t.Fatalf("the list: %v", s.d["applicants"])
	}

	// The day comes into the season with its people. Amara is the one there.
	first := alone
	first.do("PUT", "/season", map[string]any{"season": s.d["id"]})
	s.do("GET", "", nil)
	if n := len(s.d["applicants"].([]any)); n != 5 || s.one("Amara")["state"] != "chosen" || s.one("Amara")["day"] != first.d["id"] || s.one("Noah")["state"] != "added" {
		t.Fatalf("with a day: %v", s.d["applicants"])
	}
	other := newInterviewSeason(t, c)
	if r := must(t, c.do("PUT", first.base+"/season", map[string]any{"season": other.d["id"]}), 409); r.code() != "interview_in_season" {
		t.Fatalf("into another season: %s", r.raw)
	}

	// Typed on a second day: on the list too, but not who has a day.
	second := s.day("2032-01-21")
	second.do("POST", "/applicants", people("Omar Farouk"))
	if r := must(t, c.do("POST", second.base+"/applicants", people("Lucas Meyer")), 409); r.code() != "interview_elsewhere" || !strings.Contains(string(r.raw), "Lucas Meyer is on the interview day of 14 January 2032") {
		t.Fatalf("on two days: %s", r.raw)
	}
	if s.do("GET", "", nil); s.one("Omar")["day"] != second.d["id"] || len(s.d["days"].([]any)) != 2 {
		t.Fatalf("typed on a day: %v", s.d)
	}

	// Put on a day by hand from the list.
	must(t, s.save("Noah", map[string]any{"day": second.d["id"]}), 200)
	if second.again(); second.named("Noah")["email"] != "noah@example.org" || s.one("Noah")["state"] != "chosen" {
		t.Fatalf("by hand: %v", second.d["applicants"])
	}
	// One name and address, wherever it is changed.
	must(t, s.save("Noah", map[string]any{"name": "Noah J. Brandt", "email": "nj@example.org"}), 200)
	if second.again(); second.named("Noah")["name"] != "Noah J. Brandt" || second.named("Noah")["email"] != "nj@example.org" {
		t.Fatalf("renamed on the list: %v", second.named("Noah"))
	}
	second.do("PUT", fmt.Sprintf("/applicants/%.0f", second.named("Omar")["id"]), map[string]any{"name": "Omar N. Farouk", "email": "omar@example.org", "out": true, "apart": []any{}})
	if s.do("GET", "", nil); s.one("Omar")["name"] != "Omar N. Farouk" || s.one("Omar")["state"] != "out" || s.one("Omar")["day"] != nil {
		t.Fatalf("does not come, said on the day: %v", s.one("Omar"))
	}
	must(t, s.save("Omar", map[string]any{"out": false, "day": second.d["id"]}), 200)
	if second.again(); second.named("Omar")["out"] != false || len(second.d["applicants"].([]any)) != 2 {
		t.Fatalf("comes after all: %v", second.d["applicants"])
	}

	// The day over: interviewed; nobody is put on it any more, and somebody
	// else's things are not found.
	now = time.Date(2032, 1, 15, 4, 59, 0, 0, time.UTC)
	if s.do("GET", "", nil); s.one("Amara")["state"] != "chosen" {
		t.Fatalf("a minute before midnight in New York: %v", s.one("Amara"))
	}
	now = now.Add(time.Minute)
	if s.do("GET", "", nil); s.one("Amara")["state"] != "interviewed" || s.one("Noah")["state"] != "chosen" {
		t.Fatalf("the day after: %v", s.d["applicants"])
	}
	if r := s.save("Grace", map[string]any{"day": first.d["id"]}); r.code() != "interview_day_over" {
		t.Fatalf("on a day that is over: %s", r.raw)
	}
	must(t, ben.do("GET", s.base, nil), 404)
	must(t, ben.do("PUT", second.base+"/season", map[string]any{"season": 0}), 404)
	must(t, ben.do("POST", "/api/v1/interviews", map[string]any{"title": "Mine", "day": "2032-01-14", "zone": "UTC", "season": s.d["id"]}), 404)

	// Out of the season, a day keeps its people and the list its names. The
	// season deleted, its days stay.
	first.do("PUT", "/season", map[string]any{"season": 0})
	if s.do("GET", "", nil); len(first.d["applicants"].([]any)) != 3 || first.d["season"] != nil || s.one("Amara")["day"] != nil || len(s.d["days"].([]any)) != 1 {
		t.Fatalf("out of the season: %v", s.d)
	}
	s.do("DELETE", fmt.Sprintf("/applicants/%.0f", s.one("Noah")["id"]), nil)
	if second.again(); len(second.d["applicants"].([]any)) != 1 {
		t.Fatalf("deleted from the list: %v", second.d["applicants"])
	}
	must(t, c.do("DELETE", s.base, nil), 204)
	must(t, c.do("GET", s.base, nil), 404)
	if second.again(); second.d["season"] != nil || len(second.d["applicants"].([]any)) != 1 {
		t.Fatalf("the season's day after it: %v", second.d)
	}
}

// TestInterviewSeasonMove: somebody put on another day keeps their link, their
// application and whom they never meet; the others' times stay as they were;
// and a sheet begun on them stays with its interviewer.
func TestInterviewSeasonMove(t *testing.T) {
	e := newEnv(t)
	e.user("alex", false, "user")
	c := e.client()
	must(t, c.signin("alex", pw), 200)
	s := newInterviewSeason(t, c)
	first, second := s.day("2032-01-14"), s.day("2032-01-21")
	first.do("POST", "/applicants", people("Amara Osei", "Lucas Meyer", "Hana Sato"))
	amara := first.named("Amara")
	first.do("PUT", fmt.Sprintf("/applicants/%.0f", amara["id"]), map[string]any{"name": "Amara Osei", "email": "amara@example.org", "out": false, "apart": []any{first.interviewer(0)["id"]}})
	first.do("PUT", fmt.Sprintf("/applicants/%.0f/application", amara["id"]), []byte(applicationPDF+"Amara"))
	first.do("POST", "/timetable", nil)
	times := func() string {
		var out []string
		for _, p := range first.d["places"].([]any) {
			if p := p.(map[string]any); p["applicant"] != amara["id"] {
				out = append(out, fmt.Sprint(p["room"], p["round"], p["applicant"]))
			}
		}
		return strings.Join(out, " ")
	}
	before := times()
	s.do("GET", "", nil)
	must(t, s.save("Amara", map[string]any{"day": second.d["id"]}), 200)
	first.again()
	second.again()
	moved := second.named("Amara")
	if len(first.d["applicants"].([]any)) != 2 || times() != before {
		t.Fatalf("the day left: %v", first.d)
	}
	if moved["link"] != amara["link"] || moved["file"] == nil || moved["sentAt"] != nil || fmt.Sprint(moved["apart"]) != fmt.Sprint([]any{second.interviewer(0)["id"]}) {
		t.Fatalf("on the other day: %v", moved)
	}
	second.do("POST", "/timetable", nil)
	if moved = second.named("Amara"); moved["has"] != 1.0 {
		t.Fatalf("kept apart there too: %v", moved)
	}

	// Dr. Okafor has begun a sheet: Amara is one who does not come there, and
	// new on the first day again.
	must(t, e.client().do("PUT", sheetOf(second.interviewer(1), moved), score(map[string]any{"1": 4}, "Good questions", true)), 200)
	must(t, s.save("Amara", map[string]any{"day": first.d["id"]}), 200)
	first.again()
	second.again()
	if second.named("Amara")["out"] != true || first.named("Amara")["out"] != false || first.named("Amara")["id"] == second.named("Amara")["id"] {
		t.Fatalf("with a sheet: %v and %v", first.named("Amara"), second.named("Amara"))
	}
	if rows := second.scores().body["rows"].([]any); len(rows) != 1 {
		t.Fatalf("the sheet: %v", rows)
	}

	// Deleting the day somebody left does not take their application.
	must(t, c.do("DELETE", second.base, nil), 204)
	if first.again(); first.named("Lucas")["out"] != false {
		t.Fatalf("the other day: %v", first.d)
	}
}
