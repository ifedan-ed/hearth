package mailapp

import "testing"

// TestPickColour: unused colours in order first, then the least used.
func TestPickColour(t *testing.T) {
	cases := []struct {
		used []string
		want string
	}{
		{nil, "blue"},
		{[]string{"blue"}, "orange"},
		{[]string{"orange", "blue"}, "violet"},
		// A gap left by a removed mailbox is filled first.
		{[]string{"blue", "violet"}, "orange"},
		// All taken: the least used, the first of those.
		{Colours, "blue"},
		{append(append([]string{}, Colours...), "blue", "orange"), "violet"},
	}
	for _, c := range cases {
		if got := pickColour(c.used); got != c.want {
			t.Errorf("pickColour(%v) = %q, want %q", c.used, got, c.want)
		}
	}
}
