package shares_test

import (
	"testing"

	"hearth/internal/files"
	"hearth/internal/shares"
)

// row finds the access row for who (a name) with a reason.
func row(list []shares.Access, name, reason string) *shares.Access {
	for i := range list {
		if list[i].Name == name && list[i].Reason == reason {
			return &list[i]
		}
	}
	return nil
}

// TestAccessList: who reaches a file and why. The owner, a share of the
// item, shares of the folders above it (with the folder named), roles
// worked out for the item itself, links only for whoever may manage
// them, and a recipient seeing only the rows that concern them.
func TestAccessList(t *testing.T) {
	e := newEnv(t, false)
	dan, eve, cy := e.user("dan", "user"), e.user("eve", "user"), e.user("cy", "user")
	e.files.Mkdir(e.ctx, dan, "/Study")
	e.files.Mkdir(e.ctx, dan, "/Study/Data")
	e.write(dan, "/Study/Data/a.csv", "1,2")
	edit := files.PermRead | files.PermUpdate | files.PermCreate | files.PermDelete
	toEve, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Study", Type: shares.TypeUser, WithID: eve.ID, Permissions: perm(edit)})
	if err != nil {
		t.Fatal(err)
	}
	e.place(eve, toEve.ID)
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Study/Data", Type: shares.TypeLink}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Study/Data/a.csv", Type: shares.TypeUser, WithID: cy.ID}); err != nil {
		t.Fatal(err)
	}

	list, err := e.sh.AccessList(e.ctx, dan, "/Study/Data/a.csv")
	if err != nil {
		t.Fatal(err)
	}
	if o := row(list, "dan", shares.ReasonOwner); o == nil || o.Role != shares.RoleOwner {
		t.Fatalf("no owner row: %+v", list)
	}
	ev := row(list, "eve", shares.ReasonInherited)
	if ev == nil || ev.Via != "Study" || ev.Role != shares.RoleEdit || ev.By != "dan" || !ev.Mine {
		t.Fatalf("eve through Study: %+v", ev)
	}
	if l := row(list, "", shares.ReasonInherited); l == nil || l.Kind != shares.TypeLink || l.Via != "Data" || l.Role != shares.RoleView {
		t.Fatalf("the folder's link: %+v", l)
	}
	if c := row(list, "cy", shares.ReasonShared); c == nil || c.Role != shares.RoleView || c.ShareID == 0 {
		t.Fatalf("cy's own share: %+v", c)
	}

	// Eve, inside the shared folder: the owner and her own row, never
	// the owner's link or the share with cy.
	mine, err := e.sh.AccessList(e.ctx, eve, "/Study/Data/a.csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 2 || row(mine, "dan", shares.ReasonOwner) == nil || row(mine, "eve", shares.ReasonInherited) == nil {
		t.Fatalf("eve sees: %+v", mine)
	}

}

// TestSharedWithMe lists what reaches a person, with its place in their
// files and the role in words.
func TestSharedWithMe(t *testing.T) {
	e := newEnv(t, false)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	e.files.Mkdir(e.ctx, dan, "/Holiday")
	e.write(dan, "/notes.txt", "x")
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Holiday", Type: shares.TypeUser, WithID: eve.ID,
		Permissions: perm(files.PermRead | files.PermUpdate | files.PermCreate | files.PermDelete)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/notes.txt", Type: shares.TypeUser, WithID: eve.ID}); err != nil {
		t.Fatal(err)
	}
	list, err := e.sh.SharedWithMe(e.ctx, eve)
	if err != nil {
		t.Fatal(err)
	}
	// New shares are listed with their place in eve's files (placed at once).
	if len(list) != 2 || list[0].Name != "notes.txt" || list[0].Role != shares.RoleView || list[0].Path != "/notes.txt" ||
		list[1].Name != "Holiday" || list[1].Role != shares.RoleEdit || list[1].Path != "/Holiday" || list[1].OwnerName != "dan" {
		t.Fatalf("with eve: %+v", list)
	}
	if none, err := e.sh.SharedWithMe(e.ctx, dan); err != nil || len(none) != 0 {
		t.Fatalf("dan's own shares listed as his: %+v %v", none, err)
	}
}

// TestShareMarks: a listing's extras carry the live share kinds of the
// owner's items, in the same statement as the favourites.
func TestShareMarks(t *testing.T) {
	e := newEnv(t, false)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	a, _ := e.files.Mkdir(e.ctx, dan, "/A")
	b, _ := e.files.Mkdir(e.ctx, dan, "/B")
	c, _ := e.files.Mkdir(e.ctx, dan, "/C")
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/A", Type: shares.TypeUser, WithID: eve.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/B", Type: shares.TypeLink}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.files.SetFavourite(e.ctx, dan, "/B", true); err != nil {
		t.Fatal(err)
	}
	x, err := e.files.ExtrasOf(e.ctx, dan, []int64{a.ID, b.ID, c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(x.ShareTypes[a.ID]) != 1 || x.ShareTypes[a.ID][0] != "user" || len(x.ShareTypes[b.ID]) != 1 || x.ShareTypes[b.ID][0] != "link" ||
		len(x.ShareTypes[c.ID]) != 0 || !x.Favourite[b.ID] || x.Favourite[a.ID] {
		t.Fatalf("marks: %+v", x)
	}
}
