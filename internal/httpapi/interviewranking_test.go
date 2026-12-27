package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The score list of an interview season (internal/interviews/ranking.go).

// ranked is the list as "name average sheets/wanted", in its order.
func (s *interviewSeason) ranked() (string, map[string]any) {
	s.t.Helper()
	return s.rankedOf(must(s.t, s.c.do("GET", s.base+"/scores", nil), 200))
}

func (s *interviewSeason) rankedOf(r resp) (string, map[string]any) {
	var out []string
	for _, x := range r.body["rows"].([]any) {
		x := x.(map[string]any)
		first, _, _ := strings.Cut(x["name"].(string), " ")
		if r.body["blind"] == true {
			first = "?"
		}
		average := "-"
		if v, ok := x["average"]; ok {
			average = fmt.Sprint(v)
		}
		out = append(out, fmt.Sprintf("%s %s %v/%v", first, average, x["sheets"], x["wanted"]))
	}
	return strings.Join(out, ", "), r.body
}

// key is what names somebody in the list.
func key(list map[string]any, at int) float64 {
	return list["rows"].([]any)[at].(map[string]any)["key"].(float64)
}

func (s *interviewSeason) rank(key float64, to int, blind bool) resp {
	s.t.Helper()
	return s.c.do("PUT", s.base+"/scores/order", map[string]any{"key": key, "to": to, "blind": blind})
}

// cells is all there is in a workbook.
func cells(t *testing.T, raw []byte) string {
	t.Helper()
	var all strings.Builder
	for _, part := range workbookParts(t, raw) {
		all.WriteString(part)
	}
	return all.String()
}

// TestInterviewRanking: the season's list has every applicant with the average
// of their day's sheets, follows the averages until the organiser moves
// somebody, and is without names while they are hidden on one of its days, in
// the file too, with an order of its own.
func TestInterviewRanking(t *testing.T) {
	e := newEnv(t)
	e.user("alex", false, "user")
	e.user("ben", false, "user")
	c, ben := e.client(), e.client()
	must(t, c.signin("alex", pw), 200)
	must(t, ben.signin("ben", pw), 200)
	e.app.Interviews.SetClock(func() time.Time { return time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC) })
	s := newInterviewSeason(t, c)
	first, second := s.day("2032-01-14"), s.day("2032-01-21")
	first.do("POST", "/applicants", people("Amara Osei", "Lucas Meyer"))
	second.do("POST", "/applicants", people("Hana Sato"))
	s.do("POST", "/applicants", people("Noah Brandt", "Grace Lin"))
	first.do("POST", "/timetable", nil)
	second.do("POST", "/timetable", nil)
	give := func(d *interviewDay, by int, name string, mark int) {
		t.Helper()
		must(t, e.client().do("PUT", sheetOf(d.interviewer(by), d.named(name)), score(map[string]any{"1": mark}, "Private note on "+name, true)), 200)
	}
	is := func(want string) map[string]any {
		t.Helper()
		got, list := s.ranked()
		if got != want {
			t.Fatalf("the list is\n%s\nnot\n%s", got, want)
		}
		return list
	}
	is("Amara - 0/2, Grace - 0/0, Hana - 0/2, Lucas - 0/2, Noah - 0/0")
	give(first, 0, "Lucas", 5)
	give(first, 1, "Lucas", 4)
	give(first, 0, "Amara", 3)
	give(second, 0, "Hana", 4)
	list := is("Lucas 4.5 2/2, Hana 4 1/2, Amara 3 1/2, Grace - 0/0, Noah - 0/0")

	// Hana first; whoever is after the last one moved still follows the
	// averages.
	if got, _ := s.rankedOf(must(t, s.rank(key(list, 1), 1, false), 200)); got != "Hana 4 1/2, Lucas 4.5 2/2, Amara 3 1/2, Grace - 0/0, Noah - 0/0" {
		t.Fatalf("moved up: %s", got)
	}
	give(first, 1, "Amara", 5)
	list = is("Hana 4 1/2, Lucas 4.5 2/2, Amara 4 2/2, Grace - 0/0, Noah - 0/0")
	// Noah second: Hana and Noah are placed. Hana third: all three are.
	must(t, s.rank(key(list, 4), 2, false), 200)
	list = is("Hana 4 1/2, Noah - 0/0, Lucas 4.5 2/2, Amara 4 2/2, Grace - 0/0")
	must(t, s.rank(key(list, 0), 3, false), 200)
	give(second, 1, "Hana", 1)
	named := "Noah - 0/0, Lucas 4.5 2/2, Hana 2.5 2/2, Amara 4 2/2, Grace - 0/0"
	list = is(named)
	amara := key(list, 3)
	must(t, s.rank(999999, 1, false), 404)
	must(t, ben.do("GET", s.base+"/scores", nil), 404)
	must(t, ben.do("GET", s.base+"/scores.xlsx", nil), 404)
	must(t, ben.do("PUT", s.base+"/scores/order", map[string]any{"key": amara, "to": 1, "blind": false}), 404)

	// The names hidden on one day are hidden on the list: numbers, by the
	// averages again, and nothing that leads to a person.
	hide := func(blind bool) {
		t.Helper()
		must(t, c.do("PATCH", second.base+"/scores", map[string]any{"blind": blind}), 200)
	}
	hide(true)
	if r := s.rank(amara, 1, false); r.code() != "interview_changed" {
		t.Fatalf("moved by name while they are hidden: %d %s", r.status, r.raw)
	}
	list = is("? 4.5 2/2, ? 4 2/2, ? 2.5 2/2, ? - 0/0, ? - 0/0")
	tells := func(text string) {
		t.Helper()
		for _, word := range []string{"Amara", "Lucas", "Hana", "Noah", "Grace", "@", "Private", "Nair", "Okafor", "2032"} {
			if strings.Contains(text, word) {
				t.Errorf("without names it says %q: %s", word, text)
			}
		}
	}
	tells(string(must(t, c.do("GET", s.base+"/scores", nil), 200).raw))
	file := cells(t, must(t, c.do("GET", s.base+"/scores.xlsx", nil), 200).raw)
	tells(file)
	if !strings.Contains(file, "Applicant 1") || !strings.Contains(file, "4.5") {
		t.Fatalf("the file: %s", file)
	}
	numbers := map[float64]bool{}
	for i := range 5 {
		k := key(list, i)
		if numbers[k] = true; k < 1 || k > 5 {
			t.Fatalf("a key that is no number: %v", k)
		}
	}
	// The best goes third by number, and the list says nothing of the order
	// made with names, nor that order of this one until the names are shown.
	must(t, s.rank(key(list, 0), 3, true), 200)
	is("? 4 2/2, ? 2.5 2/2, ? 4.5 2/2, ? - 0/0, ? - 0/0")
	if len(numbers) != 5 {
		t.Fatalf("numbers given twice: %v", numbers)
	}
	shown := must(t, c.do("DELETE", s.base+"/scores/blind", nil), 200)
	if got, _ := s.rankedOf(shown); got != "Amara 4 2/2, Hana 2.5 2/2, Lucas 4.5 2/2, Grace - 0/0, Noah - 0/0" {
		t.Fatalf("with the names: %s", got)
	}
	if second.scores().body["scoring"].(map[string]any)["blind"] != false {
		t.Fatal("the day still hides the names")
	}
	if file := cells(t, must(t, c.do("GET", s.base+"/scores.xlsx", nil), 200).raw); !strings.Contains(file, "Amara Osei") {
		t.Fatalf("the file with names: %s", file)
	}
	// Hidden and shown again without a move, the order is as it was.
	hide(true)
	is("? 4.5 2/2, ? 4 2/2, ? 2.5 2/2, ? - 0/0, ? - 0/0")
	hide(false)
	is("Amara 4 2/2, Hana 2.5 2/2, Lucas 4.5 2/2, Grace - 0/0, Noah - 0/0")

	// Nothing of it in the season's own answer, nor by an applicant's links.
	s.places(second, 5)
	for what, text := range map[string]string{
		"the season":              string(must(t, c.do("GET", s.base, nil), 200).raw),
		"the link to choose by":   string(must(t, e.client().do("GET", s.datesOf("Amara"), nil), 200).raw),
		"the page of their day":   string(must(t, e.client().do("GET", ownPage(first.named("Amara")), nil), 200).raw),
		"the scores by that link": string(must(t, e.client().do("GET", s.datesOf("Amara")+"/scores", nil), 404).raw),
	} {
		for _, word := range []string{"average", "place\"", "placed", "rank", "sheets\":", "blind"} {
			if strings.Contains(text, word) {
				t.Errorf("%s says %q: %s", what, word, text)
			}
		}
	}
	must(t, e.client().do("GET", s.base+"/scores", nil), 401)
}
