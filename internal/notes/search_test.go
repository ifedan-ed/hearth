package notes

import "testing"

// Some letters are longer in lower case (Ⱥ): the line a word is in is
// still found.
func TestSnippetOfLongerLowerCase(t *testing.T) {
	if got := snippet("ȺȺȺȺ\nȾEL first\nlast word", "word"); got != "last word" {
		t.Errorf("got %q", got)
	}
}
