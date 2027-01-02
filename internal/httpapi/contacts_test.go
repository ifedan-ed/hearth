package httpapi_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"strings"
	"testing"
)

// The contacts API end to end: a card made, edited, photographed,
// grouped, exported; someone else sees nothing of it.
func TestContactsAPI(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	e.user("bob", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	books := must(t, a.do("GET", "/api/v1/pim/collections?kind=addressbook", nil), 200)
	book := int64(books.body["collections"].([]any)[0].(map[string]any)["id"].(float64))

	c := must(t, a.do("POST", "/api/v1/contacts", map[string]any{"book": book, "contact": map[string]any{
		"name": map[string]any{"given": "Grace", "family": "Hopper"}, "emails": []map[string]string{{"type": "work", "value": "grace@navy.example"}},
		"groups": []string{"Navy"}}}), 201)
	uri, etag := c.body["uri"].(string), c.body["etag"].(string)
	path := "/api/v1/contacts/" + itoa(book) + "/" + url.PathEscape(uri)
	got := must(t, a.do("GET", path, nil), 200)
	if got.body["fn"] != "Grace Hopper" {
		t.Fatal(got.raw)
	}
	contact := got.body
	contact["title"] = "Admiral"
	must(t, a.do("PUT", path, map[string]any{"etag": "stale", "contact": contact}), 412)
	up := must(t, a.do("PUT", path, map[string]any{"etag": etag, "contact": contact}), 200)
	if up.body["title"] != "Admiral" {
		t.Fatal(up.raw)
	}

	// A photo: any picture, stored square; served small and cached.
	img := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for x := 0; x < 300; x++ {
		for y := 0; y < 200; y++ {
			img.Set(x, y, color.RGBA{200, 80, 20, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	ph := must(t, a.do("PUT", path+"/photo", buf.Bytes()), 200)
	if ph.body["hasPhoto"] != true {
		t.Fatal(ph.raw)
	}
	must(t, a.do("PUT", path+"/photo", []byte("not a picture")), 422)
	small := must(t, a.do("GET", path+"/photo?size=64&v="+ph.body["etag"].(string), nil), 200)
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(small.raw)); err != nil || cfg.Width != 64 || cfg.Height != 64 {
		t.Fatalf("%v %+v", err, cfg)
	}

	// Groups, search, export.
	gs := must(t, a.do("GET", "/api/v1/contacts/groups", nil), 200)
	if len(gs.body["groups"].([]any)) != 1 {
		t.Fatal(gs.raw)
	}
	must(t, a.do("POST", "/api/v1/contacts/groups/rename", map[string]any{"from": "Navy", "to": "US Navy"}), 200)
	l := must(t, a.do("GET", "/api/v1/contacts?q=navy.example&group=US%20Navy", nil), 200)
	if len(l.body["contacts"].([]any)) != 1 {
		t.Fatal(l.raw)
	}
	ex := must(t, a.do("GET", "/api/v1/contacts/export?book="+itoa(book), nil), 200)
	if !strings.Contains(string(ex.raw), "FN:Grace Hopper") || !strings.Contains(string(ex.raw), "CATEGORIES:US Navy") {
		t.Fatal(ex.raw)
	}
	imp := must(t, a.do("POST", "/api/v1/contacts/import?book="+itoa(book), []byte(strings.ReplaceAll(string(ex.raw), "Admiral", "Rear Admiral"))), 200)
	if imp.body["updated"].(float64) != 1 {
		t.Fatal(imp.raw)
	}

	// Bob sees none of it.
	b := e.client()
	must(t, b.signin("bob", pw), 200)
	must(t, b.do("GET", path, nil), 404)
	must(t, b.do("GET", "/api/v1/contacts/export?book="+itoa(book), nil), 404)
	must(t, b.do("DELETE", path, nil), 404)
	must(t, a.do("DELETE", path, nil), 204)
}

// The tasks API: lists, a subtask, completing both at once.
// A list hidden from views is left out unless it is asked for too: opened
// by itself it must show what it holds.
func TestHiddenListsAskedFor(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	first := func(path, key string) int64 {
		return int64(must(t, a.do("GET", path, nil), 200).body[key].([]any)[0].(map[string]any)["id"].(float64))
	}
	list, book := first("/api/v1/tasks/lists", "lists"), first("/api/v1/pim/collections?kind=addressbook", "collections")
	must(t, a.do("POST", "/api/v1/tasks", map[string]any{"list": list, "task": map[string]any{"summary": "Trip"}}), 201)
	must(t, a.do("POST", "/api/v1/contacts", map[string]any{"book": book, "contact": map[string]any{"name": map[string]any{"given": "Grace"}}}), 201)
	for _, id := range []int64{list, book} {
		must(t, a.do("PATCH", "/api/v1/pim/collections/"+itoa(id), map[string]any{"name": "Hidden", "hidden": true}), 200)
	}
	for path, want := range map[string]int{"/tasks": 0, "/tasks?lists=all": 1, "/contacts": 0, "/contacts?books=all": 1} {
		key, _, _ := strings.Cut(path[1:], "?")
		got, _ := must(t, a.do("GET", "/api/v1"+path, nil), 200).body[key].([]any)
		if len(got) != want {
			t.Errorf("%s: %d, want %d", path, len(got), want)
		}
	}
}

func TestTasksAPI(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	lists := must(t, a.do("GET", "/api/v1/tasks/lists", nil), 200)
	list := int64(lists.body["lists"].([]any)[0].(map[string]any)["id"].(float64))
	p := must(t, a.do("POST", "/api/v1/tasks", map[string]any{"list": list, "task": map[string]any{"summary": "Trip", "due": "2026-12-20", "priority": 1}}), 201)
	must(t, a.do("POST", "/api/v1/tasks", map[string]any{"list": list, "task": map[string]any{"summary": "Passport", "parent": p.body["uid"]}}), 201)
	must(t, a.do("POST", "/api/v1/tasks", map[string]any{"list": list, "task": map[string]any{"summary": " "}}), 422)
	path := "/api/v1/tasks/" + itoa(list) + "/" + url.PathEscape(p.body["uri"].(string))
	must(t, a.do("PATCH", path, map[string]any{"task": map[string]any{"due": "tomorrow"}}), 422)
	done := must(t, a.do("POST", path+"/complete", map[string]any{"done": true, "children": true}), 200)
	if len(done.body["tasks"].([]any)) != 2 {
		t.Fatal(done.raw)
	}
	all := must(t, a.do("GET", "/api/v1/tasks", nil), 200)
	for _, x := range all.body["tasks"].([]any) {
		if x.(map[string]any)["status"] != "COMPLETED" {
			t.Fatal(all.raw)
		}
	}
}
