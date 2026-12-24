package httpapi_test

import (
	"fmt"
	"strings"
	"testing"

	"hearth/internal/db"
)

// A person is told of the tags they made and of those on files they can
// open, guests as well. Typing the name of another one works as for a new
// name, and no answer tells that it was there.
func TestTagsAreTheirPeoples(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	ben, gus := e.user("ben", false, "user"), e.user("gus", false, "guest")
	a, b, g := e.client(), e.client(), e.client()
	must(t, a.signin("ada", pw), 200)
	must(t, b.signin("ben", pw), 200)
	must(t, g.signin("gus", pw), 200)
	put := func(c *client, path string) {
		t.Helper()
		if r := c.do("PUT", "/api/v1/files/content?path="+q(path), []byte("x")); r.status >= 300 {
			t.Fatalf("%s: %d", path, r.status)
		}
	}
	tag := func(c *client, path, name string, on bool, status int) resp {
		t.Helper()
		return must(t, c.do("PUT", "/api/v1/files/tags", map[string]any{"path": path, "tag": name, "on": on}), status)
	}
	// "name:files" of every tag c is told of.
	tags := func(c *client) string {
		t.Helper()
		var out []string
		for _, x := range list(must(t, c.do("GET", "/api/v1/tags", nil), 200), "tags") {
			n, _ := obj(x)["files"].(float64)
			out = append(out, fmt.Sprintf("%v:%v", obj(x)["name"], n))
		}
		return strings.Join(out, " ")
	}
	want := func(c *client, who, tags_ string) {
		t.Helper()
		if got := tags(c); got != tags_ {
			t.Fatalf("%s is told of %q, want %q", who, got, tags_)
		}
	}
	for _, p := range []string{"/plan.txt", "/shared.txt"} {
		put(a, p)
	}
	secret := num(t, tag(a, "/plan.txt", "Redundancies", true, 200).body, "id")
	tag(a, "/shared.txt", "Redundancies", true, 200)
	tag(a, "/shared.txt", "Open", true, 200)
	must(t, a.do("POST", "/api/v1/tags", map[string]any{"name": "Spare"}), 201)
	want(a, "Ada", "Open:1 Redundancies:2 Spare:0")
	want(b, "Ben", "")
	want(g, "the guest", "")

	// Ben types the same name: like any new one, and his own file alone.
	put(b, "/mine.txt")
	tag(b, "/mine.txt", "Holidays", true, 200)
	same := tag(b, "/mine.txt", "redundancies", true, 200)
	if same.body["name"] != "redundancies" {
		t.Fatalf("the name came back as %v", same.body["name"])
	}
	want(b, "Ben", "Holidays:1 redundancies:1")
	if num(t, same.body, "id") != secret {
		t.Fatal("two tags of one name")
	}
	if r := must(t, b.do("GET", "/api/v1/tags/"+itoa(secret)+"/files", nil), 200); len(list(r, "items")) != 1 {
		t.Fatalf("Ben's files with it: %s", r.raw)
	}
	if m := must(t, b.do("POST", "/api/v1/tags", map[string]any{"name": "SPARE"}), 201); m.body["name"] != "SPARE" {
		t.Fatalf("made: %s", m.raw)
	}
	// Taking off a tag that is not on the file: the same for one that is
	// nowhere and one that is somebody's.
	tag(b, "/mine.txt", "Open", false, 404)
	tag(b, "/mine.txt", "Nowhere", false, 404)

	// A shared file shows its tags to whoever it is shared with.
	shareTo(t, a, map[string]any{"path": "/shared.txt", "type": "user", "withId": gus.ID, "permissions": 1})
	want(g, "the guest", "Open:1 Redundancies:1")
	shareTo(t, a, map[string]any{"path": "/shared.txt", "type": "user", "withId": ben.ID, "permissions": 1})
	want(b, "Ben", "Holidays:1 Open:1 redundancies:2 SPARE:0")
	want(a, "Ada", "Open:1 Redundancies:2 Spare:0")

	// Inside a shared folder too; not in one beside it of a longer name,
	// and a file seen by two shares once.
	for _, d := range []string{"/Plans", "/Plans/deep", "/Plans0", "/Plans-old"} {
		must(t, a.do("POST", "/api/v1/files/folder", map[string]string{"path": d}), 201)
		put(a, d+"/f.txt")
	}
	tag(a, "/Plans/f.txt", "In", true, 200)
	tag(a, "/Plans/deep/f.txt", "In", true, 200)
	tag(a, "/Plans0/f.txt", "Beside", true, 200)
	tag(a, "/Plans-old/f.txt", "Beside", true, 200)
	shareTo(t, a, map[string]any{"path": "/Plans", "type": "user", "withId": gus.ID, "permissions": 1})
	shareTo(t, a, map[string]any{"path": "/Plans/deep", "type": "user", "withId": gus.ID, "permissions": 1})
	want(g, "the guest", "In:2 Open:1 Redundancies:1")
}

// Tags made before their people were kept are seen on the files that
// carry them, and their numbers no longer tell that they are old.
func TestTagsFromBefore(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	ctx := t.Context()
	pool := e.app.Pool
	if _, err := pool.Exec(ctx, `INSERT INTO tags (name) VALUES ('Old one')`); err != nil {
		t.Fatal(err)
	}
	if got := list(must(t, c.do("GET", "/api/v1/tags", nil), 200), "tags"); len(got) != 0 {
		t.Fatalf("a tag nobody is known for: %v", got)
	}
	latest, err := db.LatestMigration()
	if err != nil || latest < 278 {
		t.Fatalf("latest migration %d, %v", latest, err)
	}
	var small int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tags WHERE id < 1000000`).Scan(&small); err != nil || small != 0 {
		t.Fatalf("%d tags with counted numbers, %v", small, err)
	}
}
