package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"hearth/internal/files"
)

// TestTypstLiveCoEditing: the server side of co-editing a .typ file
// (internal/typstlive). Two editors: a change made against an old version
// is refused (live_behind) until the editor has fetched and rebased; the
// file is written by the server as a new version; an edit made outside
// the editor meanwhile is merged, not lost, and reaches the editors as a
// change; when everyone has left the session ends, a tab from the old
// epoch is refused and its text merged by rejoin; someone without access
// gets nothing.
func TestTypstLiveCoEditing(t *testing.T) {
	e := newEnv(t)
	ann := e.user("ann", false, "")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/T"}), 201)
	id := put(t, c, "/T/a.typ", "= Title\nHello\n")
	base := fmt.Sprintf("/api/v1/typst/live/%d", id)
	join := func(client string) map[string]any {
		return must(t, c.do("POST", base+"/join", map[string]any{"clientId": client}), 200).body
	}
	push := func(client, epoch string, version int, changes ...string) resp {
		raw := make([]json.RawMessage, len(changes))
		for i, ch := range changes {
			raw[i] = json.RawMessage(ch)
		}
		return c.do("POST", base+"/push", map[string]any{"clientId": client, "epoch": epoch, "version": version, "changes": raw})
	}
	a := join("A")
	b := join("B")
	epoch := a["epoch"].(string)
	if a["text"] != "= Title\nHello\n" || a["version"].(float64) != 0 || b["epoch"] != epoch {
		t.Fatalf("join: %v %v", a, b)
	}
	// A types " world" after Hello (UTF-16 positions: "= Title\n" is 8).
	if v := must(t, push("A", epoch, 0, `[13,[0," world"],1]`), 200).body["version"].(float64); v != 1 {
		t.Fatalf("version %v", v)
	}
	// B's change against version 0 is refused until it catches up.
	if r := push("B", epoch, 0, `[0,[0,"// note"," "],14]`); r.status != 409 || r.code() != "live_behind" {
		t.Fatalf("stale push: %d %s", r.status, r.raw)
	}
	ups := must(t, c.do("GET", fmt.Sprintf("%s/updates?epoch=%s&after=0", base, epoch), nil), 200).body["updates"].([]any)
	if len(ups) != 1 || ups[0].(map[string]any)["clientId"] != "A" {
		t.Fatalf("updates %v", ups)
	}
	// Rebased over A's change (the document is 6 longer), it is taken.
	must(t, push("B", epoch, 1, `[0,[0,"// note",""],20]`), 200)
	// A change that does not fit the document is refused.
	if r := push("A", epoch, 2, `[3]`); r.status != 422 {
		t.Fatalf("bad change: %d", r.status)
	}

	u := files.User{ID: ann.ID, Username: "ann"}
	ctx := context.Background()
	if err := e.app.TypstLive.Flush(ctx, u, id); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		return string(must(t, c.do("GET", "/api/v1/files/content?path="+url.QueryEscape("/T/a.typ"), nil), 200).raw)
	}
	want := "// note\n= Title\nHello world\n"
	if got := read(); got != want {
		t.Fatalf("file %q, want %q", got, want)
	}

	// Outside the editor: a line added at the end (WebDAV, a sync client)
	// while A types at the top; the flush merges both.
	put(t, c, "/T/a.typ", want+"Outside.\n")
	must(t, push("A", epoch, 2, `[0,[0,"#set page(paper: \"a5\")",""],28]`), 200)
	if err := e.app.TypstLive.Flush(ctx, u, id); err != nil {
		t.Fatal(err)
	}
	merged := "#set page(paper: \"a5\")\n// note\n= Title\nHello world\nOutside.\n"
	if got := read(); got != merged {
		t.Fatalf("merged file %q", got)
	}
	ups = must(t, c.do("GET", fmt.Sprintf("%s/updates?epoch=%s&after=3", base, epoch), nil), 200).body["updates"].([]any)
	if len(ups) != 1 || ups[0].(map[string]any)["clientId"] != "server-merge" {
		t.Fatalf("the merge did not reach the editors: %v", ups)
	}
	vs := must(t, c.do("GET", "/api/v1/files/versions?path="+url.QueryEscape("/T/a.typ"), nil), 200).body["versions"].([]any)
	// Earlier content is kept as versions (writes seconds apart are
	// thinned to one, as Files does).
	if len(vs) < 1 {
		t.Fatalf("versions %d", len(vs))
	}

	// Carets: B says where it is, A sees it.
	must(t, c.do("POST", base+"/presence", map[string]any{"clientId": "B", "version": 4, "sel": map[string]int{"anchor": 3, "head": 7}}), 200)
	eds := must(t, c.do("POST", base+"/presence", map[string]any{"clientId": "A", "version": 4}), 200).body["editors"].([]any)
	found := false
	for _, ed := range eds {
		m := ed.(map[string]any)
		if m["clientId"] == "B" && m["sel"] != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("editors %v", eds)
	}

	// Everyone leaves: the file is written and the session ends.
	must(t, c.do("POST", base+"/leave", map[string]any{"clientId": "A"}), 204)
	must(t, c.do("POST", base+"/leave", map[string]any{"clientId": "B"}), 204)
	if err := e.app.TypstLive.Flush(ctx, u, id); err != nil {
		t.Fatal(err)
	}
	if r := push("A", epoch, 5); r.status != 409 || r.code() != "live_epoch" {
		t.Fatalf("old epoch: %d %s", r.status, r.raw)
	}
	// A tab that was offline the whole time comes back with its text.
	re := must(t, c.do("POST", base+"/rejoin", map[string]any{"clientId": "C", "base": merged, "text": strings.Replace(merged, "Hello world", "Hello offline world", 1)}), 200).body
	if re["epoch"] == epoch || !strings.Contains(re["text"].(string), "Hello offline world") || !strings.Contains(re["text"].(string), "Outside.") {
		t.Fatalf("rejoin %v", re)
	}

	// Someone with no access to the file gets nothing.
	e.user("bob", false, "")
	bc := e.client()
	must(t, bc.signin("bob", pw), 200)
	if r := bc.do("POST", base+"/join", map[string]any{"clientId": "X"}); r.status != 404 {
		t.Fatalf("bob joined: %d", r.status)
	}
}
