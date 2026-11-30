package mail

import "testing"

func TestPlaceholder(t *testing.T) {
	for addr, want := range map[string]bool{
		"ada@mailbox.org":       false,
		"sam@hearth.test":       false,
		"ada@example.org":       true,
		"ada@mail.example.com":  true,
		"x@host.invalid":        true,
		"x@printer.local":       true,
		"x@localhost":           true,
		"not an address":        true,
		"Ada <ada@mailbox.org>": true, // a name is not an address typed into a field
		"":                      true,
	} {
		if got := Placeholder(addr); got != want {
			t.Errorf("Placeholder(%q) = %v, want %v", addr, got, want)
		}
	}
}
