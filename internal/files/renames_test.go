package files_test

import (
	"strconv"
	"strings"
	"testing"
)

// TestRenamedOnDisk: a folder and a file renamed on the disk by hand keep
// their rows, ids, shares and versions when a listing finds them (they
// were dropped as gone and found anew before); a folder deleted on the
// disk beside an unrelated new one is not taken for a rename.
func TestRenamedOnDisk(t *testing.T) {
	e := newEnv(t, nil)
	dan, ada := e.user("dan"), e.user("ada")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/dir"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/dir/f.txt", "first")
	f := e.write(dan, "/dir/f.txt", "second")
	loose := e.write(dan, "/a.txt", "loose")
	dir, _ := e.svc.Stat(e.ctx, dan, "/dir")
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO shares (owner_id, file_id, share_type, with_user_id, permissions, auto_place) VALUES ($1, $2, 'user', $3, 1, true)`,
		dan.ID, dir.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	versions := e.one(`SELECT count(*) FROM file_versions WHERE file_id = $1`, f.ID)
	if versions == 0 {
		t.Fatal("no version to keep")
	}
	home := "users/" + strconv.FormatInt(dan.ID, 10) + "/files"
	st := e.svc.Primary()
	if err := st.Rename(e.ctx, home+"/dir", home+"/renamed"); err != nil {
		t.Fatal(err)
	}
	if err := st.Rename(e.ctx, home+"/a.txt", home+"/b.txt"); err != nil {
		t.Fatal(err)
	}
	_, kids, err := e.svc.List(e.ctx, dan, "/")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, k := range kids {
		ids[k.Name] = k.ID
	}
	if ids["renamed"] != dir.ID || ids["b.txt"] != loose.ID || ids["dir"] != 0 || ids["a.txt"] != 0 {
		t.Fatalf("after the renames: %v (folder %d, file %d)", ids, dir.ID, loose.ID)
	}
	if got, _ := e.svc.Stat(e.ctx, dan, "/renamed/f.txt"); got.ID != f.ID {
		t.Fatalf("the file inside has id %d, want %d", got.ID, f.ID)
	}
	if n := e.one(`SELECT count(*) FROM shares WHERE file_id = $1`, dir.ID); n != 1 {
		t.Fatalf("%d shares of the folder left", n)
	}
	if n := e.one(`SELECT count(*) FROM file_versions WHERE file_id = $1`, f.ID); n != versions {
		t.Fatalf("%d versions left of %d", n, versions)
	}
	if e.read(dan, "/renamed/f.txt") != "second" {
		t.Fatal("the file does not read")
	}

	// Deleted by hand, and an unrelated folder made beside it: not a
	// rename; the old rows go as before and the new folder is new.
	if err := st.Remove(e.ctx, home+"/renamed"); err != nil {
		t.Fatal(err)
	}
	if err := st.MakeDir(e.ctx, home+"/other"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(e.ctx, home+"/other/g.txt", strings.NewReader("new"), 3); err != nil {
		t.Fatal(err)
	}
	_, kids, err = e.svc.List(e.ctx, dan, "/")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kids {
		if k.Name == "other" && k.ID == dir.ID {
			t.Fatal("an unrelated folder took the deleted one's rows")
		}
	}
	if n := e.one(`SELECT count(*) FROM shares WHERE file_id = $1`, dir.ID); n != 0 {
		t.Fatalf("the deleted folder's share stayed: %d", n)
	}
}
