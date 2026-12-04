package httpapi_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"hearth/internal/extract"
	"hearth/internal/files"
)

// TestCopilotWorkbook: make_workbook saves a new .xlsx in the Copilot
// folder at once (a deliverable, no card to confirm), its numbers as
// numbers and its formula a formula; the card's view names the file.
func TestCopilotWorkbook(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	tr := al.ask(0, "make a budget 'Household budget'")
	if len(tr.of("action")) != 0 {
		t.Fatal("a workbook proposed on a card")
	}
	v := stepView(t, tr, "make_workbook")
	if v["path"] != "/Copilot/Household budget.xlsx" || !strings.Contains(v["detail"].(string), "1 sheet") {
		t.Fatalf("view %v", v)
	}
	fu := files.User{ID: alID, Username: "alice"}
	rc, _, err := e.app.Files.Read(ctx, fu, "/Copilot/Household budget.xlsx", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	sheets, err := extract.Workbook(data)
	if err != nil {
		t.Fatal(err)
	}
	var formula, rent bool
	for _, c := range sheets[0].Cells {
		formula = formula || (c.Ref == "B4" && c.Formula == "SUM(B2:B3)")
		rent = rent || (c.Ref == "B2" && c.Value == "1200")
	}
	if !formula || !rent {
		t.Fatalf("cells %+v", sheets[0].Cells)
	}
}
