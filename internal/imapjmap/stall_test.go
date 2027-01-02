package imapjmap

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/jmap"
)

// A server that greets and then stops answering holds nobody: the sign-in
// ends at its time limit, or with the request that asked for it.
func TestSignInStalled(t *testing.T) {
	addr := scripted(t, nil, func(_, cmd string) string {
		if strings.HasPrefix(cmd, "LOGIN") {
			return "* OK a moment\r\n" // and never the answer
		}
		return ""
	})
	for name, c := range map[string]struct{ limit, request time.Duration }{
		"its own limit": {300 * time.Millisecond, time.Minute}, "the request's end": {time.Minute, 300 * time.Millisecond},
	} {
		conn := openTest(t, addr, "", "", "ann@example.org", "pass")
		conn.cfg.Timeout = c.limit
		ctx, cancel := context.WithTimeout(t.Context(), c.request)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := conn.dialIMAP(ctx, nil)
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: signed in", name)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("%s: still waiting", name)
		}
	}
}

// A server that keeps every folder under INBOX: Sent is found there by its
// name, and a folder of Hearth's own is made where the server takes it.
func TestFoldersUnderInbox(t *testing.T) {
	var mu sync.Mutex
	folders := []string{"INBOX", "INBOX.Sent", "INBOX.Drafts"}
	c := openTest(t, scripted(t, nil, func(tag, cmd string) string {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case cmd == "CAPABILITY":
			return "* CAPABILITY IMAP4rev1 UIDPLUS NAMESPACE\r\n" + tag + " OK done\r\n"
		case cmd == "NAMESPACE":
			return "* NAMESPACE ((\"INBOX.\" \".\")) NIL NIL\r\n" + tag + " OK done\r\n"
		case strings.HasPrefix(cmd, "LIST"):
			out := ""
			for _, f := range folders {
				out += "* LIST () \".\" " + f + "\r\n"
			}
			return out + tag + " OK done\r\n"
		case strings.HasPrefix(cmd, "CREATE "):
			name := strings.Trim(strings.Fields(cmd)[1], "\"")
			if !strings.HasPrefix(name, "INBOX.") {
				return tag + " NO invalid mailbox name\r\n"
			}
			folders = append(folders, name)
		}
		return ""
	}), "", "", "ann@example.org", "pass")
	if r := roles(t, c); r["sent"] != folderID("INBOX.Sent") || r["drafts"] != folderID("INBOX.Drafts") {
		t.Fatalf("roles %v", r)
	}
	res := get[jmap.SetResult](t, run(t, c, jmap.Call("Mailbox/set", map[string]any{"accountId": c.account,
		"create": map[string]any{"n": map[string]any{"name": "Snoozed", "parentId": nil}}}, "s")), "s")
	if len(res.NotCreated) != 0 || c.acct.folders[folderID("INBOX.Snoozed")] == nil {
		t.Fatalf("made %+v", res)
	}
}

// Mail in a folder made since the first list is told as new, and goes from
// the log with the folder.
func TestFolderMadeLater(t *testing.T) {
	addr := memIMAP(t)
	c := openTest(t, addr, "", "", "ann@example.org", "pass")
	roles(t, c)
	type changes struct {
		NewState, State    string
		Created, Destroyed []string
	}
	state := get[changes](t, run(t, c, jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": []string{}}, "g")), "g").State
	since := func() changes {
		t.Helper()
		ch := get[changes](t, run(t, c, jmap.Call("Email/changes", map[string]any{"accountId": c.account, "sinceState": state}, "c")), "c")
		state = ch.NewState
		return ch
	}
	run(t, c, jmap.Call("Mailbox/set", map[string]any{"accountId": c.account, "create": map[string]any{"n": map[string]any{"name": "Clients"}}}, "s"))
	up, _ := c.Upload(t.Context(), c.account, "application/pdf", strings.NewReader("%PDF-1.7 report"))
	run(t, c, jmap.Call("Email/set", map[string]any{"accountId": c.account, "create": map[string]any{"d": draftOf(folderID("Clients"), up.BlobID)}}, "s"))
	made := since().Created
	if len(made) != 1 {
		t.Fatalf("created %v", made)
	}
	other := rawClient(t, addr, "ann@example.org", "pass")
	if err := other.Delete("Clients").Wait(); err != nil {
		t.Fatal(err)
	}
	if err := c.lock(t.Context()); err != nil {
		t.Fatal(err)
	}
	err := c.listFolders(t.Context(), true)
	c.unlock()
	if gone := since().Destroyed; err != nil || len(gone) != 1 || gone[0] != made[0] {
		t.Fatalf("destroyed %v, %v", gone, err)
	}
}
