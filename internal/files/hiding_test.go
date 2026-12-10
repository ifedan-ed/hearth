package files_test

import (
	"strings"
	"testing"

	"hearth/internal/files"
)

// TestHiding: a user made by Hiding reaches a hidden entry by no way
// Files answers: not by its path, not by its id, not in its folder's
// listing, not by name search, not among recent files; and cannot write
// into, move into or copy out of what is hidden. Kept says why the last
// thing asked for by name was refused, and nothing for an entry merely
// left out of a list. The person themselves is unaffected.
func TestHiding(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("hana")
	if _, err := e.svc.Mkdir(e.ctx, u, "/Private"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mkdir(e.ctx, u, "/Open"); err != nil {
		t.Fatal(err)
	}
	secret := e.write(u, "/Private/diary.txt", "dear diary")
	e.write(u, "/Open/diary of a build.txt", "it compiled")
	home := files.HomeKey(u.ID)
	h := u.Hiding(func(key, inner string) string {
		if key == home && (inner == "Private" || strings.HasPrefix(inner, "Private/")) {
			return "private"
		}
		return ""
	})
	if h.Kept() != "" {
		t.Fatalf("kept before anything was asked: %q", h.Kept())
	}

	// Lists leave it out and record nothing.
	_, top, err := e.svc.List(e.ctx, h, "/")
	if err != nil || len(top) != 1 || top[0].Name != "Open" {
		t.Fatalf("the top folder: %+v %v", top, err)
	}
	found, err := e.svc.Search(e.ctx, h, "diary", 10)
	if err != nil || len(found) != 1 || found[0].Path != "/Open/diary of a build.txt" {
		t.Fatalf("search: %+v %v", found, err)
	}
	if ns, err := e.svc.ByIDs(e.ctx, h, []int64{secret.ID}); err != nil || len(ns) != 0 {
		t.Fatalf("by ids: %+v %v", ns, err)
	}
	if rec, err := e.svc.Recent(e.ctx, h, 10); err != nil || len(rec) != 1 {
		t.Fatalf("recent: %+v %v", rec, err)
	}
	if h.Kept() != "" {
		t.Fatalf("a list recorded a refusal: %q", h.Kept())
	}

	// By path and by id: not found, and Kept says why.
	if _, err := e.svc.Stat(e.ctx, h, "/Private/diary.txt"); !is(err, files.ErrNotFound) || h.Kept() != "private" {
		t.Fatalf("stat: %v, kept %q", err, h.Kept())
	}
	for what, err := range map[string]error{
		"read": func() error { _, _, err := e.svc.Read(e.ctx, h, "/Private/diary.txt", 0, -1); return err }(),
		"list": func() error { _, _, err := e.svc.List(e.ctx, h, "/Private"); return err }(),
		"write": func() error {
			_, _, err := e.svc.Write(e.ctx, h, "/Private/new.txt", strings.NewReader("x"), 1, files.WriteOptions{})
			return err
		}(),
		"move into": func() error {
			_, _, err := e.svc.Move(e.ctx, h, "/Open/diary of a build.txt", "/Private/moved.txt", false, nil)
			return err
		}(),
		"copy out": func() error {
			_, _, err := e.svc.Copy(e.ctx, h, "/Private/diary.txt", "/Open/copy.txt", false, nil)
			return err
		}(),
		"path of id": func() error { _, _, err := e.svc.PathOfID(e.ctx, h, secret.ID); return err }(),
		"read by id": func() error { _, _, err := e.svc.ReadEntry(e.ctx, h, secret.ID, "", 0, -1); return err }(),
		"delete":     e.svc.Delete(e.ctx, h, "/Private", nil),
	} {
		if !is(err, files.ErrNotFound) {
			t.Errorf("%s of what is hidden: %v, want not found", what, err)
		}
	}
	// Each Hiding has its own record.
	h2 := u.Hiding(func(string, string) string { return "" })
	if _, err := e.svc.Stat(e.ctx, h2, "/Private/diary.txt"); err != nil || h2.Kept() != "" {
		t.Fatalf("a user hiding nothing: %v, kept %q", err, h2.Kept())
	}
	// A second rule adds to the first.
	both := h.Hiding(func(key, inner string) string {
		if inner == "Open" || strings.HasPrefix(inner, "Open/") {
			return "open"
		}
		return ""
	})
	if _, top, err := e.svc.List(e.ctx, both, "/"); err != nil || len(top) != 0 {
		t.Fatalf("both hidden: %+v %v", top, err)
	}
	// The person themselves: everything, as before.
	if got := e.read(u, "/Private/diary.txt"); got != "dear diary" {
		t.Fatalf("the person's own read: %q", got)
	}
	if _, top, _ := e.svc.List(e.ctx, u, "/"); len(top) != 2 {
		t.Fatalf("the person's own top folder: %+v", top)
	}
}
