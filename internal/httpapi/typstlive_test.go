package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/files"
	"hearth/internal/quota"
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

// A file saved with Windows line ends is edited like any other: the
// changes count a line end as one character, as the editor does, and the
// file is written with the editor's line ends. So is a session begun when
// the text still had the file's. Opened and not changed, it stays as it is.
func TestTypstLiveWindowsLineEnds(t *testing.T) {
	e := newEnv(t)
	ann := e.user("ann", false, "")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	u := files.User{ID: ann.ID, Username: "ann"}
	const file = "= Title\r\nHello\r\n"
	for _, old := range []bool{false, true} {
		path := fmt.Sprintf("/crlf %v.typ", old)
		id := put(t, c, path, file)
		base := fmt.Sprintf("/api/v1/typst/live/%d", id)
		read := func() string {
			return string(must(t, c.do("GET", "/api/v1/files/content?path="+url.QueryEscape(path), nil), 200).raw)
		}
		must(t, c.do("POST", base+"/join", map[string]any{"clientId": "A"}), 200)
		if old {
			if _, err := e.app.Pool.Exec(t.Context(), "UPDATE typst_live SET text = $2, base_text = $2 WHERE file_id = $1", id, file); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.app.TypstLive.Flush(t.Context(), u, id); err != nil {
			t.Fatal(err)
		}
		if got := read(); got != file {
			t.Fatalf("not edited, yet written: %q", got)
		}
		s := must(t, c.do("POST", base+"/join", map[string]any{"clientId": "A"}), 200).body
		if s["text"] != "= Title\nHello\n" {
			t.Fatalf("join: %q", s["text"])
		}
		// " world" after Hello: 13 characters before it, one after.
		must(t, c.do("POST", base+"/push", map[string]any{"clientId": "A", "epoch": s["epoch"], "version": s["version"],
			"changes": []json.RawMessage{json.RawMessage(`[13,[0," world"],1]`)}}), 200)
		if err := e.app.TypstLive.Flush(t.Context(), u, id); err != nil {
			t.Fatal(err)
		}
		if got := read(); got != "= Title\nHello world\n" {
			t.Fatalf("written: %q", got)
		}
	}
}

// Someone who may only read the document ends no session and loses nobody's
// typing: not by exporting it, leaving it, or naming another's editor. Nor
// does someone it is no longer shared with. What was typed is written once
// someone who may change the file opens it. (No jobs run here: a flush that
// waits stands for one not run yet.)
func TestTypstLiveReadersEndNothing(t *testing.T) {
	e := newEnv(t)
	ann, bob := e.user("ann", false, ""), e.user("bob", false, "")
	c, bc := e.client(), e.client()
	must(t, c.signin("ann", pw), 200)
	must(t, bc.signin("bob", pw), 200)
	id := put(t, c, "/a.typ", "Hello\n")
	share := shareTo(t, c, map[string]any{"path": "/a.typ", "type": "user", "withId": bob.ID, "permissions": 1})
	base := fmt.Sprintf("/api/v1/typst/live/%d", id)
	at := func(c *client, what string, body map[string]any, want int) map[string]any {
		t.Helper()
		return must(t, c.do("POST", base+"/"+what, body), want).body
	}
	s := at(c, "join", map[string]any{"clientId": "A"}, 200)
	at(bc, "join", map[string]any{"clientId": "B"}, 200)
	at(c, "push", map[string]any{"clientId": "A", "epoch": s["epoch"], "version": 0, "changes": []json.RawMessage{json.RawMessage(`[5,[0," world"],1]`)}}, 200)

	// Ann's editor is not Bob's to close.
	at(bc, "leave", map[string]any{"clientId": "A"}, 204)
	if eds := at(bc, "presence", map[string]any{"clientId": "B", "version": 1}, 200)["editors"].([]any); len(eds) != 2 {
		t.Fatalf("bob closed ann's editor: %v", eds)
	}
	at(c, "leave", map[string]any{"clientId": "A"}, 204)
	at(bc, "leave", map[string]any{"clientId": "B"}, 204)
	kept := func(after string) {
		t.Helper()
		var text string
		if err := e.app.Pool.QueryRow(t.Context(), "SELECT text FROM typst_live WHERE file_id = $1", id).Scan(&text); err != nil || text != "Hello world\n" {
			t.Fatalf("%s: the session holds %q (%v)", after, text, err)
		}
	}
	kept("bob left last")
	b := files.User{ID: bob.ID, Username: "bob"}
	if err := e.app.TypstLive.Flush(t.Context(), b, id); err != nil {
		t.Fatal(err)
	}
	kept("bob exported it")
	must(t, c.do("DELETE", "/api/v1/shares/"+itoa(num(t, share.body, "id")), nil), 204)
	if err := e.app.TypstLive.Flush(t.Context(), b, id); err != nil {
		t.Fatal(err)
	}
	kept("it was no longer shared with bob")

	if s := at(c, "join", map[string]any{"clientId": "C"}, 200); s["text"] != "Hello world\n" {
		t.Fatalf("ann opens it again: %v", s)
	}
	if got := string(e.readFile(files.User{ID: ann.ID, Username: "ann"}, "/a.typ")); got != "Hello world\n" {
		t.Fatalf("the file: %q", got)
	}
}

// A file the server cannot write (no room left) is said to its editors,
// and written once it can be, with nobody typing again.
func TestTypstLiveSaysAFileNotWritten(t *testing.T) {
	e := newEnv(t)
	ann := e.user("ann", false, "")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	id := put(t, c, "/a.typ", "Hello\n")
	e.runJobs()
	u := files.User{ID: ann.ID, Username: "ann"}
	sub := e.app.Hub.Subscribe(ann.ID, "tab")
	t.Cleanup(func() { e.app.Hub.Unsubscribe(sub) })
	hear := func(typ string) map[string]any {
		t.Helper()
		end := time.After(30 * time.Second)
		for {
			select {
			case ev := <-sub.C:
				if ev.Type != typ {
					continue
				}
				var d map[string]any
				if err := json.Unmarshal(ev.Data, &d); err != nil {
					t.Fatal(err)
				}
				return d
			case <-end:
				t.Fatalf("no %s", typ)
			}
		}
	}
	room := func(n int64) {
		t.Helper()
		if err := e.app.Files.SetUserQuota(t.Context(), audit.Actor{Name: "test"}, ann.ID, n); err != nil {
			t.Fatal(err)
		}
	}
	s, err := e.app.TypstLive.Join(t.Context(), u, "ann", "tab", "A", id)
	if err != nil {
		t.Fatal(err)
	}
	room(1)
	if _, err := e.app.TypstLive.Push(t.Context(), u, "tab", "A", id, s.Epoch, s.Version, []json.RawMessage{json.RawMessage(`[5,[0," world"],1]`)}); err != nil {
		t.Fatal(err)
	}
	if d := hear("typst.unsaved"); int64(d["file"].(float64)) != id || d["message"] != files.ErrQuota.Message {
		t.Fatalf("told %v", d)
	}
	room(quota.OwnNoLimit)
	hear("typst.saved")
	if got := string(e.readFile(u, "/a.typ")); got != "Hello world\n" {
		t.Fatalf("the file: %q", got)
	}
}

// A session nobody is in any more (a closed tab) is not what the next
// editor gets: they start from the file as it is now, with what the
// session held unwritten merged in.
func TestTypstLiveOpensTheFileAsItIs(t *testing.T) {
	e := newEnv(t)
	e.user("ann", false, "")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	id := put(t, c, "/a.typ", "One\nMiddle\nTwo\n")
	base := fmt.Sprintf("/api/v1/typst/live/%d", id)
	open := func() map[string]any {
		t.Helper()
		return must(t, c.do("POST", base+"/join", map[string]any{"clientId": "A"}), 200).body
	}
	// Left with no job to end the session, as a closed tab leaves it.
	leave := func() { must(t, c.do("POST", base+"/leave", map[string]any{"clientId": "A"}), 204) }

	open()
	leave()
	put(t, c, "/a.typ", "One, changed elsewhere\nMiddle\nTwo\n")
	s := open()
	if s["text"] != "One, changed elsewhere\nMiddle\nTwo\n" {
		t.Fatalf("opened after a change elsewhere: %q", s["text"])
	}
	n := len("One, changed elsewhere\nMiddle\nTwo")
	must(t, c.do("POST", base+"/push", map[string]any{"clientId": "A", "epoch": s["epoch"], "version": s["version"],
		"changes": []json.RawMessage{json.RawMessage(fmt.Sprintf(`[%d,[0," and a half"],1]`, n))}}), 200)
	leave()
	put(t, c, "/a.typ", "One, changed again\nMiddle\nTwo\n")
	if s := open(); s["text"] != "One, changed again\nMiddle\nTwo and a half\n" {
		t.Fatalf("opened with typing not written yet: %q", s["text"])
	}
}

// A change made outside is merged once, however often the write after it
// fails.
func TestTypstLiveMergesOnce(t *testing.T) {
	e := newEnv(t)
	ann := e.user("ann", false, "")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	id := put(t, c, "/a.typ", "Hello\n")
	u := files.User{ID: ann.ID, Username: "ann"}
	s, err := e.app.TypstLive.Join(t.Context(), u, "ann", "tab", "A", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.TypstLive.Push(t.Context(), u, "tab", "A", id, s.Epoch, s.Version, []json.RawMessage{json.RawMessage(`[5,[0," world"],1]`)}); err != nil {
		t.Fatal(err)
	}
	put(t, c, "/a.typ", "Hello there\n")
	room := func(n int64) {
		t.Helper()
		if err := e.app.Files.SetUserQuota(t.Context(), audit.Actor{Name: "test"}, ann.ID, n); err != nil {
			t.Fatal(err)
		}
	}
	room(1)
	for range 3 {
		if err := e.app.TypstLive.Flush(t.Context(), u, id); err == nil {
			t.Fatal("written with no room")
		}
	}
	room(quota.OwnNoLimit)
	if err := e.app.TypstLive.Flush(t.Context(), u, id); err != nil {
		t.Fatal(err)
	}
	if got := string(e.readFile(u, "/a.typ")); got != "Hello world\nHello there\n" {
		t.Fatalf("the file: %q", got)
	}
}
