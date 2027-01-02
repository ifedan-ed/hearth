package pdf

import (
	"testing"

	"hearth/internal/copilot/tool"
	"hearth/internal/pdfops"
)

// TestListValueAgain: a list box's value, checked for the card, is
// checked again as it was written back when the person confirms, and
// passes; a choice the field does not have is refused each time.
func TestListValueAgain(t *testing.T) {
	f := pdfops.PDFFormField{Name: "days", Type: "list", Options: []string{"Monday", "Tuesday"}}
	v, err := fieldValue(f, []any{"Monday", "Tuesday"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := fieldValue(f, v)
	if err != nil {
		t.Fatalf("the confirmed value refused: %v", err)
	}
	if got, _ := again.([]string); len(got) != 2 || got[0] != "Monday" || got[1] != "Tuesday" {
		t.Fatalf("value %v", again)
	}
	if _, err := fieldValue(f, []string{"Sunday"}); err == nil {
		t.Fatal("a day the field does not have was taken")
	} else if _, ok := tool.Refusal(err); !ok {
		t.Fatal(err)
	}
}
