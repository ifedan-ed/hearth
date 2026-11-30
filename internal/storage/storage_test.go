package storage

import (
	"errors"
	"testing"
)

// TestCleanPath pins the one path check every backend relies on.
func TestCleanPath(t *testing.T) {
	ok := map[string]string{
		"": "", ".": "", "a": "a", "a/b": "a/b", "a//b/": "a/b", "./a/./b": "a/b",
		"a b/ç.txt": "a b/ç.txt", "...": "...", "a/..b": "a/..b", "a/.hidden": "a/.hidden",
	}
	for in, want := range ok {
		got, err := CleanPath(in)
		if err != nil || got != want {
			t.Errorf("CleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"..", "../a", "a/..", "a/../b", "/", "/a", "a\\b", "a\x00", "a\tb", "a\x7fb", "\xff\xfe"} {
		if _, err := CleanPath(in); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("CleanPath(%q) err = %v, want ErrInvalidPath", in, err)
		}
	}
}

func TestParentNameWithin(t *testing.T) {
	if Parent("a/b/c") != "a/b" || Parent("a") != "" || Parent("") != "" {
		t.Error("Parent")
	}
	if Name("a/b") != "b" || Name("") != "" {
		t.Error("Name")
	}
	if !Within("a/b", "a") || !Within("a", "a") || Within("ab", "a") || !Within("x", "") {
		t.Error("Within")
	}
}
