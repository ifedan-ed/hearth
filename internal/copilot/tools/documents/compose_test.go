package documents

import (
	"testing"

	"hearth/internal/copilot/tool"
)

// A document made from an answer numbers its sources as the chat shows
// them: in the order the text first cites them, the list following.
func TestComposeNumbersInReadingOrder(t *testing.T) {
	a := tool.Answer{
		Text: "Costs rose [4] [2]. Rent [2].",
		Sources: []tool.Cited{
			{N: 2, Title: "Rent.txt", Link: "/files/all/Rent.txt"},
			{N: 4, Title: "Costs.txt", Link: "/files/all/Costs.txt", Detail: "/Reports"},
		},
	}
	got := string(Compose(a, "https://hearth.example"))
	want := "Costs rose [1] [2]. Rent [2].\n\n## Sources\n\n" +
		"- [1] [Costs.txt](<https://hearth.example/files/all/Costs.txt>), /Reports\n" +
		"- [2] [Rent.txt](<https://hearth.example/files/all/Rent.txt>)\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// TestTitleKeepsFullStops: a name's full stops are its own; only a
// format's ending is left out of the title.
func TestTitleKeepsFullStops(t *testing.T) {
	for name, want := range map[string]string{
		"Dr. Smith referral": "Dr. Smith referral", "Version 2.1 notes": "Version 2.1 notes",
		"Report.docx": "Report", "Budget.XLSX": "Budget", "Notes v1.2.md": "Notes v1.2",
	} {
		if got := Title("", name); got != want {
			t.Errorf("%q: title %q", name, got)
		}
	}
}
