package shares_test

import (
	"testing"

	"hearth/internal/files"
	"hearth/internal/shares"
)

// names lists the top of a person's files.
func names(t *testing.T, e *env, u files.User) map[string]bool {
	t.Helper()
	_, kids, err := e.files.List(e.ctx, u, "/")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, k := range kids {
		out[k.Name] = true
	}
	return out
}

// TestSharePlacement (step S6): a new share is listed under Shared and is
// not in the recipient's files until Add to My files, which places it at
// the top under a free name; a share from before keeps being placed when
// first seen; a guest's shares are placed at once; one removed from
// one's files comes back with Add.
func TestSharePlacement(t *testing.T) {
	e := newEnv(t, true)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	e.files.Mkdir(e.ctx, dan, "/Holiday")
	e.files.Mkdir(e.ctx, dan, "/Old")
	e.files.Mkdir(e.ctx, eve, "/Holiday") // eve's own folder of the same name

	// A share from before step S6: placed when first seen, as always.
	old, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Old", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, "UPDATE shares SET auto_place = true WHERE id = $1", old.ID); err != nil {
		t.Fatal(err)
	}
	e.files.Invalidate(eve.ID)

	sh, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Holiday", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	top := names(t, e, eve)
	if !top["Old"] || top["Holiday (2)"] || !top["Holiday"] {
		t.Fatalf("eve's top: %v", top)
	}
	list, err := e.sh.SharedWithMe(e.ctx, eve)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]shares.Incoming{}
	for _, in := range list {
		byName[in.Name] = in
	}
	if byName["Holiday"].Path != "" || byName["Old"].Path != "/Old" {
		t.Fatalf("with eve: %+v", list)
	}

	// Add to My files: at the top, beside her own Holiday.
	n, err := e.files.PlaceShare(e.ctx, eve, sh.ID)
	if err != nil || n.Path != "/Holiday (2)" || n.Mount != files.MountShare {
		t.Fatalf("placed: %+v %v", n, err)
	}
	if again, err := e.files.PlaceShare(e.ctx, eve, sh.ID); err != nil || again.Path != n.Path {
		t.Fatalf("placed twice: %+v %v", again, err)
	}
	// Someone it does not reach cannot place it.
	cy := e.user("cy", "user")
	if _, err := e.files.PlaceShare(e.ctx, cy, sh.ID); err == nil {
		t.Fatal("cy placed a share that is not his")
	}

	// Removed from her files: listed without a place, and Add brings it back.
	if err := e.files.Delete(e.ctx, eve, "/Holiday (2)", nil); err != nil {
		t.Fatal(err)
	}
	if names(t, e, eve)["Holiday (2)"] {
		t.Fatal("still there after removing it")
	}
	if n, err := e.files.PlaceShare(e.ctx, eve, sh.ID); err != nil || n.Path != "/Holiday (2)" {
		t.Fatalf("back: %+v %v", n, err)
	}

	// A guest's shares are in their files at once (they have no files of
	// their own to keep them apart from).
	g := e.user("gus", "guest")
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Holiday", Type: shares.TypeUser, WithID: g.ID}); err != nil {
		t.Fatal(err)
	}
	if !names(t, e, g)["Holiday"] {
		t.Fatal("the guest's share is not in their files")
	}
}
