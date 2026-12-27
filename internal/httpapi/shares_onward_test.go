package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/files"
)

// onward is Dan, who owns; Bob, whom Dan shares with and who may share on;
// and Cy, whom Bob shares with.
type onward struct {
	t             *testing.T
	e             *env
	dan, bob, cy  int64
	d, b, c, boss *client
	visitor       *client
}

func newOnward(t *testing.T) *onward {
	e := newEnv(t)
	w := &onward{t: t, e: e, dan: e.user("dan", false, "user").ID, bob: e.user("bob", false, "user").ID, cy: e.user("cy", false, "user").ID,
		d: e.client(), b: e.client(), c: e.client(), boss: e.client(), visitor: e.client()}
	e.user("boss", true, "")
	for name, c := range map[string]*client{"dan": w.d, "bob": w.b, "cy": w.c, "boss": w.boss} {
		must(t, c.signin(name, pw), 200)
	}
	return w
}

// folder makes Dan's folder p with a.txt in it.
func (w *onward) folder(p string) {
	w.t.Helper()
	must(w.t, w.d.do("POST", "/api/v1/files/folder", map[string]string{"path": p}), 201)
	must(w.t, w.d.put(p+"/a.txt", "words of "+p), 200)
}

func (w *onward) share(c *client, p, typ string, with int64, perms int) string {
	w.t.Helper()
	r := must(w.t, c.do("POST", "/api/v1/shares", map[string]any{"path": p, "type": typ, "withId": with, "permissions": perms}), 201)
	return itoa(num(w.t, r.body, "id"))
}

// group makes a group with these people, among their other groups.
func (w *onward) group(name string, people ...int64) int64 {
	w.t.Helper()
	g := groupID(w.t, w.e, name)
	for _, p := range people {
		if _, err := w.e.app.Pool.Exec(context.Background(), `INSERT INTO group_members (group_id, user_id) VALUES ($1, $2)`, g, p); err != nil {
			w.t.Fatal(err)
		}
	}
	w.e.app.Files.Invalidate()
	return g
}

func (w *onward) status(c *client, p string) int {
	res, _ := c.raw("GET", "/api/v1/files/content?path="+q(p), nil, nil)
	return res.StatusCode
}

// within waits for a change that passes through another person's cached
// mount table, as every end of a group's or team's access does.
func (w *onward) within(what string, ok func() bool) {
	w.t.Helper()
	eventually(w.t, what, 6*time.Second, ok)
}

// elsewhere makes Bob's share of file id with another server, as it is
// once offered, and answers its secret.
func (w *onward) elsewhere(id int64, secret string) string {
	w.t.Helper()
	if _, err := store.New(w.e.app.Pool).CreateShareRow(context.Background(), store.CreateShareRowParams{OwnerID: w.bob, FileID: id, ShareType: "remote",
		WithText: "ana@elsewhere.test", Token: &secret, Permissions: 1}); err != nil {
		w.t.Fatal(err)
	}
	return secret
}

// TestSharedOnFollowsItsMaker: what Bob shared on is worth what Bob's own
// access is worth when it is used, whichever way that ends: Cy, the link
// and the other server lose it with Bob, at every door, and have it again
// when Bob has. Before the fix Cy kept it in each case here but for the
// first, which was judged when Dan's share went.
func TestSharedOnFollowsItsMaker(t *testing.T) {
	w := newOnward(t)
	w.e.app.Files.SetPreviewer(&fakePreviewer{})
	ctx := context.Background()
	actor := audit.Actor{Name: "test"}
	groups := func(ids ...int64) {
		if err := w.e.app.Users.SetGroups(ctx, actor, w.bob, ids); err != nil {
			w.t.Fatal(err)
		}
	}
	team := func(p string) string {
		tm := must(w.t, w.d.do("POST", "/api/v1/teams", map[string]string{"name": "Team " + p[1:]}), 201)
		id := num(w.t, tm.body, "team.id")
		must(w.t, w.d.do("PUT", "/api/v1/teams/"+itoa(id)+"/members/"+itoa(w.bob), map[string]string{"role": "member"}), 200)
		w.share(w.d, p, "team", id, 17)
		return itoa(id)
	}
	for name, prep := range map[string]func(p string) (end, back func()){
		"the share is removed": func(p string) (func(), func()) {
			s := w.share(w.d, p, "user", w.bob, 17)
			return func() { must(w.t, w.d.do("DELETE", "/api/v1/shares/"+s, nil), 204) }, nil
		},
		"taken out of the group": func(p string) (func(), func()) {
			g := groupID(w.t, w.e, "Group "+p)
			groups(g)
			w.share(w.d, p, "group", g, 17)
			return func() { groups() }, func() { groups(g) }
		},
		"the group is deleted": func(p string) (func(), func()) {
			g := groupID(w.t, w.e, "Group "+p)
			groups(g)
			w.share(w.d, p, "group", g, 17)
			return func() { must(w.t, w.boss.do("DELETE", "/api/v1/admin/groups/"+itoa(g), nil), 204) },
				func() { w.share(w.d, p, "user", w.bob, 17) }
		},
		"left the team": func(p string) (func(), func()) {
			id := team(p)
			return func() { must(w.t, w.b.do("DELETE", "/api/v1/teams/"+id+"/members/"+itoa(w.bob), nil), 204) },
				func() {
					must(w.t, w.d.do("PUT", "/api/v1/teams/"+id+"/members/"+itoa(w.bob), map[string]string{"role": "member"}), 200)
				}
		},
		"the team is deleted": func(p string) (func(), func()) {
			id := team(p)
			return func() { must(w.t, w.d.do("DELETE", "/api/v1/teams/"+id, nil), 204) }, nil
		},
		"Bob leaves the share": func(p string) (func(), func()) {
			s := w.share(w.d, p, "user", w.bob, 17)
			return func() { w.b.do("DELETE", "/api/v1/files?path="+q(p), nil) },
				func() { must(w.t, w.b.do("POST", "/api/v1/shares/"+s+"/place", nil), 200) }
		},
		"Bob is switched off": func(p string) (func(), func()) {
			w.share(w.d, p, "user", w.bob, 17)
			off := func(on bool) func() {
				return func() {
					must(w.t, w.boss.do("PATCH", "/api/v1/admin/users/"+itoa(w.bob), map[string]any{"disabled": on}), 200)
					if !on {
						must(w.t, w.b.signin("bob", pw), 200)
					}
				}
			}
			return off(true), off(false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w.t = t // a failure is this way's alone
			p := "/" + strings.ReplaceAll(name, " ", "-")
			w.folder(p)
			id, aid := fileID(t, w.d, p), itoa(fileID(t, w.d, p+"/a.txt"))
			end, back := prep(p)
			w.within("Bob has it", func() bool { return w.status(w.b, p+"/a.txt") == 200 })
			w.share(w.b, p, "user", w.cy, 1)
			link := linkTo(t, w.b, p, 1)
			secret := w.elsewhere(id, "secret-of-"+p[1:])
			far := w.e.client()
			far.csrf, far.basic = "", []string{secret, ""}
			// Every door, and whether it is open.
			doors := map[string]func() bool{
				"the file":  func() bool { return w.status(w.c, p+"/a.txt") == 200 },
				"by its id": func() bool { return w.c.do("GET", "/api/v1/files/by-id/"+aid, nil).status == 200 },
				"a picture": func() bool {
					res, _ := w.c.raw("GET", "/api/v1/files/preview?path="+q(p+"/a.txt")+"&w=64&h=64", nil, nil)
					return res.StatusCode == 200
				},
				"the list": func() bool {
					return strings.Contains(string(w.c.do("GET", "/api/v1/files/list?path=/", nil).raw), p[1:])
				},
				"with you": func() bool { return strings.Contains(string(w.c.do("GET", "/api/v1/shares/with-me", nil).raw), p[1:]) },
				"search": func() bool {
					return strings.Contains(string(w.c.do("GET", "/api/v1/files/search?q="+q(p[1:]), nil).raw), p[1:])
				},
				"the link": func() bool { return w.visitor.do("GET", "/api/v1/public/"+link, nil).status == 200 },
				"far server": func() bool {
					res, _ := far.raw("GET", "/public.php/webdav/a.txt", nil, nil)
					return res.StatusCode == 200
				},
				"who has access": func() bool {
					return strings.Contains(string(must(t, w.d.do("GET", "/api/v1/shares/access?path="+q(p), nil), 200).raw), `"name":"cy"`)
				},
				"sync": func() bool {
					ms, err := w.e.app.Files.SyncMounts(ctx, files.User{ID: w.cy, Username: "cy"}, false)
					if err != nil {
						t.Fatal(err)
					}
					for _, m := range ms {
						if m.Point == p[1:] {
							return true
						}
					}
					return false
				},
			}
			for door, open := range doors {
				w.within(door+" opens", open)
			}
			end()
			for door, open := range doors {
				w.within(door+" closes", func() bool { return !open() })
			}
			// Cy hears nothing more of it.
			must(t, w.d.put(p+"/private.txt", "later"), 200)
			if r := must(t, w.c.do("GET", "/api/v1/activity", nil), 200); strings.Contains(string(r.raw), "private.txt") {
				t.Errorf("Cy is told of a new file: %s", r.raw)
			}
			if back == nil {
				return
			}
			back()
			for door, open := range doors {
				w.within(door+" opens again", open)
			}
		})
	}
}

// TestSharedOnFileMovedAway: a file Bob shared on from Dan's folder is
// Dan's alone once Dan moves it out, and Cy's again once it is back.
func TestSharedOnFileMovedAway(t *testing.T) {
	w := newOnward(t)
	w.folder("/Out")
	w.share(w.d, "/Out", "user", w.bob, 17)
	w.share(w.b, "/Out/a.txt", "user", w.cy, 1)
	link := linkTo(t, w.b, "/Out/a.txt", 1)
	if st := w.status(w.c, "/a.txt"); st != 200 {
		t.Fatalf("before: %d", st)
	}
	must(t, w.d.do("POST", "/api/v1/files/move", map[string]string{"from": "/Out/a.txt", "to": "/private.txt"}), 200)
	must(t, w.d.put("/private.txt", "now private"), 200)
	w.within("Cy loses it", func() bool { return w.status(w.c, "/a.txt") == 404 })
	must(t, w.visitor.do("GET", "/api/v1/public/"+link, nil), 404)
	must(t, w.d.do("POST", "/api/v1/files/move", map[string]string{"from": "/private.txt", "to": "/Out/a.txt"}), 200)
	w.within("Cy has it again", func() bool { return w.status(w.c, "/a.txt") == 200 })
	must(t, w.visitor.do("GET", "/api/v1/public/"+link, nil), 200)
}

// TestSharedOnKeepsWhatIsLeft: Bob, who has the folder in two ways and
// loses the one that lets him edit, goes on lending what the other gives;
// and what Dan shares himself never changes.
func TestSharedOnKeepsWhatIsLeft(t *testing.T) {
	w := newOnward(t)
	w.folder("/Two")
	eve := w.e.user("eve", false, "user")
	ev := w.e.client()
	must(t, ev.signin("eve", pw), 200)
	w.share(w.d, "/Two", "user", eve.ID, 15)
	w.share(w.d, "/Two", "group", w.group("Editors", w.bob), 31)
	w.within("Bob has it", func() bool { return w.status(w.b, "/Two/a.txt") == 200 })
	w.share(w.b, "/Two", "user", w.cy, 15)
	w.share(w.d, "/Two", "user", w.bob, 17)
	must(t, w.c.put("/Two/by-cy.txt", "c"), 200)
	if err := w.e.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, w.bob, nil); err != nil {
		t.Fatal(err)
	}
	w.within("Cy may only read", func() bool { return w.c.put("/Two/by-cy.txt", "c2").status == http.StatusForbidden })
	if st := w.status(w.c, "/Two/a.txt"); st != 200 {
		t.Fatalf("Cy's reading: %d", st)
	}
	must(t, w.boss.do("PATCH", "/api/v1/admin/users/"+itoa(w.dan), map[string]any{"disabled": true}), 200)
	w.e.app.Files.Invalidate()
	must(t, ev.put("/Two/by-eve.txt", "e"), 200)
}

// TestSharedOnInACircle: shares that lead back to each other hold nothing
// up. Bob shares with Cy, Cy with a group Bob is in; when Dan's folder
// ends for Bob it ends for both.
func TestSharedOnInACircle(t *testing.T) {
	w := newOnward(t)
	w.folder("/Ring")
	w.share(w.d, "/Ring", "group", w.group("First", w.bob), 31)
	w.within("Bob has it", func() bool { return w.status(w.b, "/Ring/a.txt") == 200 })
	w.share(w.b, "/Ring", "user", w.cy, 31)
	second := w.group("Second", w.bob)
	w.share(w.c, "/Ring", "group", second, 31)
	if err := w.e.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, w.bob, []int64{second}); err != nil {
		t.Fatal(err)
	}
	w.within("Cy loses it", func() bool { return w.status(w.c, "/Ring/a.txt") == 404 })
	for _, p := range []string{"/Ring/a.txt", "/Ring (2)/a.txt"} {
		w.within("Bob loses "+p, func() bool { return w.status(w.b, p) == 404 })
	}
}

// TestSharedOnFromALibrary: a file of a space's library, shared by a
// member, is lent as long as they are in the space and may share there.
func TestSharedOnFromALibrary(t *testing.T) {
	w := newSpaceWorld(t)
	ctx := context.Background()
	stan, err := store.New(w.e.app.Pool).GetUserByUsername(ctx, "stan")
	if err != nil {
		t.Fatal(err)
	}
	lib := w.base + "/libraries/" + itoa(num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Plans"}), 201).body, "id"))
	must(t, w.owner.do("PUT", lib+"/content?path=/plan.txt", []byte("the plan")), 200)
	place := "/" + files.SpacePoint("lib:"+lib[strings.LastIndexByte(lib, '/')+1:]) + "/plan.txt"
	mayShare := func(on bool) {
		if _, err := w.e.app.Pool.Exec(ctx, `UPDATE spaces SET members_share = $2 WHERE id = $1`, w.space, on); err != nil {
			t.Fatal(err)
		}
	}
	reads := func(want int) {
		t.Helper()
		eventually(t, "the stranger's reading to answer "+itoa(int64(want)), 6*time.Second, func() bool {
			res, _ := w.stranger.raw("GET", "/api/v1/files/content?path=/plan.txt", nil, nil)
			return res.StatusCode == want
		})
	}
	mayShare(true)
	must(t, w.member.do("POST", "/api/v1/shares", map[string]any{"path": place, "type": "user", "withId": stan.ID, "permissions": 1}), 201)
	reads(200)
	mayShare(false)
	reads(404)
	mayShare(true)
	reads(200)
	must(t, w.member.do("DELETE", "/api/v1/teams/"+itoa(w.team)+"/members/"+itoa(w.memberID), nil), 204)
	reads(404)
}
