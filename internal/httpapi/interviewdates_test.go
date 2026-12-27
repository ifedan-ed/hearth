package httpapi_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Applicants of an interview season choosing their own date
// (internal/interviews/dates.go).

// datesOf is the API address of an applicant's own page to choose by.
func (s *interviewSeason) datesOf(name string) string {
	s.t.Helper()
	link := s.one(name)["link"].(string)
	_, token, ok := strings.Cut(link, "/interview/dates/")
	if !ok || len(token) != 32 {
		s.t.Fatalf("the link of %s: %s", name, link)
	}
	return "/api/v1/interview-dates/" + token
}

func (s *interviewSeason) places(day *interviewDay, n int) {
	s.t.Helper()
	s.do("PUT", fmt.Sprintf("/days/%.0f", day.d["id"]), map[string]any{"places": n})
}

// options are the days a page offers: "open", "full" or "closed" by their id.
func options(r resp) map[float64]string {
	out := map[float64]string{}
	for _, d := range r.body["days"].([]any) {
		d := d.(map[string]any)
		switch {
		case d["open"] != true:
			out[d["id"].(float64)] = "closed"
		case d["full"] == true:
			out[d["id"].(float64)] = "full"
		default:
			out[d["id"].(float64)] = "open"
		}
	}
	return out
}

// TestInterviewDates: an applicant chooses, changes and cancels by their link
// until the last day for it; a full day is waited for, and whoever waited
// longest gets the place that becomes free, giving back the one they had.
func TestInterviewDates(t *testing.T) {
	e := newEnv(t)
	e.user("alex", false, "user")
	c, anon := e.client(), e.client()
	must(t, c.signin("alex", pw), 200)
	now := time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC)
	e.app.Interviews.SetClock(func() time.Time { return now })
	s := newInterviewSeason(t, c)
	first, second, third := s.day("2032-01-14"), s.day("2032-01-21"), s.day("2032-01-28")
	s.do("POST", "/applicants", people("Amara Osei", "Lucas Meyer", "Hana Sato", "Noah Brandt"))
	id := func(d *interviewDay) float64 { return d.d["id"].(float64) }
	choose := func(name string, d *interviewDay, wait bool) resp {
		t.Helper()
		return anon.do("PUT", s.datesOf(name), map[string]any{"day": id(d), "wait": wait})
	}
	stands := func(name, state string, d *interviewDay) {
		t.Helper()
		s.do("GET", "", nil)
		a := s.one(name)
		if a["state"] != state || (d == nil) != (a["day"] == nil) || d != nil && a["day"] != id(d) {
			t.Fatalf("%s should be %s: %v", name, state, a)
		}
	}

	// Nothing is open yet.
	if got := options(must(t, anon.do("GET", s.datesOf("Amara"), nil), 200)); len(got) != 0 {
		t.Fatalf("before a day is open: %v", got)
	}
	if r := must(t, choose("Amara", first, false), 409); r.code() != "interview_date_closed" {
		t.Fatalf("a day that is not open: %s", r.raw)
	}
	s.places(first, 1)
	s.places(second, 1)

	// Chosen; full for the next, who waits and holds another date meanwhile.
	if r := must(t, choose("Amara", first, false), 200); r.body["day"] != id(first) || options(r)[id(first)] != "open" {
		t.Fatalf("chosen: %s", r.raw)
	}
	stands("Amara", "chosen", first)
	if r := must(t, choose("Lucas", first, false), 409); r.code() != "interview_date_full" {
		t.Fatalf("a full day: %s", r.raw)
	}
	must(t, choose("Lucas", first, true), 200)
	stands("Lucas", "waiting", nil)
	now = now.Add(time.Minute)
	must(t, choose("Hana", first, true), 200)
	if r := must(t, choose("Lucas", second, false), 200); r.body["day"] != id(second) || r.body["wait"] != id(first) {
		t.Fatalf("a date and a wait: %s", r.raw)
	}
	now = now.Add(time.Minute)
	must(t, choose("Noah", second, true), 200)
	s.do("GET", "", nil)
	if d := s.d["days"].([]any)[0].(map[string]any); d["waiting"] != 2.0 || d["places"] != 1.0 || d["until"] != "2032-01-07" {
		t.Fatalf("the day for its organiser: %v", d)
	}

	// Amara cancels: Lucas has waited longest and moves there, and what they
	// had is Noah's.
	if r := must(t, anon.do("DELETE", s.datesOf("Amara"), nil), 200); r.body["out"] != true || r.body["day"] != nil {
		t.Fatalf("cancelled: %s", r.raw)
	}
	stands("Amara", "out", nil)
	stands("Lucas", "chosen", first)
	stands("Noah", "chosen", second)
	stands("Hana", "waiting", nil)
	// Another place on the day is Hana's at once.
	s.places(first, 2)
	stands("Hana", "chosen", first)
	// Amara comes after all, waits, and no longer waits.
	if r := must(t, choose("Amara", first, true), 200); r.body["out"] != false || r.body["wait"] != id(first) {
		t.Fatalf("after all: %s", r.raw)
	}
	must(t, anon.do("DELETE", s.datesOf("Amara")+"/wait", nil), 200)
	stands("Amara", "added", nil)

	// With a timetable, a change is shown on the day until it was seen, and
	// the others' times stay.
	first.do("POST", "/timetable", nil)
	hana := first.named("Hana")
	places := func(who any) (out []string) {
		for _, p := range first.d["places"].([]any) {
			if p := p.(map[string]any); p["applicant"] == who {
				out = append(out, fmt.Sprint(p["room"], p["round"]))
			}
		}
		return out
	}
	was := fmt.Sprint(places(hana["id"]))
	s.places(third, 5)
	must(t, choose("Lucas", third, false), 200)
	must(t, choose("Amara", first, false), 200)
	first.again()
	var changes []string
	for _, x := range first.d["changes"].([]any) {
		x := x.(map[string]any)
		changes = append(changes, fmt.Sprint(x["name"], " ", x["came"]))
	}
	if fmt.Sprint(changes) != "[Lucas Meyer false Amara Osei true]" || was == "[]" || fmt.Sprint(places(hana["id"])) != was {
		t.Fatalf("what the day says: %v, %v", changes, first.d["places"])
	}
	if s.do("GET", "", nil); s.d["days"].([]any)[0].(map[string]any)["changes"] != 2.0 || len(third.again().d["changes"].([]any)) != 0 {
		t.Fatalf("on the season: %v", s.d["days"])
	}
	if first.do("DELETE", "/changes", nil); len(first.d["changes"].([]any)) != 0 {
		t.Fatalf("seen: %v", first.d["changes"])
	}

	// Also where the only one with a time leaves.
	fourth := s.day("2032-02-04")
	s.places(fourth, 1)
	must(t, choose("Lucas", fourth, false), 200)
	fourth.do("POST", "/timetable", nil)
	must(t, choose("Lucas", third, false), 200)
	must(t, choose("Noah", fourth, false), 200)
	must(t, choose("Noah", second, false), 200)
	if n := len(fourth.again().d["changes"].([]any)); n != 3 {
		t.Fatalf("one left, one came and left: %v", fourth.d["changes"])
	}
	s.places(fourth, 0)

	// The last day to change the first date is 7 January, in New York.
	now = time.Date(2032, 1, 8, 4, 59, 0, 0, time.UTC)
	if got := options(must(t, anon.do("GET", s.datesOf("Hana"), nil), 200)); got[id(first)] != "open" || got[id(third)] != "open" {
		t.Fatalf("on the last evening: %v", got)
	}
	now = now.Add(time.Minute)
	if got := options(must(t, anon.do("GET", s.datesOf("Hana"), nil), 200)); len(got) != 1 || got[id(first)] != "closed" {
		t.Fatalf("after it: %v", got)
	}
	for _, r := range []resp{choose("Hana", third, false), anon.do("DELETE", s.datesOf("Hana"), nil), choose("Noah", first, false)} {
		if r.code() != "interview_date_closed" {
			t.Fatalf("after the last day: %d %s", r.status, r.raw)
		}
	}
	// Other days still can be, and until later when the organiser says so.
	must(t, choose("Noah", third, false), 200)
	s.do("PUT", "", map[string]any{"title": "Pediatrics 2031-32", "notice": 3})
	must(t, choose("Hana", third, false), 200)

	// Another link: the one before opens nothing.
	old := s.datesOf("Hana")
	s.do("POST", fmt.Sprintf("/applicants/%.0f/link", s.one("Hana")["id"]), nil)
	must(t, anon.do("GET", old, nil), 404)
	must(t, anon.do("PUT", old, map[string]any{"day": id(second)}), 404)
	must(t, anon.do("GET", s.datesOf("Hana"), nil), 200)
	must(t, anon.do("POST", s.base+"/invite", map[string]any{}), 401)
	must(t, anon.do("PUT", fmt.Sprintf("%s/days/%.0f", s.base, id(first)), map[string]any{"places": 9}), 401)
}

// TestInterviewDatesLastPlace: of several who take the last place at the same
// moment one gets it, and so with a place that becomes free.
func TestInterviewDatesLastPlace(t *testing.T) {
	e := newEnv(t)
	e.user("alex", false, "user")
	c := e.client()
	must(t, c.signin("alex", pw), 200)
	e.app.Interviews.SetClock(func() time.Time { return time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC) })
	s := newInterviewSeason(t, c)
	names := []string{"Amara Osei", "Lucas Meyer", "Hana Sato", "Noah Brandt", "Grace Lin", "Omar Farouk", "Leila Haddad", "Mateo Ruiz"}
	s.do("POST", "/applicants", people(names...))
	for round, on := range []string{"2032-01-14", "2032-01-21", "2032-01-28"} {
		day := s.day(on)
		s.places(day, 1)
		s.do("GET", "", nil)
		got := make([]resp, len(names))
		var wg sync.WaitGroup
		for n, name := range names {
			page, anon := s.datesOf(name), e.client()
			wg.Go(func() { got[n] = anon.do("PUT", page, map[string]any{"day": day.d["id"], "wait": round == 2 && n > 3}) })
		}
		wg.Wait()
		have := 0
		for n, r := range got {
			switch {
			case r.status == 200 && r.body["day"] == day.d["id"]:
				have++
			case r.status == 200 && r.body["wait"] == day.d["id"], r.code() == "interview_date_full":
			default:
				t.Fatalf("%s: %d %s", names[n], r.status, r.raw)
			}
		}
		if day.again(); have != 1 || len(day.d["applicants"].([]any)) != 1 {
			t.Fatalf("%d were told they have the last place of %s, and it has %d", have, on, len(day.d["applicants"].([]any)))
		}
	}
}

// TestInterviewDatesTellNothing: an applicant's link to choose by says that a
// day is full, and nothing else of anybody: no name, no number, no waiting,
// no score.
func TestInterviewDatesTellNothing(t *testing.T) {
	e := newEnv(t)
	e.user("alex", false, "user")
	c := e.client()
	must(t, c.signin("alex", pw), 200)
	e.app.Interviews.SetClock(func() time.Time { return time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC) })
	s := newInterviewSeason(t, c)
	first, second := s.day("2032-01-14"), s.day("2032-01-21")
	s.do("POST", "/applicants", people("Amara Osei", "Lucas Meyer", "Hana Sato", "Noah Brandt"))
	s.places(first, 2)
	s.places(second, 7)
	put := func(name string, d *interviewDay) string {
		return string(must(t, e.client().do("PUT", s.datesOf(name), map[string]any{"day": d.d["id"], "wait": true}), 200).raw)
	}
	text := put("Amara", first) + put("Hana", first)
	// Lucas's page of a full day is the same whether nobody waits or one does.
	page := s.datesOf("Lucas")
	before := string(must(t, e.client().do("GET", page, nil), 200).raw)
	put("Noah", first)
	after := string(must(t, e.client().do("GET", page, nil), 200).raw)
	if before != after {
		t.Fatalf("somebody waiting shows:\n%s\n%s", before, after)
	}
	first.do("POST", "/timetable", nil)
	mine := after + put("Lucas", first) + put("Lucas", second) + string(must(t, e.client().do("DELETE", page+"/wait", nil), 200).raw) +
		string(must(t, e.client().do("DELETE", page, nil), 200).raw)
	boot := e.client().do("GET", "/interview/dates/"+strings.TrimPrefix(page, "/api/v1/interview-dates/"), nil)
	if boot.header.Get("Referrer-Policy") != "no-referrer" || boot.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("the page's headers: %v", boot.header)
	}
	mine += string(boot.raw)
	for _, word := range []string{"Amara", "Hana", "Noah", "Osei", "Sato", "Brandt", "@", "waiting", "places", "applicants", "score", "blind", "undelivered", "Nair", "Okafor", "Interviews 2032"} {
		if strings.Contains(mine, word) {
			t.Errorf("Lucas's link says %q: %s", word, mine)
		}
	}
	if !strings.Contains(text, "Amara Osei") {
		t.Fatalf("their own name: %s", text)
	}
	// The link to choose by is not the one of the day, nor the other way.
	must(t, e.client().do("GET", "/api/v1/interview/"+strings.TrimPrefix(page, "/api/v1/interview-dates/"), nil), 404)
	must(t, e.client().do("GET", strings.Replace(ownPage(first.named("Amara")), "/interview/", "/interview-dates/", 1), nil), 404)
}
