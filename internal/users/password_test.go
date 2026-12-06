package users

import (
	"strings"
	"testing"
)

// A password is at least MinPasswordLen (8) characters, counted as
// characters and not bytes, and at most MaxPasswordLen bytes.
func TestCheckPassword(t *testing.T) {
	for _, ok := range []string{"12345678", "pässwörd", "correct horse battery staple", strings.Repeat("x", MaxPasswordLen)} {
		if err := CheckPassword(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "1234567", "pässwör", strings.Repeat("x", MaxPasswordLen+1)} {
		if err := CheckPassword(bad); err == nil {
			t.Errorf("%d bytes accepted", len(bad))
		}
	}
	if MinPasswordLen != 8 {
		t.Fatalf("the minimum is %d", MinPasswordLen)
	}
}
