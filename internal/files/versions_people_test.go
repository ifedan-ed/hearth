package files_test

import (
	"io"
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Two people save one file within seconds of each other: the last state of
// each before the other's change stays; a burst of one person's saves is
// thinned as before, and the limit per file holds for all of them.
func TestVersionsBeforeAnothersChange(t *testing.T) {
	for _, c := range []struct {
		name string
		max  int
		want string
	}{
		{"each one's last state", 50, "d3 e2 d1"},
		{"the limit", 2, "d3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnvOpts(t, nil, files.Options{MaxVersions: c.max})
			dan, eve := e.user("dan"), e.user("eve")
			if _, err := e.svc.Mkdir(e.ctx, dan, "/Shared"); err != nil {
				t.Fatal(err)
			}
			dir, _ := e.svc.Stat(e.ctx, dan, "/Shared")
			if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: dan.ID, FileID: dir.ID, ShareType: "user", WithUserID: &eve.ID,
				Permissions: int32(files.PermAll)}); err != nil {
				t.Fatal(err)
			}
			e.svc.Invalidate()
			const p = "/Shared/lease.txt"
			e.write(dan, p, "d1")
			e.write(eve, p, "e1")
			e.write(eve, p, "e2")
			e.write(dan, p, "d2")
			e.write(dan, p, "d3")
			e.write(eve, p, "e3")
			e.write(eve, p, "e4")
			vs, err := e.svc.Versions(e.ctx, dan, p)
			if err != nil {
				t.Fatal(err)
			}
			kept := map[string]bool{}
			for _, v := range vs {
				_, _, rd, err := e.svc.ReadVersion(e.ctx, dan, p, v.ID)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(rd)
				rd.Close()
				kept[string(b)] = true
			}
			for _, w := range strings.Fields(c.want) {
				if !kept[w] {
					t.Errorf("%s is gone; kept %v", w, kept)
				}
			}
			if len(vs) > c.max {
				t.Errorf("%d versions with a limit of %d", len(vs), c.max)
			}
			if len(vs) > 5 {
				t.Errorf("one person's burst was not thinned: %v", kept)
			}
		})
	}
}
