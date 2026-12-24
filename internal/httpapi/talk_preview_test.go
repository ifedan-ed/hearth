package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"hearth/internal/config"
)

// TestTalkLinkPreview: a member of a Standard chat gets the card of a
// page; the server never reads one for an Encrypted chat, a stranger or
// someone signed out; a page that gives nothing is an empty answer; a
// person has only so many a minute.
func TestTalkLinkPreview(t *testing.T) {
	var asked atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/hike" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Kinder Scout</title><meta name="description" content="A hill">`))
	}))
	defer site.Close()
	e := newEnv(t, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true}
		c.Files.LinkAllowPrivate = true
	})
	ada, ben, eve := newTalker(t, e, "ada"), newTalker(t, e, "ben"), newTalker(t, e, "eve")
	standard, encrypted := botRoom(t, ada, true, ben.p.User), botRoom(t, ada, false, ben.p.User)
	ask := func(c *client, room int64, path string) resp {
		return c.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/link-preview", room), map[string]any{"url": site.URL + path})
	}
	r := must(t, ask(ben.client, standard, "/hike"), 200)
	if r.body["title"] != "Kinder Scout" || r.body["text"] != "A hill" || r.body["site"] != "127.0.0.1" || r.body["picture"] != nil {
		t.Fatal(r.raw)
	}
	if r := must(t, ask(ben.client, standard, "/none"), 200); r.body["title"] != nil {
		t.Fatal(r.raw)
	}
	before := asked.Load()
	if r := ask(ada.client, encrypted, "/hike"); r.status != 409 || r.code() != "talk_not_standard" {
		t.Fatalf("an Encrypted chat: %d %s", r.status, r.raw)
	}
	if r := ask(eve.client, standard, "/hike"); r.status < 400 {
		t.Fatalf("a stranger: %d", r.status)
	}
	if r := ask(e.client(), standard, "/hike"); r.status != 401 {
		t.Fatalf("signed out: %d", r.status)
	}
	if asked.Load() != before {
		t.Fatal("the page was read for someone refused")
	}
	busy := false
	for range 25 {
		if r := ask(ada.client, standard, "/hike"); r.status == 429 {
			busy = true
			break
		}
	}
	if !busy {
		t.Fatal("no limit")
	}
	// Another person's are their own.
	must(t, ask(ben.client, standard, "/hike"), 200)
}
