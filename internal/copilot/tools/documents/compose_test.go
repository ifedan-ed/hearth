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
