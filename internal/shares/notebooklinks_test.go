package shares_test

import (
	"errors"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/shares"
)

// TestNotebookLinksViewOnly: a link (or a mailed link) to a notebook or a
// section is made, and changed, with viewing only; edit and upload are
// refused. A share with a person keeps edit, and a link elsewhere (a
// plain folder, a page's file) keeps what it was given. A link whose row
// says more (made before the rule, or on a folder moved into
// /Notebooks) opens with viewing only, and one that could only upload
// does not open.
func TestNotebookLinksViewOnly(t *testing.T) {
	e := newEnv(t, true)
	dan, eve := e.user("dan", ""), e.user("eve", "")
	for _, d := range []string{"/Notebooks", "/Notebooks/Trip", "/Notebooks/Trip/General", "/Docs"} {
		if _, err := e.files.Mkdir(e.ctx, dan, d); err != nil {
			t.Fatal(err)
		}
	}
	e.write(dan, "/Notebooks/Trip/General/Packing.md", "# Packing\n")
	edit := files.PermRead | files.PermUpdate | files.PermCreate | files.PermDelete

	for _, p := range []string{"/Notebooks/Trip", "/Notebooks/Trip/General"} {
		for _, want := range []files.Perm{edit, files.PermCreate, files.PermRead | files.PermCreate} {
			_, err := e.sh.Create(e.ctx, dan, shares.Request{Path: p, Type: shares.TypeLink, Permissions: perm(want)})
			if !errors.Is(err, shares.ErrNotebookLink) {
				t.Errorf("link on %s with %d: %v, want refused", p, want, err)
			}
		}
		if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: p, Type: shares.TypeEmail, WithText: "a@example.org", Permissions: perm(edit)}); !errors.Is(err, shares.ErrNotebookLink) {
			t.Errorf("mailed link on %s with edit: %v, want refused", p, err)
		}
		l, err := e.sh.Create(e.ctx, dan, shares.Request{Path: p, Type: shares.TypeLink, Permissions: perm(files.PermRead)})
		if err != nil {
			t.Fatalf("view link on %s: %v", p, err)
		}
		if _, err := e.sh.Update(e.ctx, dan, l.ID, shares.Request{Permissions: perm(edit)}); !errors.Is(err, shares.ErrNotebookLink) {
			t.Errorf("link on %s changed to edit: %v, want refused", p, err)
		}
		if ok, err := e.sh.LinksViewOnly(e.ctx, dan, p); err != nil || !ok {
			t.Errorf("LinksViewOnly(%s) = %v, %v", p, ok, err)
		}
	}
	// A person keeps edit; a plain folder's and a page file's links keep
	// what they are given.
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Notebooks/Trip", Type: shares.TypeUser, WithID: eve.ID, Permissions: perm(edit)}); err != nil {
		t.Errorf("share with eve with edit: %v", err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Docs", Type: shares.TypeLink, Permissions: perm(edit)}); err != nil {
		t.Errorf("edit link on /Docs: %v", err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Notebooks/Trip/General/Packing.md", Type: shares.TypeLink, Permissions: perm(files.PermRead | files.PermUpdate)}); err != nil {
		t.Errorf("edit link on a page file: %v", err)
	}
	if ok, _ := e.sh.LinksViewOnly(e.ctx, dan, "/Docs"); ok {
		t.Error("LinksViewOnly(/Docs) = true")
	}

	// An edit link on a folder later moved into /Notebooks: viewing only
	// when opened, and nothing uploads through it.
	if _, err := e.files.Mkdir(e.ctx, dan, "/Plans"); err != nil {
		t.Fatal(err)
	}
	moved, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Plans", Type: shares.TypeLink, Permissions: perm(edit)})
	if err != nil {
		t.Fatal(err)
	}
	drop, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Plans", Type: shares.TypeLink, Permissions: perm(files.PermCreate)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.files.Move(e.ctx, dan, "/Plans", "/Notebooks/Plans", false, nil); err != nil {
		t.Fatal(err)
	}
	l, err := e.sh.OpenLink(e.ctx, moved.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	if l.Perm() != files.PermRead || l.Notes != "notebook" {
		t.Errorf("moved link opens with %d as %q, want read as a notebook", l.Perm(), l.Notes)
	}
	if _, _, err := e.files.Write(e.ctx, l.User, "/loose.jpg", strings.NewReader("x"), 1, files.WriteOptions{}); err == nil {
		t.Error("an upload through the notebook's link was taken")
	}
	if _, err := e.sh.OpenLink(e.ctx, drop.Token, ""); !errors.Is(err, shares.ErrLinkGone) {
		t.Errorf("upload-only link on a notebook: %v, want gone", err)
	}
}

// TestReachInNotes: a signed-in person who has a notebook shared with
// them is pointed at it in their Notes when they open its link, or a
// section's link (with the section); the owner and anyone else are not.
func TestReachInNotes(t *testing.T) {
	e := newEnv(t, false)
	dan, eve, mo := e.user("dan", ""), e.user("eve", ""), e.user("mo", "")
	for _, d := range []string{"/Notebooks", "/Notebooks/Trip", "/Notebooks/Trip/General", "/Docs"} {
		if _, err := e.files.Mkdir(e.ctx, dan, d); err != nil {
			t.Fatal(err)
		}
	}
	book, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Notebooks/Trip", Type: shares.TypeLink})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Notebooks/Trip/General", Type: shares.TypeLink})
	if err != nil {
		t.Fatal(err)
	}
	docs, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Docs", Type: shares.TypeLink})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Notebooks/Trip", Type: shares.TypeUser, WithID: eve.ID,
		Permissions: perm(files.PermRead | files.PermUpdate | files.PermCreate | files.PermDelete)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Docs", Type: shares.TypeUser, WithID: eve.ID}); err != nil {
		t.Fatal(err)
	}
	r, ok, err := e.sh.ReachInNotes(e.ctx, eve.ID, book.Token)
	if err != nil || !ok || r.ShareID != direct.ID || r.Section != 0 {
		t.Errorf("eve, notebook link: %+v %v %v", r, ok, err)
	}
	r, ok, err = e.sh.ReachInNotes(e.ctx, eve.ID, sec.Token)
	if err != nil || !ok || r.ShareID != direct.ID || r.Section != sec.FileID {
		t.Errorf("eve, section link: %+v %v %v (section %d)", r, ok, err, sec.FileID)
	}
	for who, u := range map[string]files.User{"dan (the owner)": dan, "mo (link only)": mo} {
		if _, ok, err := e.sh.ReachInNotes(e.ctx, u.ID, book.Token); ok || err != nil {
			t.Errorf("%s: reached in Notes (%v)", who, err)
		}
	}
	if _, ok, _ := e.sh.ReachInNotes(e.ctx, eve.ID, docs.Token); ok {
		t.Error("a plain folder's link reached Notes")
	}
	if _, ok, _ := e.sh.ReachInNotes(e.ctx, eve.ID, "nosuchtoken1"); ok {
		t.Error("an unknown token reached Notes")
	}
}
