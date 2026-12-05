package forms

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"hearth/internal/fault"
)

// TestLogicCases: which questions and sections are asked, given the
// answers, for every case of testdata/logic.json (fill.js follows the
// same cases in the browser: web/e2e/forms.spec.ts).
func TestLogicCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/logic.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Body  Body `json:"body"`
		Cases []struct {
			Name    string   `json:"name"`
			Answers Answers  `json:"answers"`
			Shown   []string `json:"shown"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if err := file.Body.Check(); err != nil {
		t.Fatalf("the cases' form does not check: %v", err)
	}
	for _, c := range file.Cases {
		got := []string{}
		for id, on := range file.Body.Shown(c.Answers) {
			if on {
				got = append(got, id)
			}
		}
		sort.Strings(got)
		want := slices.Clone(c.Shown)
		sort.Strings(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: shown %v, want %v", c.Name, got, want)
		}
	}
}

func num(f float64) *float64 { return &f }

// TestBodyCheck: a body is checked whole, and keeps of each question only
// what its kind uses.
func TestBodyCheck(t *testing.T) {
	q := func(qs ...Question) Body { return Body{Sections: []Section{{ID: "s1", Questions: qs}}} }
	refused := []struct {
		name string
		body Body
		code string
	}{
		{"no section", Body{}, "form_sections"},
		{"two questions with one id", q(Question{ID: "a", Kind: KindShort, Title: "A"}, Question{ID: "a", Kind: KindShort, Title: "B"}), "form_ids"},
		{"an id of capitals", q(Question{ID: "A", Kind: KindShort, Title: "A"}), "form_ids"},
		{"no title", q(Question{ID: "a", Kind: KindShort, Title: "  "}), "form_title"},
		{"unknown kind", q(Question{ID: "a", Kind: "slider", Title: "A"}), "form_kind"},
		{"a choice with no choices", q(Question{ID: "a", Kind: KindSingle, Title: "A"}), "form_choices"},
		{"the same choice twice", q(Question{ID: "a", Kind: KindSingle, Title: "A", Choices: []string{"x", "X"}}), "form_choices"},
		{"a scale from 2", q(Question{ID: "a", Kind: KindScale, Title: "A", Min: num(2), Max: num(5)}), "form_scale"},
		{"a scale to 11", q(Question{ID: "a", Kind: KindScale, Title: "A", Min: num(1), Max: num(11)}), "form_scale"},
		{"a grid without rows", q(Question{ID: "a", Kind: KindGrid, Title: "A", Choices: []string{"x"}}), "form_rows"},
		{"a file of 60 MB", q(Question{ID: "a", Kind: KindFile, Title: "A", MaxMB: 60}), "form_size"},
		{"a file type with a slash", q(Question{ID: "a", Kind: KindFile, Title: "A", Types: []string{"a/b"}}), "form_types"},
		{"least above most", q(Question{ID: "a", Kind: KindNumber, Title: "A", Min: num(5), Max: num(1)}), "form_range"},
		{"a pattern only Go reads", q(Question{ID: "a", Kind: KindShort, Title: "A", Pattern: `(?i)abc`}), "form_pattern"},
		{"a pattern that does not compile", q(Question{ID: "a", Kind: KindShort, Title: "A", Pattern: `a(`}), "form_pattern"},
		{"a rule on a later question", q(
			Question{ID: "a", Kind: KindShort, Title: "A", ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "b", Op: "answered"}}}},
			Question{ID: "b", Kind: KindShort, Title: "B"}), "form_rule"},
		{"a rule on itself", q(Question{ID: "a", Kind: KindShort, Title: "A", ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "a", Op: "answered"}}}}), "form_rule"},
		{"a test that does not fit", q(Question{ID: "a", Kind: KindFile, Title: "A"},
			Question{ID: "b", Kind: KindShort, Title: "B", ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "a", Op: "is", Value: "x"}}}}), "form_rule"},
		{"a choice the question has not", q(Question{ID: "a", Kind: KindSingle, Title: "A", Choices: []string{"Yes"}},
			Question{ID: "b", Kind: KindShort, Title: "B", ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "a", Op: "is", Value: "No"}}}}), "form_rule"},
		{"a rule on the first section", Body{Sections: []Section{{ID: "s1", ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "a", Op: "answered"}}}}}}, "form_rule"},
	}
	for _, c := range refused {
		err := c.body.Check()
		f, ok := fault.As(err)
		if !ok || f.Code != c.code {
			t.Errorf("%s: %v, want %s", c.name, err, c.code)
		}
	}
	// What a kind does not use is dropped; a scale's ends are filled in;
	// file types lose their dots and case.
	b := q(
		Question{ID: "a", Kind: KindShort, Title: " Name ", Choices: []string{"x"}, Rows: []string{"r"}, Pattern: `[A-Z][a-z]+`, Message: "A capital first"},
		Question{ID: "b", Kind: KindScale, Title: "How much", Choices: []string{"x"}},
		Question{ID: "c", Kind: KindFile, Title: "CV", Types: []string{".PDF", "docx", "pdf"}},
		Question{ID: "d", Kind: KindLong, Title: "Notes", Pattern: "x"},
	)
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	a, sc, f, l := b.Sections[0].Questions[0], b.Sections[0].Questions[1], b.Sections[0].Questions[2], b.Sections[0].Questions[3]
	if a.Title != "Name" || a.Choices != nil || a.Rows != nil || a.Pattern == "" || a.Message != "A capital first" {
		t.Errorf("short kept %+v", a)
	}
	if sc.Choices != nil || *sc.Min != 1 || *sc.Max != 5 {
		t.Errorf("scale kept %+v", sc)
	}
	if !slices.Equal(f.Types, []string{"pdf", "docx"}) || f.MaxMB != defaultFileMB {
		t.Errorf("file kept %+v", f)
	}
	if l.Pattern != "" {
		t.Errorf("a paragraph keeps no pattern: %+v", l)
	}
}

// TestCheckAnswers: answers are checked against the questions asked only,
// with the messages the fill page shows.
func TestCheckAnswers(t *testing.T) {
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "name", Kind: KindShort, Title: "Name", Required: true, Pattern: `[A-Z].*`, Message: "Start with a capital"},
		{ID: "age", Kind: KindNumber, Title: "Age", Min: num(18), Max: num(120)},
		{ID: "mail", Kind: KindEmail, Title: "Mail"},
		{ID: "when", Kind: KindTime, Title: "When"},
		{ID: "pick", Kind: KindMultiple, Title: "Pick", Choices: []string{"A", "B", "C"}, Min: num(2)},
		{ID: "rate", Kind: KindScale, Title: "Rate", Min: num(0), Max: num(10)},
		{ID: "grid", Kind: KindGrid, Title: "Grid", Required: true, Rows: []string{"Food", "Rooms"}, Choices: []string{"Good", "Bad"}},
		{ID: "cv", Kind: KindFile, Title: "CV", Types: []string{"pdf"}, MaxMB: 1, Required: true},
		{ID: "more", Kind: KindShort, Title: "More", Required: true, ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "age", Op: "gt", Value: "60"}}}},
	}}}}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	ans := Answers{
		"name": {Text: "ada"}, "age": {Num: num(17)}, "mail": {Text: "not an address"}, "when": {Text: "25:00"},
		"pick": {List: []string{"A", "Z"}}, "rate": {Num: num(7.5)}, "grid": {Rows: map[string][]string{"Food": {"Good"}}},
	}
	ups := map[string]Upload{"cv": {Name: "cv.docx", Size: 10}}
	_, probs := b.CheckAnswers(ans, ups, nil)
	want := Problems{"name": "Start with a capital", "age": "Enter 18 or more.", "mail": msgEmail, "when": msgTime, "pick": msgChoice,
		"rate": msgWhole, "grid": msgEveryRow, "cv": msgFileType}
	for id, msg := range want {
		if probs[id] != msg {
			t.Errorf("%s: %q, want %q", id, probs[id], msg)
		}
	}
	if _, ok := probs["more"]; ok {
		t.Error("a required question that is not asked was checked")
	}
	// Right answers: nothing to say; an old person is asked for more.
	ans = Answers{"name": {Text: "Ada"}, "age": {Num: num(70)}, "mail": {Text: "ada@example.com"}, "when": {Text: "09:30"},
		"pick": {List: []string{"A", "C"}}, "rate": {Num: num(0)}, "grid": {Rows: map[string][]string{"Food": {"Good"}, "Rooms": {"Bad"}}}}
	shown, probs := b.CheckAnswers(ans, map[string]Upload{"cv": {Name: "CV.PDF", Size: 1 << 20}}, nil)
	if len(probs) != 1 || probs["more"] != msgRequired || !shown["more"] {
		t.Errorf("problems %v", probs)
	}
	// A file over its size; a file kept from the answer being changed
	// stands for one.
	_, probs = b.CheckAnswers(ans, map[string]Upload{"cv": {Name: "cv.pdf", Size: 1<<20 + 1}}, nil)
	if probs["cv"] != msgFileSize {
		t.Errorf("size: %v", probs)
	}
	_, probs = b.CheckAnswers(ans, nil, map[string]bool{"cv": true})
	if _, ok := probs["cv"]; ok {
		t.Errorf("a kept file: %v", probs)
	}
}

// TestRow: answers become the row's values under the columns' keys; what
// is not asked is cleared, a grid is one value per row, a file is its
// address, and a question without its column is left out (the rest of
// the answer is kept).
func TestRow(t *testing.T) {
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "a", Kind: KindSingle, Title: "A", Choices: []string{"Yes", "No"}, Columns: []int64{1}},
		{ID: "b", Kind: KindShort, Title: "B", Columns: []int64{2}, ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "a", Op: "is", Value: "Yes"}}}},
		{ID: "c", Kind: KindGrid, Title: "C", Rows: []string{"X", "Y"}, Choices: []string{"1", "2"}, Multiple: true, Columns: []int64{3, 4}},
		{ID: "d", Kind: KindFile, Title: "D", Columns: []int64{5}},
		{ID: "e", Kind: KindNumber, Title: "E", Columns: []int64{6}},
	}}}}
	keys := map[int64]string{1: "a", 2: "b", 3: "c_x", 4: "c_y", 5: "d", 6: "e"}
	ans := Answers{"a": {Text: "No"}, "b": {Text: "stale"}, "c": {Rows: map[string][]string{"X": {"1", "2"}}}, "e": {Num: num(4)}}
	row := b.row(ans, b.Shown(ans), keys, map[string]string{"d": "https://h.example/files/id/9"}, "Ada")
	got, _ := json.Marshal(row)
	if want := `{"a":"No","b":null,"c_x":["1","2"],"c_y":null,"d":"https://h.example/files/id/9","e":4,"title":"Ada"}`; string(got) != want {
		t.Errorf("row %s, want %s", got, want)
	}
	delete(keys, 6)
	if row := b.row(ans, b.Shown(ans), keys, nil, ""); row["e"] != nil || row["a"] != "No" {
		t.Errorf("a column gone: %v", row)
	}
}

// TestFileName: a browser's file name is made safe for Files.
func TestFileName(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\ada\cv.pdf`: "cv.pdf", "../../etc/passwd": "passwd", "": "Upload", "..": "Upload", "a\x00b.txt": "ab.txt",
		strings.Repeat("x", 300): strings.Repeat("x", 200),
	} {
		if got := fileName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestCheckAnswersEdges: a choice sent twice counts once towards "at
// least"; a file already sent with the answer being changed counts as
// answered for the rules too, as on the page (on the code before, both
// went the other way).
func TestCheckAnswersEdges(t *testing.T) {
	b := Body{Sections: []Section{{ID: "s1", Questions: []Question{
		{ID: "pick", Kind: KindMultiple, Title: "Pick", Choices: []string{"A", "B"}, Min: num(2)},
		{ID: "cv", Kind: KindFile, Title: "CV"},
		{ID: "why", Kind: KindShort, Title: "Why", Required: true, ShowIf: &Rule{Match: "all", Conditions: []Condition{{Question: "cv", Op: "answered"}}}},
	}}}}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
	shown, probs := b.CheckAnswers(Answers{"pick": {List: []string{"A", "A"}}}, nil, map[string]bool{"cv": true})
	if probs["pick"] != "Choose at least 2." {
		t.Errorf("a choice twice: %v", probs)
	}
	if !shown["why"] || probs["why"] != msgRequired {
		t.Errorf("a kept file and its rule: shown %v, problems %v", shown, probs)
	}
}
