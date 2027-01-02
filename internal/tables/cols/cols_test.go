package cols

import (
	"strings"
	"testing"
)

// Formulas, value checks and keys: no database.

func TestFormulas(t *testing.T) {
	cols := []Column{
		{Key: "price", Title: "Price", Kind: "number"},
		{Key: "qty", Title: "Quantity", Kind: "number"},
		{Key: "first", Title: "First name", Kind: "text"},
		{Key: "due", Title: "Due", Kind: "date"},
		{Key: "done", Title: "Done", Kind: "boolean"},
		{Key: "tags", Title: "Tags", Kind: "multichoice"},
		{Key: "odd", Title: "Odd", Kind: "text"},
		{Key: "huge", Title: "Huge", Kind: "text"},
	}
	data := map[string]any{"price": 2.5, "qty": float64(4), "first": "Ada", "due": "2000-01-01", "done": true, "tags": []any{"a", "b"},
		"odd": "nan", "huge": "1e999"}
	cases := []struct {
		formula, kind string
		want          any
	}{
		{"[Price] * [Quantity]", "number", 10.0},
		{"=[price]*[qty]+1", "number", 11.0},
		{"-[Price] + 3 * (2 - 1)", "number", 0.5},
		{`[First name] & " " & "Lovelace"`, "text", "Ada Lovelace"},
		{`IF([Due] < TODAY(), "Late", "On time")`, "text", "Late"},
		{`IF([Done], "Yes!", "No")`, "text", "Yes!"},
		{"ROUND([Price] / 3, 2)", "number", 0.83},
		{"[Price] / 0", "number", nil},
		{`LEN(UPPER([First name])) = 3`, "boolean", true},
		{`AND([Done], NOT(ISBLANK([Missing])))`, "boolean", false},
		{`MAX(1, [Quantity], 3) - MIN(5, 2)`, "number", 2.0},
		{`CONCAT([Tags], "!")`, "text", "a, b!"},
		{`"say ""hi"""`, "text", `say "hi"`},
		{`[Quantity] >= 4`, "boolean", true},
		{`[First name] <> "ada"`, "boolean", false},
		// What JSON cannot hold is never a value.
		{"[Odd] * 5", "number", nil},
		// Arithmetic with a text or a date has no answer.
		{"[Due] + 7", "date", nil},
		{"[First name] * 2", "number", nil},
		{"ABS([Due])", "number", nil},
		{"[Missing] + 7", "number", 7.0},
		{"[Odd]", "number", 0.0},
		{"[Huge] + 1", "number", nil},
		{"ROUND([Price], 999)", "number", nil},
		{"1" + strings.Repeat("0", 200) + " * 1" + strings.Repeat("0", 200), "number", nil},
	}
	for _, c := range cases {
		node, _, err := parseFormula(c.formula)
		if err != nil {
			t.Fatalf("%s: %v", c.formula, err)
		}
		col := Column{Key: "x", Kind: "calculated", Settings: ColumnSettings{ResultKind: c.kind}, formula: node}
		d := map[string]any{}
		for k, v := range data {
			d[k] = v
		}
		Calculate(append(cols, col), d, nil)
		if d["x"] != c.want {
			t.Errorf("%s = %#v, want %#v", c.formula, d["x"], c.want)
		}
	}
	for _, bad := range []string{"", "[Price", `"open`, "NOPE(1)", "IF(1)", "1 +", "(1", "1 2", strings.Repeat("(", 60) + "1" + strings.Repeat(")", 60)} {
		if _, _, err := parseFormula(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	_, refs, _ := parseFormula("[A] + [b c] * 2")
	if len(refs) != 2 || refs[1] != "b c" {
		t.Errorf("refs: %v", refs)
	}
}

// A formula's text is never longer than a note, however often it names a
// long one, and is cut between letters.
func TestFormulaTextIsBounded(t *testing.T) {
	note := strings.Repeat("é", 9999)
	for _, src := range []string{strings.TrimSuffix(strings.Repeat("[a]&", 200), "&"), "CONCAT([a]" + strings.Repeat(",[a]", 200) + ")"} {
		node, _, err := parseFormula(src)
		if err != nil {
			t.Fatal(err)
		}
		data := map[string]any{"a": note}
		Calculate([]Column{{Key: "a", Kind: "note"}, {Key: "x", Kind: "calculated", formula: node}}, data, nil)
		if data["x"] != note+"é" {
			t.Errorf("%.10s: %d letters", src, len([]rune(data["x"].(string))))
		}
	}
}

func TestCheckValue(t *testing.T) {
	two := 2
	min, max := 0.0, 10.0
	type tc struct {
		col  Column
		in   any
		want any
		ok   bool
	}
	cases := []tc{
		{Column{Kind: "text"}, "  hi ", "hi", true},
		{Column{Kind: "text"}, strings.Repeat("x", 256), nil, false},
		{Column{Kind: "text", Settings: ColumnSettings{MaxLength: 3}}, "abcd", nil, false},
		{Column{Kind: "note"}, strings.Repeat("x", 5000), strings.Repeat("x", 5000), true},
		{Column{Kind: "text"}, 5.0, nil, false},
		{Column{Kind: "text"}, "", nil, true},
		{Column{Kind: "number", Settings: ColumnSettings{Decimals: &two, Min: &min, Max: &max}}, 3.14159, 3.14, true},
		{Column{Kind: "number", Settings: ColumnSettings{Min: &min, Max: &max}}, 11.0, nil, false},
		{Column{Kind: "number"}, "42", 42.0, true},
		{Column{Kind: "number"}, "x", nil, false},
		{Column{Kind: "currency", Settings: ColumnSettings{Currency: "EUR"}}, 9.999, 10.0, true},
		{Column{Kind: "currency", Settings: ColumnSettings{Currency: "EUR"}}, 1e308, nil, false},
		{Column{Kind: "rating"}, 5.0, 5.0, true},
		{Column{Kind: "rating"}, 6.0, nil, false},
		{Column{Kind: "rating"}, 2.5, nil, false},
		{Column{Kind: "boolean"}, false, false, true},
		{Column{Kind: "boolean"}, "yes", nil, false},
		{Column{Kind: "date"}, "2026-11-24", "2026-11-24", true},
		{Column{Kind: "date"}, "24/11/2026", nil, false},
		{Column{Kind: "datetime"}, "2026-11-24T10:00:00+01:00", "2026-11-24T09:00:00Z", true},
		{Column{Kind: "datetime"}, "tomorrow", nil, false},
		{Column{Kind: "choice", Settings: ColumnSettings{Choices: []string{"Red", "Blue"}}}, "Red", "Red", true},
		{Column{Kind: "choice", Settings: ColumnSettings{Choices: []string{"Red", "Blue"}}}, "Green", nil, false},
		{Column{Kind: "multichoice", Settings: ColumnSettings{Choices: []string{"A", "B"}}}, []any{"A", "B", "A"}, []string{"A", "B"}, true},
		{Column{Kind: "multichoice", Settings: ColumnSettings{Choices: []string{"A"}}}, []any{"C"}, nil, false},
		{Column{Kind: "person"}, 7.0, int64(7), true},
		{Column{Kind: "person"}, []any{7.0}, nil, false},
		{Column{Kind: "person", Settings: ColumnSettings{Multiple: true}}, []any{7.0, 3.0, 7.0}, []int64{3, 7}, true},
		{Column{Kind: "person"}, -1.0, nil, false},
		{Column{Kind: "lookup"}, 12.0, int64(12), true},
		{Column{Kind: "url"}, "https://example.org/a", "https://example.org/a", true},
		{Column{Kind: "url"}, "javascript:alert(1)", nil, false},
		{Column{Kind: "url"}, "/files", nil, false},
		{Column{Kind: "email"}, "ada@example.org", "ada@example.org", true},
		{Column{Kind: "email"}, "Ada <ada@example.org>", nil, false},
		{Column{Kind: "phone"}, "+234 (0) 803-555", "+234 (0) 803-555", true},
		{Column{Kind: "phone"}, "call me", nil, false},
		{Column{Kind: "calculated"}, "1", nil, false},
	}
	for i, c := range cases {
		c.col.Title = c.col.Kind
		got, err := CheckValue(c.col, c.in)
		if (err == nil) != c.ok {
			t.Errorf("%d %s %v: err %v", i, c.col.Kind, c.in, err)
			continue
		}
		if c.ok && !equal(got, c.want) {
			t.Errorf("%d %s %v: got %#v, want %#v", i, c.col.Kind, c.in, got, c.want)
		}
	}
}

func equal(a, b any) bool {
	switch x := a.(type) {
	case []string:
		y, ok := b.([]string)
		return ok && strings.Join(x, ",") == strings.Join(y, ",")
	case []int64:
		y, ok := b.([]int64)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	}
	return a == b
}

func TestKeyOf(t *testing.T) {
	for in, want := range map[string]string{"Due date": "due_date", "2nd try": "c_2nd_try", "%%": "column", "Équipe Café": "equipe_cafe"} {
		if got := KeyOf(in); got != want {
			t.Errorf("KeyOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChoiceColours(t *testing.T) {
	in := ColumnSettings{Choices: []string{"Open", "Done"}, Colors: map[string]string{"Open": "green", "Done": "neon", "Gone": "red"}}
	out, err := CheckSettings("choice", in, nil, 0, nil)
	if err != nil || len(out.Colors) != 1 || out.Colors["Open"] != "green" {
		t.Fatalf("colours kept: %v %v", out.Colors, err)
	}
}
