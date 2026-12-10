package pim

import "testing"

// TestFoldAddress: only A to Z are lower-cased, so a lookalike (the
// Kelvin sign, the dotted capital I) never equals a plain address.
func TestFoldAddress(t *testing.T) {
	for in, want := range map[string]string{
		" Kim@Example.ORG ":  "kim@example.org",
		"Kim@example.org":    "Kim@example.org",  // KELVIN SIGN stays
		"İvan@example.org":   "İvan@example.org", // LATIN CAPITAL I WITH DOT stays
		"ÉLodie@example.org": "Élodie@example.org",
	} {
		if got := FoldAddress(in); got != want {
			t.Errorf("FoldAddress(%q) = %q, want %q", in, got, want)
		}
	}
	if FoldAddress("Kim@example.org") == FoldAddress("kim@example.org") {
		t.Fatal("a Kelvin sign folds to k")
	}
}

// TestAddressShaped: the least shape looked up.
func TestAddressShaped(t *testing.T) {
	for e, want := range map[string]bool{
		"a@example.org": true, "x@corp.example": true,
		"a@b": false, "@example.org": false, "a@.org": false, "a@org.": false, "a@b@c.org": false, "example.org": false, "": false,
	} {
		if got := AddressShaped(e); got != want {
			t.Errorf("AddressShaped(%q) = %v", e, got)
		}
	}
}
