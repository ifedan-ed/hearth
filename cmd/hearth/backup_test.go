package main

import "testing"

// A restore never writes where the sync restore guard keeps its lineage:
// restore-server refuses when SYNC_LINEAGE_DIR is inside a folder it
// restores into, and goes on when it is apart.
func TestLineageApart(t *testing.T) {
	dirs := map[string]string{"files": "/data/store", "vaultwarden": ""}
	for _, c := range []struct {
		lineage string
		ok      bool
	}{
		{"/data/lineage", true},
		{"/data/store-lineage", true},
		{"", true},
		{"/data/store", false},
		{"/data/store/.lineage", false},
		{"/data/store/a/b", false},
	} {
		if err := lineageApart(c.lineage, dirs); (err == nil) != c.ok {
			t.Errorf("lineage %q: %v", c.lineage, err)
		}
	}
	if err := lineageApart("/vw/lineage", map[string]string{"vaultwarden": "/vw"}); err == nil {
		t.Error("inside the Vaultwarden folder: not refused")
	}
}
