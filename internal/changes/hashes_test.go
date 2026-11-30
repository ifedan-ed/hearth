package changes

import (
	"crypto/sha256"
	"errors"
	"testing"

	"hearth/internal/files"
)

// The hash check (docs/sync-api.md section 12): within the mount named,
// current files only.

func hashesOf(bodies ...string) [][]byte {
	out := make([][]byte, len(bodies))
	for i, b := range bodies {
		s := sha256.Sum256([]byte(b))
		out[i] = s[:]
	}
	return out
}

// have runs the check and gives the ids found by hash.
func (w *world) have(u files.User, mount string, bodies ...string) map[string]int64 {
	w.t.Helper()
	got, err := w.feed.HaveHashes(w.ctx, u, mount, hashesOf(bodies...))
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[string]int64{}
	for _, h := range got {
		for _, b := range bodies {
			if s := sha256.Sum256([]byte(b)); string(s[:]) == string(h.Hash) {
				out[b] = h.ID
			}
		}
	}
	return out
}

// TestHTrash (R20): a content that only the trash or only a version holds
// is absent; one a current file holds is found, with that file.
func TestHTrash(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	kept := w.write(ada, "/kept.txt", "kept")
	w.write(ada, "/doomed.txt", "only in the trash")
	if err := w.files.Delete(w.ctx, ada, "/doomed.txt", nil); err != nil {
		t.Fatal(err)
	}
	w.write(ada, "/edited.txt", "only in a version")
	w.write(ada, "/edited.txt", "now")
	if vs, err := w.files.Versions(w.ctx, ada, "/edited.txt"); err != nil || len(vs) != 1 {
		t.Fatalf("the replaced content is not kept as a version: %v %v", vs, err)
	}
	got := w.have(ada, "home", "kept", "only in the trash", "only in a version", "nobody has this")
	if len(got) != 1 || got["kept"] != kept.ID {
		t.Fatalf("found %v", got)
	}
}

// TestHashesWithinMount: a share's recipient finds what the share holds
// and nothing of the owner's other files; the owner finds both in home;
// an unknown mount is not found.
func TestHashesWithinMount(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Shared")
	in := w.write(ada, "/Shared/in.txt", "inside")
	out := w.write(ada, "/out.txt", "outside")
	w.share(ada, "/Shared", bob)
	if got := w.have(bob, "share:1", "inside", "outside"); len(got) != 1 || got["inside"] != in.ID {
		t.Fatalf("the recipient found %v", got)
	}
	if got := w.have(ada, "home", "inside", "outside"); got["inside"] != in.ID || got["outside"] != out.ID {
		t.Fatalf("the owner found %v", got)
	}
	// The recipient's own home has nothing of the owner's.
	if got := w.have(bob, "home", "inside", "outside"); len(got) != 0 {
		t.Fatalf("the recipient's home found %v", got)
	}
	if _, err := w.feed.HaveHashes(w.ctx, bob, "share:99", hashesOf("x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown mount: %v", err)
	}
}
