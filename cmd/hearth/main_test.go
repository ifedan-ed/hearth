package main

import (
	"strings"
	"testing"
)

// An unknown command's message names every command the table runs.
func TestUnknownCommandListsAll(t *testing.T) {
	err := run("nope", nil)
	if err == nil {
		t.Fatal("an unknown command ran")
	}
	for _, c := range commands {
		if !strings.Contains(err.Error(), c.name) {
			t.Errorf("%q missing from %q", c.name, err)
		}
	}
	if !strings.Contains(err.Error(), "sync") {
		t.Errorf("sync missing from %q", err)
	}
}
