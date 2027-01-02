package documents

import (
	"strings"
	"testing"

	"hearth/internal/copilot/tool"
)

// TestWorkbookSheets: make_workbook's sheets as the model gives them:
// numbers, text, formulas, booleans and empty cells; the bounds refused
// in words it corrects from.
func TestWorkbookSheets(t *testing.T) {
	sheets, cells, err := sheetsOf(tool.Args{"sheets": []any{map[string]any{"name": "Budget", "rows": []any{
		[]any{"Item", "Cost", "Paid"}, []any{"Rent", 1200.0, true}, []any{"Food", 350.25, nil}, []any{"Total", "=SUM(B2:B3)", false}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if cells != 12 || len(sheets) != 1 || sheets[0].Name != "Budget" {
		t.Fatalf("%d cells, %+v", cells, sheets)
	}
	if got := strings.Join(sheets[0].Rows[1], "|"); got != "Rent|1200|TRUE" {
		t.Errorf("row %q", got)
	}
	if got := strings.Join(sheets[0].Rows[2], "|"); got != "Food|350.25|" {
		t.Errorf("row %q", got)
	}
	if got := sheets[0].Rows[3][1]; got != "=SUM(B2:B3)" {
		t.Errorf("formula %q", got)
	}
	for args, want := range map[string]tool.Args{
		"1 to 10 sheets": {"sheets": []any{}},
		"has no rows":    {"sheets": []any{map[string]any{"rows": []any{}}}},
		"not map":        {"sheets": []any{map[string]any{"rows": []any{[]any{map[string]any{"x": 1}}}}}},
		"at most 5000": {"sheets": []any{map[string]any{"rows": func() []any {
			r := make([]any, 600)
			for i := range r {
				r[i] = make([]any, 10)
			}
			return r
		}()}}},
	} {
		_, _, err := sheetsOf(want)
		msg, ok := tool.Refusal(err)
		if !ok || (args != "not map" && !strings.Contains(msg, args)) {
			t.Errorf("%s: %v", args, err)
		}
	}
}

// TestWorkbookNumbers: a number's digits all reach the sheet, however
// small or precise it is.
func TestWorkbookNumbers(t *testing.T) {
	sheets, _, err := sheetsOf(tool.Args{"sheets": []any{map[string]any{"rows": []any{[]any{0.0000004, 0.0012345678, 1200.0, -2.5, 0.0}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sheets[0].Rows[0], "|"); got != "0.0000004|0.0012345678|1200|-2.5|0" {
		t.Errorf("row %q", got)
	}
}
