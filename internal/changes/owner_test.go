package changes

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// TestOOwner (R35): a mount's `owner` is a key for whose quota its writes
// count against, `ownerName` only for showing. Two shares from one owner
// have the same owner, the username; that owner's team folder has its
// storage key; two people with one display name have different owners;
// a 507's details.owner is the mount's owner. Seen failing before R35:
// shares carried the owner's display name and team folders an empty
// owner.
func TestOOwner(t *testing.T) {
	w := newWorld(t)
	ada, bob, cat := w.user("ada"), w.user("bob"), w.user("cat")
	if _, err := w.pool.Exec(w.ctx, "UPDATE users SET display_name = 'Same Name' WHERE id = ANY($1)", []int64{ada.ID, cat.ID}); err != nil {
		t.Fatal(err)
	}
	w.mkdir(ada, "/one")
	w.mkdir(ada, "/two")
	w.mkdir(cat, "/three")
	s1, s2, s3 := w.share(ada, "/one", bob), w.share(ada, "/two", bob), w.share(cat, "/three", bob)
	tf := w.teamFolder("Team room", ada, bob)
	w.files.Invalidate()

	ms, err := w.feed.Mounts(w.ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Mount{}
	for _, m := range ms.Mounts {
		by[m.ID] = m
		if m.Owner == "" || m.OwnerName == "" {
			t.Errorf("mount %s: owner %q, ownerName %q", m.ID, m.Owner, m.OwnerName)
		}
	}
	id := func(kind string, n int64) string { return kind + ":" + strconv.FormatInt(n, 10) }
	one, two, three := by[id("share", s1)], by[id("share", s2)], by[id("share", s3)]
	team := by[id("team", tf)]
	if one.Owner != "ada" || two.Owner != "ada" {
		t.Fatalf("shares of one owner: %q, %q (want the username)", one.Owner, two.Owner)
	}
	if one.OwnerName != "Same Name" {
		t.Fatalf("a share's ownerName %q", one.OwnerName)
	}
	if three.Owner == one.Owner || three.Owner != "cat" {
		t.Fatalf("two people with one display name: %q and %q", one.Owner, three.Owner)
	}
	if team.Owner != team.Storage || team.OwnerName != "Team room" {
		t.Fatalf("team folder: owner %q (storage %q), ownerName %q", team.Owner, team.Storage, team.OwnerName)
	}
	if home := by["home"]; home.Owner != "bob" {
		t.Fatalf("home's owner %q", home.Owner)
	}

	// A reshare: bob shares ada's folder on with cal. Cal's writes count
	// against ada, so the owner is ada, not bob who made the share.
	cal := w.user("cal")
	item := w.entryRow(mustStat(t, w, ada, "/one"))
	re, err := store.New(w.pool).CreateShareRow(w.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: bob.ID, FileID: item.ID, ShareType: "user",
		WithUserID: &cal.ID, Permissions: int32(files.PermAll)})
	if err != nil {
		t.Fatal(err)
	}
	w.files.Invalidate()
	cms, err := w.feed.Mounts(w.ctx, cal)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range cms.Mounts {
		if m.ID == id("share", re.ID) && (m.Owner != "ada" || m.OwnerName != "Same Name") {
			t.Fatalf("a reshare's owner %q (%q), want ada", m.Owner, m.OwnerName)
		}
	}

	// A 507 names the same owner as the mount it was written in.
	if _, err := w.pool.Exec(w.ctx, "UPDATE users SET quota_bytes = 1 WHERE id = $1", ada.ID); err != nil {
		t.Fatal(err)
	}
	w.files.Invalidate()
	body := strings.Repeat("x", 100)
	_, _, err = w.files.Write(w.ctx, bob, "/"+one.Path+"/big.txt", strings.NewReader(body), int64(len(body)), files.WriteOptions{})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Status != 507 {
		t.Fatalf("a write over the owner's quota: %v", err)
	}
	short, ok := fe.Details.(files.QuotaShort)
	if !ok || short.Owner != one.Owner {
		t.Fatalf("507 details %#v, the mount's owner %q", fe.Details, one.Owner)
	}
}

func mustStat(t *testing.T, w *world, u files.User, p string) int64 {
	t.Helper()
	n, err := w.files.Stat(w.ctx, u, p)
	if err != nil {
		t.Fatal(err)
	}
	return n.ID
}
