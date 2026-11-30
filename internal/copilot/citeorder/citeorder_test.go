package citeorder

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// The cases are shared with the web's renumbering
// (web/src/screens/copilot/citeorder.test.ts): both must read an answer
// the same way, or a saved document would disagree with the chat.
func TestRenumberCases(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/screens/copilot/citeorder.cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string
		Text  string
		Known []int
		Want  string
		Order []int
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			got, order := Renumber(c.Text, func(n int) bool { return slices.Contains(c.Known, n) })
			if got != c.Want {
				t.Errorf("text\n got %q\nwant %q", got, c.Want)
			}
			if len(order) != len(c.Order) || !slices.Equal(order, c.Order) && len(c.Order) > 0 {
				t.Errorf("order %v, want %v", order, c.Order)
			}
		})
	}
}

// Renumbering what is already renumbered changes nothing: a document
// saved from a renumbered answer reads as the chat did.
func TestRenumberIsStable(t *testing.T) {
	all := func(int) bool { return true }
	once, _ := Renumber("B [5] [2], A [2], C [9, 5].", all)
	twice, _ := Renumber(once, all)
	if once != twice || once != "B [1] [2], A [2], C [1, 3]." {
		t.Fatalf("once %q, twice %q", once, twice)
	}
}
