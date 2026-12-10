package httpapi_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// speedForm is the form the speed test measures: a dozen questions of
// the usual kinds in two sections, as a club's or a school's form is.
func speedForm() map[string]any {
	return map[string]any{"sections": []any{
		map[string]any{"id": "s1", "questions": []any{
			map[string]any{"id": "name", "kind": "short", "title": "Name", "required": true},
			map[string]any{"id": "mail", "kind": "email", "title": "Email"},
			map[string]any{"id": "come", "kind": "single", "title": "Coming?", "required": true, "choices": []string{"Yes", "No", "Maybe"}},
			map[string]any{"id": "days", "kind": "multiple", "title": "Days", "choices": []string{"Mon", "Tue", "Wed", "Thu", "Fri"}},
			map[string]any{"id": "size", "kind": "dropdown", "title": "Shirt", "choices": []string{"S", "M", "L", "XL"}},
			map[string]any{"id": "age", "kind": "number", "title": "Age", "min": 1, "max": 120},
		}},
		map[string]any{"id": "s2", "title": "About it", "questions": []any{
			map[string]any{"id": "rate", "kind": "scale", "title": "Last year", "min": 1, "max": 10},
			map[string]any{"id": "stars", "kind": "rating", "title": "Food"},
			map[string]any{"id": "meals", "kind": "grid", "title": "Meals", "rows": []string{"Lunch", "Dinner"}, "choices": []string{"Meat", "Fish", "None"}},
			map[string]any{"id": "when", "kind": "date", "title": "Arriving"},
			map[string]any{"id": "note", "kind": "long", "title": "Anything else"},
		}},
	}}
}

// speedAnswer is the i-th answer to speedForm, as the fill page sends it.
func speedAnswer(i int) map[string][]string {
	days := []string{"Mon", "Tue", "Wed", "Thu", "Fri"}
	return map[string][]string{
		"q.name": {"Person " + strconv.Itoa(i)}, "q.mail": {fmt.Sprintf("p%d@example.com", i)},
		"q.come": {[]string{"Yes", "No", "Maybe"}[i%3]}, "q.days": {days[i%5], days[(i+2)%5]},
		"q.size": {[]string{"S", "M", "L", "XL"}[i%4]}, "q.age": {strconv.Itoa(18 + i%50)},
		"q.rate": {strconv.Itoa(1 + i%10)}, "q.stars": {strconv.Itoa(1 + i%5)},
		"q.meals.0": {"Fish"}, "q.meals.1": {"Meat"}, "q.when": {"2027-03-0" + strconv.Itoa(1+i%9)},
		"q.note": {"A few words from person " + strconv.Itoa(i)},
	}
}

// TestFormsSpeed measures what a person answering and the owner reading
// feel: the public fill page, a public answer sent, and the summary of a
// form with 1,000 answers (docs/performance.md, "Forms"). The figures
// are logged; the budgets hold without the race detector only.
func TestFormsSpeed(t *testing.T) {
	if testing.Short() {
		t.Skip("-short leaves the speed test out")
	}
	e := newEnv(t)
	e.user("olu", false, "")
	oc, anon := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	made := must(t, oc.do("POST", "/api/v1/forms", map[string]any{"title": "Speed"}), 201).body
	id := int64(made["id"].(float64))
	base := fmt.Sprintf("/api/v1/forms/%d", id)
	addr := made["address"].(string)
	token := addr[strings.LastIndex(addr, "/")+1:]
	must(t, oc.do("PUT", base, map[string]any{"version": made["version"], "title": "Speed", "body": speedForm()}), 200)
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone"}), 200)
	t.Logf("race detector on: %v (the budgets are held only without it)", raceOn)

	report := func(name string, ds []time.Duration, budget time.Duration) {
		p95 := ds[len(ds)*95/100]
		t.Logf("%-40s p50 %6.1f  p95 %6.1f ms (budget %v)", name, ms(ds[len(ds)/2]), ms(p95), budget)
		if p95 > budget && !raceOn {
			t.Errorf("%s: p95 %v over its budget %v", name, p95, budget)
		}
	}
	// The public fill page, as a stranger opens it.
	ds, _ := timeIt(30, func() int {
		st, _, page := anon.formPage(t, "/p/f/"+token)
		if st != 200 {
			t.Fatalf("the fill page: %d", st)
		}
		return len(page)
	})
	report("the public fill page", ds, 40*time.Millisecond)
	// Public answers: under the link's limit of 30 in ten minutes.
	i := 0
	ds, _ = timeIt(20, func() int {
		i++
		st, _, page := anon.formPost(t, token, speedAnswer(i), nil)
		if st != 303 {
			t.Fatalf("a public answer: %d %s", st, page)
		}
		return 0
	})
	report("a public answer sent", ds, 80*time.Millisecond)

	// 1,000 answers in all, the rest sent signed in (no link limit), then
	// the owner's summary.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "signed_in"}), 200)
	for i < 1000 {
		i++
		if st, _, page := oc.formPost(t, token, speedAnswer(i), nil); st != 303 {
			t.Fatalf("answer %d: %d %s", i, st, page)
		}
	}
	ds, _ = timeIt(30, func() int { return rawGet(t, oc, base+"/summary") })
	report("the summary of 1,000 answers", ds, 150*time.Millisecond)

	// The same form as a quiz with Other and a ranking: the fill page,
	// an answer, and the summary, which then scores every answer too.
	body := speedForm()
	qs := body["sections"].([]any)[0].(map[string]any)["questions"].([]any)
	qs[2].(map[string]any)["other"] = true
	qs[2].(map[string]any)["correct"] = []string{"Yes"}
	qs[4].(map[string]any)["correct"] = []string{"M"}
	qs = append(qs, map[string]any{"id": "rank", "kind": "ranking", "title": "Order", "choices": []string{"Price", "Place", "Food"}})
	body["sections"].([]any)[0].(map[string]any)["questions"] = qs
	made = must(t, oc.do("POST", "/api/v1/forms", map[string]any{"title": "Speed quiz"}), 201).body
	base = fmt.Sprintf("/api/v1/forms/%d", int64(made["id"].(float64)))
	addr = made["address"].(string)
	token = addr[strings.LastIndex(addr, "/")+1:]
	must(t, oc.do("PUT", base, map[string]any{"version": made["version"], "title": "Speed quiz", "body": body}), 200)
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone", "quiz": true}), 200)
	quizAnswer := func(i int) map[string][]string {
		a := speedAnswer(i)
		if i%3 == 2 {
			a["q.come"], a["q.come.other"] = []string{"Other"}, []string{"Online"}
		}
		a["q.rank.0"], a["q.rank.1"], a["q.rank.2"] = []string{strconv.Itoa(1 + i%3)}, []string{strconv.Itoa(1 + (i+1)%3)}, []string{strconv.Itoa(1 + (i+2)%3)}
		return a
	}
	ds, _ = timeIt(30, func() int {
		_, _, page := anon.formPage(t, "/p/f/"+token)
		return len(page)
	})
	report("the public fill page, a quiz", ds, 40*time.Millisecond)
	i = 0
	ds, _ = timeIt(20, func() int {
		i++
		if st, _, page := anon.formPost(t, token, quizAnswer(i), nil); st != 303 {
			t.Fatalf("a quiz answer: %d %s", st, page)
		}
		return 0
	})
	report("a public answer sent, a quiz", ds, 80*time.Millisecond)
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "signed_in", "quiz": true}), 200)
	for i < 1000 {
		i++
		if st, _, page := oc.formPost(t, token, quizAnswer(i), nil); st != 303 {
			t.Fatalf("quiz answer %d: %d %s", i, st, page)
		}
	}
	ds, _ = timeIt(30, func() int { return rawGet(t, oc, base+"/summary") })
	report("the summary of 1,000 answers, a quiz", ds, 150*time.Millisecond)
}
