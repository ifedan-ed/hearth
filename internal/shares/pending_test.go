package shares_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/shares"
)

// TestSharedNotAdded (docs/plans/sharing-and-sites.md, "Found before it is
// added"): a share the recipient has not added to their files is found by
// name search, Recent, ByIDs (the index's check, the Copilot, References)
// and by id, marked, and opens without being added; it is in no folder
// listing and no sync mount; nobody else reaches it; taken back, it is
// gone from all of them at once; dismissed, likewise; moved into one's
// files, it is added.
func TestSharedNotAdded(t *testing.T) {
	e := newEnv(t, false)
	dan, eve, cy := e.user("dan", "user"), e.user("eve", "user"), e.user("cy", "user")
	e.byHand(eve)
	e.files.Mkdir(e.ctx, dan, "/Plans")
	e.write(dan, "/Plans/quarry.txt", "quarry plans")
	e.write(dan, "/budget.txt", "budget")
	folder, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Plans", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	file, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/budget.txt", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	quarry, err := e.files.Stat(e.ctx, dan, "/Plans/quarry.txt")
	if err != nil {
		t.Fatal(err)
	}
	budget, _ := e.files.Stat(e.ctx, dan, "/budget.txt")
	inPlans := "/" + files.PendingPoint(folder.ID, "Plans") + "/quarry.txt"
	atBudget := "/" + files.PendingPoint(file.ID, "budget.txt")

	// Not in eve's files, nor given to her sync clients.
	if top := names(t, e, eve); top["Plans"] || top["budget.txt"] || top[files.PendingRoot] {
		t.Fatalf("eve's top: %v", top)
	}
	ms, err := e.files.SyncMounts(e.ctx, eve, false)
	if err != nil || len(ms) != 1 {
		t.Fatalf("sync mounts: %+v %v", ms, err)
	}

	// Found by id (the index's check, References, opening by id), marked.
	found, err := e.files.ByIDs(e.ctx, eve, []int64{quarry.ID, budget.ID})
	if err != nil || len(found) != 2 {
		t.Fatalf("by ids: %+v %v", found, err)
	}
	for _, n := range found {
		if !n.NotInMyFiles || (n.Path != inPlans && n.Path != atBudget) {
			t.Fatalf("found: %+v", n)
		}
	}
	if p, _, err := e.files.PathOfID(e.ctx, eve, quarry.ID); err != nil || p != inPlans {
		t.Fatalf("path of id: %q %v", p, err)
	}
	// By name, and in Recent.
	if hits, err := e.files.Search(e.ctx, eve, "quarry", 10); err != nil || len(hits) != 1 || hits[0].Path != inPlans || !hits[0].NotInMyFiles {
		t.Fatalf("search: %+v %v", hits, err)
	}
	if rec, err := e.files.Recent(e.ctx, eve, 10); err != nil || len(rec) != 2 {
		t.Fatalf("recent: %+v %v", rec, err)
	}
	// The index's areas: both shares.
	if as, err := e.files.Areas(e.ctx, eve); err != nil || len(as) != 3 {
		t.Fatalf("areas: %+v %v", as, err)
	}

	// Opens without being added; its folders list read-only.
	if got, err := e.read(eve, inPlans); err != nil || got != "quarry plans" {
		t.Fatalf("read: %q %v", got, err)
	}
	dir, kids, err := e.files.List(e.ctx, eve, "/"+files.PendingRoot)
	if err != nil || len(kids) != 2 || dir.Name != files.PendingName || dir.Perm.Has(files.PermCreate) {
		t.Fatalf("pending root: %+v %+v %v", dir, kids, err)
	}
	if _, kids, err := e.files.List(e.ctx, eve, "/"+files.PendingRoot+"/"+strconv.FormatInt(file.ID, 10)); err != nil || len(kids) != 1 || kids[0].ID != budget.ID {
		t.Fatalf("one share's folder: %+v %v", kids, err)
	}
	// Nothing can be made in the reserved places, nor a name taken there.
	if _, _, err := e.files.Write(e.ctx, eve, "/"+files.PendingRoot+"/x.txt", strings.NewReader("x"), 1, files.WriteOptions{}); err == nil {
		t.Fatal("wrote under the reserved top")
	}
	if _, err := e.files.Mkdir(e.ctx, eve, "/"+files.PendingRoot); err == nil {
		t.Fatal("made a folder named as the reserved top")
	}

	// Nobody it is not shared with reaches it, by id, path or search.
	if n, _ := e.files.ByIDs(e.ctx, cy, []int64{quarry.ID}); len(n) != 0 {
		t.Fatalf("cy found it: %+v", n)
	}
	if _, err := e.read(cy, inPlans); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("cy read it: %v", err)
	}
	if hits, _ := e.files.Search(e.ctx, cy, "quarry", 10); len(hits) != 0 {
		t.Fatalf("cy searched it: %+v", hits)
	}

	// Shared twice (by name, and again to her after adding one): the
	// placed one is where it is found.
	e.place(eve, file.ID)
	if n, _ := e.files.ByIDs(e.ctx, eve, []int64{budget.ID}); len(n) != 1 || n[0].NotInMyFiles || n[0].Path != "/budget.txt" {
		t.Fatalf("placed: %+v", n)
	}

	// Taken back: gone from every finder at once.
	if err := e.sh.Delete(e.ctx, dan, folder.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.files.ByIDs(e.ctx, eve, []int64{quarry.ID}); len(n) != 0 {
		t.Fatalf("revoked, still found by id: %+v", n)
	}
	if hits, _ := e.files.Search(e.ctx, eve, "quarry", 10); len(hits) != 0 {
		t.Fatalf("revoked, still searched: %+v", hits)
	}
	if _, err := e.read(eve, inPlans); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("revoked, still read: %v", err)
	}

	// Dismissed (its top deleted): gone, and listed under Shared to add.
	again, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Plans", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	top := "/" + files.PendingPoint(again.ID, "Plans")
	if err := e.files.Delete(e.ctx, eve, top, nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.files.ByIDs(e.ctx, eve, []int64{quarry.ID}); len(n) != 0 {
		t.Fatalf("dismissed, still found: %+v", n)
	}
	list, _ := e.sh.SharedWithMe(e.ctx, eve)
	for _, in := range list {
		if in.ShareID == again.ID && (in.Open != "" || in.Path != "") {
			t.Fatalf("dismissed share listed with a place: %+v", in)
		}
	}
	// Shared anew, then moved out of the reserved place: in her files.
	if err := e.sh.Delete(e.ctx, dan, again.ID); err != nil {
		t.Fatal(err)
	}
	third, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Plans", Type: shares.TypeUser, WithID: eve.ID, Permissions: perm(files.PermRead)})
	if err != nil {
		t.Fatal(err)
	}
	list, _ = e.sh.SharedWithMe(e.ctx, eve)
	var open string
	for _, in := range list {
		if in.ShareID == third.ID {
			open = in.Open
		}
	}
	if open != "/"+files.PendingPoint(third.ID, "Plans") {
		t.Fatalf("open place: %q", open)
	}
	if _, _, err := e.files.Move(e.ctx, eve, open, "/Plans", false, nil); err != nil {
		t.Fatal(err)
	}
	if !names(t, e, eve)["Plans"] {
		t.Fatal("moving it into her files did not add it")
	}
}
