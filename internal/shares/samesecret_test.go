package shares

import (
	"os"
	"regexp"
	"testing"
)

func TestSameSecret(t *testing.T) {
	for _, c := range []struct {
		held, sent string
		want       bool
	}{
		{"s3cret-token", "s3cret-token", true},
		{"s3cret-token", "s3cret-tokeN", false},
		{"s3cret-token", "s3cret", false},
		{"s3cret-token", "", false},
		{"", "", true}, // Notified refuses an empty secret before it compares
	} {
		if got := sameSecret(c.held, c.sent); got != c.want {
			t.Errorf("sameSecret(%q, %q) = %v, want %v", c.held, c.sent, got, c.want)
		}
	}
}

// TestFederationSecretsNotComparedPlainly: a timing difference cannot be
// seen by a test, so this reads the source instead: federation.go never
// compares the secret a server sent with == or != (the identity audit of
// 2026-12-04 found two such comparisons in Notified), only through
// sameSecret.
func TestFederationSecretsNotComparedPlainly(t *testing.T) {
	src, err := os.ReadFile("federation.go")
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`(?m)^.*[!=]= *secret\b.*$|^.*\bsecret *[!=]= *[^" ].*$`).FindAll(src, -1); len(m) > 0 {
		t.Fatalf("federation.go compares a sent secret plainly:\n%s", m)
	}
	if n := len(regexp.MustCompile(`sameSecret\(`).FindAll(src, -1)); n < 2 {
		t.Fatalf("federation.go calls sameSecret %d times, want Notified's two", n)
	}
}
