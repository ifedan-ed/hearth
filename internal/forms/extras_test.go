package forms

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"hearth/internal/fault"
)

// TestOtherAndRankingCheck: Other is a switch of single and multiple
// choice questions only (a choice named Other clashes with it); a
// ranking has 2 to 20 items; each writes the columns it needs.
func TestOtherAndRankingCheck(t *testing.T) {
	q := func(qs ...Question) Body { return Body{Sections: []Section{{ID: "s1", Questions: qs}}} }
	for name, c := range map[string]struct {
		body Body
		code string
	}{
		"Other beside a choice named Other": {q(Question{ID: "a", Kind: KindSingle, Title: "A", Choices: []string{"x", "other"}, Other: true}), "form_choices"},
		"a ranking of one":                  {q(Question{ID: "a", Kind: KindRanking, Title: "A", Choices: []string{"x"}}), "form_choices"},
		"a ranking of 21": {q(Question{ID: "a", Kind: KindRanking, Title: "A", Choices: func() []string {
			var out []string
			for i := range 21 {
				out = append(out, "Item "+fmtNum(float64(i)))
			}
			return out
		}()}), "form_choices"},
	} {
		f, ok := fault.As(c.body.Check())
		if !ok || f.Code != c.code {
			t.Errorf("%s: %v, want %s", name, f, c.code)
		}
	}
	b := q(Question{ID: "a", Kind: KindSingle, Title: "Where", Choices: []string{"Home", "Office"}, Other: true},
		Question{ID: "b", Kind: KindDropdown, Title: "Size", Choices: []string{"S"}, Other: true},
		Question{ID: "c", Kind: KindRanking, Title: "Order", Choices: []string{"A", "B", "C"}},
		Question{ID: "d", Kind: KindShort, Title: "Rule", ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "a", Op: "is", Value: OtherChoice}}}})
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	qs := b.Questions()
	if !qs[0].Other || qs[1].Other {
		t.Errorf("Other is kept on one choice only, never a dropdown: %v %v", qs[0].Other, qs[1].Other)
	}
	specs := b.specs()
	var got []string
	for _, s := range specs {
		got = append(got, s.Title+":"+s.Kind+":"+strings.Join(s.Settings.Choices, ","))
	}
	if want := []string{"Where:choice:Home,Office,Other", "Where (Other):text:", "Size:choice:S", "Order:multichoice:A,B,C", "Rule:text:"}; !slices.Equal(got, want) {
		t.Errorf("columns %v, want %v", got, want)
	}
}

// TestOtherAndRankingAnswers: Other needs its words, a ranking every item
// once; the row keeps Other's words in their column only while Other is
// chosen, and a ranking in its order.
func TestOtherAndRankingAnswers(t *testing.T) {
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "a", Kind: KindSingle, Title: "Where", Choices: []string{"Home", "Office"}, Other: true, Columns: []int64{1, 2}},
		{ID: "m", Kind: KindMultiple, Title: "Pets", Choices: []string{"Cat", "Dog"}, Other: true, Columns: []int64{3, 4}},
		{ID: "r", Kind: KindRanking, Title: "Order", Choices: []string{"A", "B", "C"}, Required: true, Columns: []int64{5}},
	}}}}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	_, probs := b.CheckAnswers(Answers{"a": {Text: OtherChoice}, "m": {List: []string{"Cat", OtherChoice}, Other: "  "},
		"r": {List: []string{"A", "B"}}}, nil, nil)
	if probs["a"] != msgOther || probs["m"] != msgOther || probs["r"] != msgRank {
		t.Errorf("problems %v", probs)
	}
	_, probs = b.CheckAnswers(Answers{"a": {Text: OtherChoice, Other: strings.Repeat("x", 501)}, "r": {List: []string{"A", "B", "D"}}}, nil, nil)
	if probs["a"] != "Use at most 500 characters." || probs["r"] != msgRank {
		t.Errorf("long words, a stranger item: %v", probs)
	}
	ans := Answers{"a": {Text: OtherChoice, Other: " Garden "}, "m": {List: []string{"Dog"}, Other: "Fish"}, "r": {List: []string{"C", "A", "B"}}}
	shown, probs := b.CheckAnswers(ans, nil, nil)
	if len(probs) != 0 {
		t.Fatalf("right answers: %v", probs)
	}
	row := b.row(ans, shown, map[int64]string{1: "a", 2: "a_other", 3: "m", 4: "m_other", 5: "r"}, nil, "")
	got, _ := json.Marshal(row)
	if want := `{"a":"Other","a_other":"Garden","m":["Dog"],"m_other":null,"r":["C","A","B"]}`; string(got) != want {
		t.Errorf("row %s, want %s", got, want)
	}
	// Read back, the words come with Other.
	back, _ := b.fromRow(map[string]any{"a": "Other", "a_other": "Garden", "r": []any{"C", "A", "B"}}, map[int64]string{1: "a", 2: "a_other", 5: "r"})
	if back["a"].Other != "Garden" || !slices.Equal(back["r"].List, []string{"C", "A", "B"}) {
		t.Errorf("read back %+v", back)
	}
}

// TestReadSentRanking: a ranking's places as the page sends them (with
// or without its script) become the items in order; places not each of
// 1 to n once leave it short; no place is no answer; Other's words come
// with their question.
func TestReadSentRanking(t *testing.T) {
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "a", Kind: KindSingle, Title: "Where", Choices: []string{"Home"}, Other: true},
		{ID: "r", Kind: KindRanking, Title: "Order", Choices: []string{"A", "B", "C"}},
	}}}}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	send := func(v url.Values) Answers {
		r := httptest.NewRequest("POST", "/p/f/x", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		ans, _, _, err := readSent(r, b)
		if err != nil {
			t.Fatal(err)
		}
		return ans
	}
	got := send(url.Values{"q.r.0": {"2"}, "q.r.1": {"3"}, "q.r.2": {"1"}, "q.a": {"Other"}, "q.a.other": {"Garden"}})
	if !slices.Equal(got["r"].List, []string{"C", "A", "B"}) || got["a"].Text != OtherChoice || got["a"].Other != "Garden" {
		t.Errorf("sent %+v", got)
	}
	if got := send(url.Values{"q.r.0": {"1"}, "q.r.1": {"1"}, "q.r.2": {"3"}}); len(got["r"].List) != 2 {
		t.Errorf("a place twice: %+v", got["r"])
	}
	if got := send(url.Values{"q.r.0": {""}, "q.r.1": {""}, "q.r.2": {""}}); !got["r"].Empty() {
		t.Errorf("no place: %+v", got["r"])
	}
}

// TestQuizKeyAndScore: an answer key fits its kind (right choices among
// the question's, one number); a keyed question is worth a point unless
// it says more; a score counts the keyed questions the rules asked.
func TestQuizKeyAndScore(t *testing.T) {
	q := func(qs ...Question) Body { return Body{Sections: []Section{{ID: "s1", Questions: qs}}} }
	for name, body := range map[string]Body{
		"a right choice it has not": q(Question{ID: "a", Kind: KindSingle, Title: "A", Choices: []string{"x"}, Correct: []string{"y"}}),
		"two right numbers":         q(Question{ID: "a", Kind: KindNumber, Title: "A", Correct: []string{"1", "2"}}),
		"a right word for a number": q(Question{ID: "a", Kind: KindNumber, Title: "A", Correct: []string{"one"}}),
	} {
		if f, ok := fault.As(body.Check()); !ok || f.Code != "form_key" {
			t.Errorf("%s: %v", name, f)
		}
	}
	b := q(
		Question{ID: "cap", Kind: KindSingle, Title: "Capital of Ghana", Choices: []string{"Accra", "Kumasi"}, Correct: []string{"Accra"}, Points: 2},
		Question{ID: "pr", Kind: KindMultiple, Title: "Primes", Choices: []string{"2", "4", "5"}, Correct: []string{"2", "5"}},
		Question{ID: "word", Kind: KindShort, Title: "Opposite of hot", Correct: []string{"cold", "Cool"}},
		Question{ID: "sum", Kind: KindNumber, Title: "2 + 2", Correct: []string{"4"}, ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "cap", Op: "is", Value: "Accra"}}}},
		Question{ID: "mood", Kind: KindScale, Title: "Mood", Correct: []string{"3"}},
	)
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	qs := b.Questions()
	if qs[1].Points != 1 || qs[4].Correct != nil || !b.HasKey() {
		t.Errorf("points %d, a scale's key %v", qs[1].Points, qs[4].Correct)
	}
	sc := b.Score(Answers{"cap": {Text: "Accra"}, "pr": {List: []string{"5", "2"}}, "word": {Text: "  COLD "}, "sum": {Text: "5", Num: num(5)}})
	if sc.Got != 4 || sc.Of != 5 || !sc.Right["word"] || sc.Right["sum"] {
		t.Errorf("score %+v", sc)
	}
	// Kumasi: the sum is not asked, so neither counted nor lost.
	sc = b.Score(Answers{"cap": {Text: "Kumasi"}, "pr": {List: []string{"2"}}})
	if sc.Got != 0 || sc.Of != 4 {
		t.Errorf("score %+v", sc)
	}
}

// TestNumbersWithAComma: a number is read with a comma as with a point, in
// an answer, an answer key and a rule; one that may set thousands apart is
// not read.
func TestNumbersWithAComma(t *testing.T) {
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "n", Kind: KindNumber, Title: "Weight", Correct: []string{"3,5"}},
		{ID: "why", Kind: KindShort, Title: "Why", ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "n", Op: "gt", Value: "3,25"}}}},
	}}}}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]*float64{"3,5": num(3.5), " 3.5 ": num(3.5), "0,125": num(0.125), "-2,5": num(-2.5), "1,500": nil, "1,2,3": nil, "x": nil} {
		r := httptest.NewRequest("POST", "/p/f/x", strings.NewReader(url.Values{"q.n": {text}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		ans, _, _, err := readSent(r, b)
		if err != nil {
			t.Fatal(err)
		}
		got := ans["n"].Num
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%q is read as %v", text, got)
		}
		if text == "3,5" && (b.Score(ans).Got != 1 || !b.Shown(ans)["why"]) {
			t.Errorf("%q: the key or the rule does not hold", text)
		}
	}
}

// TestScoreAfterAFile: a keyed question asked once a file was sent counts
// in the score read back from the answer's row.
func TestScoreAfterAFile(t *testing.T) {
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "f", Kind: KindFile, Title: "Paper", MaxMB: 1, Columns: []int64{1}},
		{ID: "a", Kind: KindShort, Title: "Topic", Correct: []string{"Malaria"}, Columns: []int64{2},
			ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "f", Op: "answered"}}}},
	}}}}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	sc := b.Score(withFiles(b.fromRow(map[string]any{"f": "/files/id/9", "a": "malaria"}, map[int64]string{1: "f", 2: "a"})))
	if sc.Got != 1 || sc.Of != 1 {
		t.Errorf("score %+v", sc)
	}
}

// A form changed while somebody fills it in: each answer stays with the
// row or item it was given to, and one no longer there is left out.
func TestReadSentAfterChange(t *testing.T) {
	grid := &Question{ID: "g", Kind: KindGrid, Title: "Day", Rows: []string{"Ada", "Ben", "Cle"}, Columns: []int64{11, 12, 13}, Choices: []string{"Mon", "Tue", "Wed"}}
	rank := &Question{ID: "r", Kind: KindRanking, Title: "Order", Choices: []string{"Apple", "Pear", "Plum"}}
	sent := url.Values{"q.g.as": {drawnAs(grid)}, "q.g.0": {"Mon"}, "q.g.1": {"Tue"}, "q.g.2": {"Wed"},
		"q.r.as": {drawnAs(rank)}, "q.r.0": {"3"}, "q.r.1": {"1"}, "q.r.2": {"2"}}
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "g", Kind: KindGrid, Title: "Day", Rows: []string{"Cleo", "Ada", "Dan"}, Columns: []int64{13, 11, 14}, Choices: grid.Choices},
		{ID: "r", Kind: KindRanking, Title: "Order", Choices: []string{"Pear", "Plum", "Fig"}},
	}}}}
	for range 20 { // the fields of a sent form come in any order
		r := httptest.NewRequest("POST", "/p/f/x", strings.NewReader(sent.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		ans, _, _, err := readSent(r, b)
		if err != nil {
			t.Fatal(err)
		}
		got := ans["g"].Rows
		if len(got) != 2 || !slices.Equal(got["Cleo"], []string{"Wed"}) || !slices.Equal(got["Ada"], []string{"Mon"}) {
			t.Fatalf("rows: %v", got)
		}
		if !slices.Equal(ans["r"].List, []string{"Pear", "Plum"}) {
			t.Fatalf("items: %v", ans["r"].List)
		}
		// Asked again with the order given, the new item last.
		var asked []string
		for i, it := range rankItems(&b.Sections[0].Questions[1], ans["r"].List) {
			if it.Place != i+1 {
				t.Fatalf("%s has place %d", it.Label, it.Place)
			}
			asked = append(asked, it.Label)
		}
		if !slices.Equal(asked, []string{"Pear", "Plum", "Fig"}) {
			t.Fatalf("asked again: %v", asked)
		}
	}
}
