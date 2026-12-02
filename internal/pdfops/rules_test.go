package pdfops

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// ruleCases are the checks shared with the browser's filler
// (web/src/screens/pdf/rules.cases.json, read by rules.test.ts too).
func ruleCases(t *testing.T) []struct {
	Rules   PDFFieldRules `json:"rules"`
	Value   string        `json:"value"`
	Message string        `json:"message"`
} {
	t.Helper()
	b, err := os.ReadFile("../../web/src/screens/pdf/rules.cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []struct {
			Rules   PDFFieldRules `json:"rules"`
			Value   string        `json:"value"`
			Message string        `json:"message"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Cases
}

// TestRulesCheck holds Check to the shared cases: the same message the
// browser shows and the script in the PDF shows.
func TestRulesCheck(t *testing.T) {
	for _, c := range ruleCases(t) {
		if got := c.Rules.Check(c.Value); got != c.Message {
			t.Errorf("%+v %q: %q, want %q", c.Rules, c.Value, got, c.Message)
		}
	}
}

// TestRulesReadBack writes each case's rules as the engine would list
// them (the AF format and range, MaxLen, the flag, Hearth's script) and
// reads them back unchanged.
func TestRulesReadBack(t *testing.T) {
	for _, c := range ruleCases(t) {
		if c.Rules.Custom {
			continue
		}
		r, err := c.Rules.normal()
		if err != nil {
			t.Fatalf("%+v: %v", c.Rules, err)
		}
		r.Required = true
		got := ruleOf(listed(t, r))
		want := r
		if r.Kind == "number" || r.Kind == "date" {
			want.MaxChars = 0
		}
		if got == nil || !sameRules(*got, want) {
			t.Errorf("%+v read back as %+v", want, got)
		}
	}
}

// listed is field f as form_fields lists it once rulesSteps has written r.
func listed(t *testing.T, r PDFFieldRules) listedField {
	t.Helper()
	f := listedField{Type: "text", Required: r.Required, MaxLen: r.MaxChars}
	for _, args := range rulesSteps("F", r, false) {
		if js, ok := args["script"].(string); ok {
			f.Scripts = map[string]string{"validate": js}
		}
		if ml, ok := args["max_length"].(int); ok {
			f.MaxLen = ml
		}
		switch fm := args["format"].(type) {
		case map[string]any:
			b, _ := json.Marshal(fm)
			if err := json.Unmarshal(b, &f.Format); err != nil {
				t.Fatal(err)
			}
			if p, ok := fm["pattern"].(string); ok {
				f.Format.Pattern = p
			}
		}
		if v, ok := args["validate"].(map[string]any); ok {
			b, _ := json.Marshal(v)
			if err := json.Unmarshal(b, &f.Validate); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

// sameRules compares rules by their JSON (the pointers of Min and Max).
func sameRules(a, b PDFFieldRules) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// TestRulesScript checks the validate script's shape: none where the AF
// calls say all, one headed by its rules otherwise, a "*/" in a pattern
// kept inside the comment, a script edited by someone else read as
// Custom and never rewritten.
func TestRulesScript(t *testing.T) {
	for _, r := range []PDFFieldRules{{Kind: "text"}, {Kind: "number", Min: ptr(1.0)}, {Kind: "date", DateFormat: "dd/mm/yyyy"}} {
		if js := r.Script(); js != "" {
			t.Errorf("%+v has a script: %s", r, js)
		}
	}
	r, err := PDFFieldRules{Kind: "pattern", Pattern: `a*/b`, Hint: "a, then /b"}.normal()
	if err != nil {
		t.Fatal(err)
	}
	js := r.Script()
	head, _, _ := strings.Cut(js, "\n")
	if strings.Count(head, "*/") != 1 || !strings.HasSuffix(head, " */") {
		t.Fatalf("the heading ends early: %s", head)
	}
	if got := ruleOf(listedField{Type: "text", Scripts: map[string]string{"validate": js}}); got == nil || got.Pattern != `a*/b` || got.Custom {
		t.Fatalf("read back: %+v", got)
	}
	edited := strings.Replace(js, "app.alert(why);", "", 1)
	if got := ruleOf(listedField{Type: "text", Scripts: map[string]string{"validate": edited}}); got == nil || !got.Custom {
		t.Fatalf("an edited script is not Hearth's: %+v", got)
	}
	// Formats Hearth does not offer, a calculation, own keystrokes: Custom.
	for _, f := range []listedField{
		{Type: "text", Format: &struct {
			Type     string `json:"type"`
			Decimals int    `json:"decimals"`
			Currency string `json:"currency"`
			Pattern  string `json:"pattern"`
		}{Type: "number", Currency: "$"}},
		{Type: "text", Calculate: json.RawMessage(`{"op":"sum","fields":["a"]}`)},
		{Type: "text", Scripts: map[string]string{"keystroke": "event.rc = true;"}},
		{Type: "text", Scripts: map[string]string{"validate": "event.rc = event.value != 'x';"}},
	} {
		if got := ruleOf(f); got == nil || !got.Custom {
			t.Errorf("%+v: %+v", f, got)
		}
	}
	if ruleOf(listedField{Type: "checkbox"}) != nil {
		t.Error("a check box has no rules")
	}
}

// TestRulesRefused: rules that cannot be written are refused before the
// engine is asked.
func TestRulesRefused(t *testing.T) {
	for _, r := range []PDFFieldRules{
		{Kind: "number", Min: ptr(5.0), Max: ptr(1.0)},
		{Kind: "number", Decimals: 7},
		{Kind: "date", DateFormat: "d mmmm yyyy"},
		{Kind: "date", Earliest: "2026-02-30"},
		{Kind: "date", Earliest: "2027-01-01", Latest: "2026-01-01"},
		{Kind: "pattern"},
		{Kind: "pattern", Pattern: `(?i)abc`},
		{Kind: "pattern", Pattern: `(?<y>\d+)`},
		{Kind: "pattern", Pattern: `\p{L}+`},
		{Kind: "pattern", Pattern: `(a)\1`},
		{Kind: "pattern", Pattern: `a(?=b)`},
		{Kind: "pattern", Pattern: `[[:alpha:]]+`},
		{Kind: "pattern", Pattern: strings.Repeat("a", 301)},
		{Kind: "text", MaxChars: -1},
		{Kind: "text", MaxWords: 10001},
		{Kind: "phone"},
	} {
		if _, err := r.normal(); err == nil {
			t.Errorf("%+v was not refused", r)
		}
	}
	if _, err := fieldRulesSteps(0, PDFOp{Op: "field_rules", Rules: &PDFFieldRules{}}); err == nil {
		t.Error("rules without a field")
	}
}

// TestRulesSteps: the script before the properties (a range set after
// replaces it only for numbers), and Custom writing only MaxLen and the
// flag.
func TestRulesSteps(t *testing.T) {
	steps, err := fieldRulesSteps(0, PDFOp{Op: "field_rules", Field: "Age", Rules: &PDFFieldRules{Kind: "number", Min: ptr(18.0), Required: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || steps[0].Tool != "form_set_script" || steps[0].Args["script"] != nil || steps[1].Tool != "form_set_props" || steps[1].Args["validate"] == nil {
		t.Fatalf("%+v", steps)
	}
	steps, err = fieldRulesSteps(0, PDFOp{Op: "field_rules", Field: "Mail", Rules: &PDFFieldRules{Kind: "email", Custom: true, MaxChars: 40, Required: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Tool != "form_set_props" || steps[0].Args["format"] != nil || steps[0].Args["max_length"] != 40 {
		t.Fatalf("custom: %+v", steps)
	}
}

func ptr[T any](v T) *T { return &v }

// TestRulesWords: the rules in words for the Copilot's reading of a form.
func TestRulesWords(t *testing.T) {
	for _, c := range []struct {
		r    *PDFFieldRules
		want string
	}{
		{nil, ""},
		{&PDFFieldRules{Kind: "text"}, ""},
		{&PDFFieldRules{Kind: "number", Min: ptr(18.0), Max: ptr(99.0)}, "a whole number from 18 to 99"},
		{&PDFFieldRules{Kind: "number", Decimals: 2, Min: ptr(0.0)}, "a number of at least 0"},
		{&PDFFieldRules{Kind: "date", DateFormat: "dd/mm/yyyy", Earliest: "2026-01-01"}, "a date as dd/mm/yyyy on or after 01/01/2026"},
		{&PDFFieldRules{Kind: "email", MaxChars: 80}, "an email address, at most 80 characters"},
		{&PDFFieldRules{Kind: "text", MaxWords: 50}, "at most 50 words"},
		{&PDFFieldRules{Kind: "pattern", Pattern: "[0-9]{6}", Hint: "Six digits."}, `text matching "[0-9]{6}" (Six digits)`},
	} {
		if got := c.r.Words(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}
