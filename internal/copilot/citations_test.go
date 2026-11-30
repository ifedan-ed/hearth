package copilot

import "testing"

// A cited file or folder is shown in Files by its id, whatever part of
// it the source names (a book's page or chapter); the other kinds open
// in their own apps by their Link and have no Show.
func TestShowOf(t *testing.T) {
	for _, c := range []struct {
		kind, ref, want string
	}{
		{"file", "123", "/files/id/123"},
		{"file", "123#p4", "/files/id/123"},
		{"file", "77#c2", "/files/id/77"},
		{"folder", "9", "/files/id/9"},
		{"file", "", ""},
		{"file", "abc", ""},
		{"file", "#p4", ""},
		{"mail", "1:abc", ""},
		{"event", "3/x.ics/", ""},
		{"web", "https://example.org", ""},
	} {
		if got := showOf(c.kind, c.ref); got != c.want {
			t.Errorf("showOf(%q, %q) = %q, want %q", c.kind, c.ref, got, c.want)
		}
	}
	if s := newSource(2, "file", "5#p1", "Page 1 · Book.pdf", "/reader/5?page=1", "Books"); s.Show != "/files/id/5" || s.ref != "5#p1" {
		t.Errorf("newSource: %+v", s)
	}
}
