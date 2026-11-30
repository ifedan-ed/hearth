package webdav_test

import (
	"fmt"
	"testing"

	"hearth/internal/db"
)

// TestListingCost pins what a Nextcloud client's most frequent request
// costs the database: a PROPFIND of a folder (Depth 1) and a PUT take the
// same number of statements for a folder of 10 files as for one of 200.
// A per-entry lookup (a mark, a lock, a property read one file at a time)
// fails it at once. Measured as the fewest statements over a few tries, so
// a stray background statement cannot pass for a cost.
func TestListingCost(t *testing.T) {
	e := newEnv(t)
	_, secret := e.user("dan")
	cost := func(dir string, n int) (propfind, put int64) {
		want(t, e.do("MKCOL", "/remote.php/dav/files/dan/"+dir, "dan", secret, "", nil), 201)
		for i := 0; i < n; i++ {
			want(t, e.do("PUT", fmt.Sprintf("/remote.php/dav/files/dan/%s/f%03d.txt", dir, i), "dan", secret, "x", nil), 201)
		}
		propfind, put = 1<<62, 1<<62
		for try := 0; try < 5; try++ {
			before := db.QueryCount()
			want(t, e.do("PROPFIND", "/remote.php/dav/files/dan/"+dir+"/", "dan", secret, "", map[string]string{"Depth": "1"}), 207)
			propfind = min(propfind, db.QueryCount()-before)
			before = db.QueryCount()
			e.do("PUT", "/remote.php/dav/files/dan/"+dir+"/f000.txt", "dan", secret, fmt.Sprint("y", try), nil)
			put = min(put, db.QueryCount()-before)
		}
		return
	}
	p10, w10 := cost("ten", 10)
	p200, w200 := cost("twohundred", 200)
	t.Logf("PROPFIND Depth 1: %d statements for 10 files, %d for 200; PUT: %d and %d", p10, p200, w10, w200)
	if p200 != p10 {
		t.Errorf("a PROPFIND of 200 files costs %d statements, of 10 files %d: something asks once per entry", p200, p10)
	}
	if w200 != w10 {
		t.Errorf("a PUT costs %d statements in a folder of 200, %d in one of 10", w200, w10)
	}
}
