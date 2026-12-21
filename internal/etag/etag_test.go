package etag

import "testing"

// A proxy-weakened tag names the same version as the strong one.
func TestBare(t *testing.T) {
	for in, want := range map[string]string{
		`"88cf39b3"`: "88cf39b3", `W/"88cf39b3"`: "88cf39b3", `88cf39b3`: "88cf39b3",
		` W/"a1" `: "a1", `*`: "*", `"*"`: "*", ``: ``,
	} {
		if got := Bare(in); got != want {
			t.Errorf("Bare(%q) = %q, want %q", in, got, want)
		}
	}
}
