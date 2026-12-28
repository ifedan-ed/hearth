package httpapi_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/events"
	"hearth/internal/office"
)

// mentionSubjects are one's notifications of a mention, newest first, as
// "subject link".
func mentionSubjects(t *testing.T, c *client) []string {
	t.Helper()
	var out []string
	r := must(t, c.do("GET", "/api/v1/notifications", nil), 200)
	for _, x := range r.body["items"].([]any) {
		n := x.(map[string]any)
		if n["kind"] == "mention" {
			out = append(out, fmt.Sprint(n["subject"], " ", n["link"]))
		}
	}
	return out
}

// TestOfficeMentions: a comment's mention tells those who can open the
// document, names those who cannot and tells them nothing, and takes
// nothing the page says for granted.
func TestOfficeMentions(t *testing.T) {
	o := newOfficeEnv(t, false)
	ids := map[string]int64{}
	cs := map[string]*client{}
	for _, name := range []string{"alice", "bob", "carol", "dave", "erin@work", "gus"} {
		kind := "user"
		if name == "gus" {
			kind = "guest"
		}
		ids[name] = o.user(name, false, kind).ID
		cs[name] = o.client()
		must(t, cs[name].signin(name, pw), 200)
	}
	o.setProfile("bob", "Bob Barker", "bob@mail.example")
	o.setProfile("dave", "Dave Drew", "dave@mail.example")
	al := cs["alice"]
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	id := upload(t, al, "/Team/plan.docx", "plan")
	secret := upload(t, al, "/secret.docx", "secret")
	shareTo(t, al, map[string]any{"path": "/Team", "type": "user", "withId": ids["bob"], "permissions": 3})
	shareTo(t, al, map[string]any{"path": "/Team", "type": "user", "withId": ids["carol"], "permissions": 1})
	shareTo(t, al, map[string]any{"path": "/Team", "type": "user", "withId": ids["erin@work"], "permissions": 1})
	shareTo(t, al, map[string]any{"path": "/Team", "type": "user", "withId": ids["gus"], "permissions": 3})

	type person struct {
		Name, Address string
		HasAccess     bool
	}
	people := func(c *client, file int64, query string) []person {
		t.Helper()
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/office/files/%d/people?q=%s", file, q(query)), nil), 200)
		var out struct{ People []person }
		if err := json.Unmarshal(r.raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.People
	}
	names := func(list []person, access bool) []string {
		out := []string{}
		for _, p := range list {
			if p.HasAccess == access {
				out = append(out, p.Name)
			}
		}
		slices.Sort(out)
		return out
	}

	// Just @: those who can open it, the person apart, and nobody else.
	list := people(al, id, "")
	if got := names(list, true); !slices.Equal(got, []string{"Bob Barker", "carol", "erin@work", "gus"}) || len(names(list, false)) != 0 {
		t.Fatalf("offered after @: %+v", list)
	}
	// A name finds others too, after them, and nobody's mail address.
	list = people(al, id, "d")
	if got := names(list, false); !slices.Equal(got, []string{"Dave Drew"}) || !list[0].HasAccess && len(list) > 1 {
		t.Fatalf("offered after @d: %+v", list)
	}
	address := map[string]string{}
	for _, p := range append(people(al, id, ""), list...) {
		address[p.Name] = p.Address
		if strings.Contains(p.Address, "mail.example") {
			t.Fatalf("a mail address was handed out: %+v", p)
		}
	}
	// A guest is offered those who can open it and nobody else.
	if list := people(cs["gus"], id, "d"); len(names(list, false)) != 0 {
		t.Fatalf("offered to a guest: %+v", list)
	}

	const comment = "{5E8A1F00-1B2C-4D3E-9F00-ABCDEF012345}"
	mention := func(c *client, file int64, comment string, to ...string) resp {
		t.Helper()
		return c.do("POST", fmt.Sprintf("/api/v1/office/files/%d/mentions", file), map[string]any{"addresses": to, "comment": comment})
	}
	r := must(t, mention(al, id, comment, address["Bob Barker"], address["Bob Barker"], address["erin@work"], address["Dave Drew"], "nobody@hearth.local", "alice@hearth.local"), 200)
	if fmt.Sprint(r.body["noAccess"]) != "[Dave Drew]" || r.body["canShare"] != true {
		t.Fatalf("answer: %s", r.raw)
	}
	want := fmt.Sprintf("alice mentioned you in plan.docx /office/%d?comment=%%7B5E8A1F00-1B2C-4D3E-9F00-ABCDEF012345%%7D", id)
	for _, who := range []string{"bob", "erin@work"} {
		if got := mentionSubjects(t, cs[who]); !slices.Equal(got, []string{want}) {
			t.Fatalf("%s was told %q, want %q once", who, got, want)
		}
	}
	for _, who := range []string{"alice", "carol", "dave", "gus"} {
		if got := mentionSubjects(t, cs[who]); len(got) != 0 {
			t.Fatalf("%s was told %q", who, got)
		}
	}

	// A mail address typed by hand finds its owner; forged and broken ones
	// find nobody.
	must(t, mention(al, id, "0a1b2c3d", "bob@mail.example", "%zz@hearth.local", "' OR 1=1 --", fmt.Sprint(ids["carol"])), 200)
	if got := mentionSubjects(t, cs["bob"]); len(got) != 2 || !strings.HasSuffix(got[0], "?comment=0a1b2c3d") {
		t.Fatalf("bob by his mail address: %q", got)
	}
	if got := mentionSubjects(t, cs["carol"]); len(got) != 0 {
		t.Fatalf("carol by a forged address: %q", got)
	}
	// The link goes nowhere but to a comment.
	for _, bad := range []string{"", "x&view=1", "../../admin", "{" + strings.Repeat("A", 60)} {
		if r := mention(al, id, bad, address["Bob Barker"]); r.status != 422 && r.status != 400 {
			t.Fatalf("comment %q: %d %s", bad, r.status, r.raw)
		}
	}

	// Who may only read cannot comment, so tells and finds nobody; who has
	// no access, or names another file, still less.
	if r := mention(cs["carol"], id, comment, "bob@hearth.local"); r.status != 403 {
		t.Fatalf("a reader's mention: %d %s", r.status, r.raw)
	}
	if r := cs["carol"].do("GET", fmt.Sprintf("/api/v1/office/files/%d/people?q=b", id), nil); r.status != 403 {
		t.Fatalf("a reader's search: %d %s", r.status, r.raw)
	}
	if r := mention(cs["dave"], id, comment, "bob@hearth.local"); r.status != 404 {
		t.Fatalf("a stranger's mention: %d %s", r.status, r.raw)
	}
	if r := mention(cs["bob"], secret, comment, "alice@hearth.local"); r.status != 404 {
		t.Fatalf("a mention in a file not shared: %d %s", r.status, r.raw)
	}
	if got := mentionSubjects(t, cs["bob"]); len(got) != 2 {
		t.Fatalf("bob after refused mentions: %q", got)
	}

	// Whoever was given the right to edit alone cannot share; a guest is
	// told of nobody by name.
	if r := must(t, mention(cs["bob"], id, comment, "dave@hearth.local"), 200); r.body["canShare"] != false {
		t.Fatalf("bob may share: %s", r.raw)
	}
	r = must(t, mention(cs["gus"], id, comment, "dave@hearth.local", "alice@hearth.local"), 200)
	if fmt.Sprint(r.body["noAccess"]) != "[dave@hearth.local]" || r.body["canShare"] != false {
		t.Fatalf("a guest's mention: %s", r.raw)
	}
	if got := mentionSubjects(t, al); len(got) != 1 || !strings.HasPrefix(got[0], "gus mentioned you in plan.docx") {
		t.Fatalf("alice by the guest: %q", got)
	}
}

// TestOfficeMentionsOffered: the engine is told to ask for people for a
// signed-in person, not for a link's visitor, and opens at a comment.
func TestOfficeMentionsOffered(t *testing.T) {
	o := newOfficeEnv(t, false)
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/plan.docx", "plan")
	token, _ := o.open(t, al, id, "edit")
	info := wantStatus(t, "CheckFileInfo", o.wopi(t, "GET", id, "", token, nil, nil), 200).json()
	if info["UserMentionPostMessage"] != true {
		t.Fatalf("not offered: %v", info["UserMentionPostMessage"])
	}
	r := must(t, al.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": "edit", "at": map[string]string{"type": "comment", "data": "0a1b2c3d"}}), 200)
	if a := r.body["action"].(string); !strings.Contains(a, "actionlink="+q(`{"action":{"type":"comment","data":"0a1b2c3d"}}`)) {
		t.Fatalf("the engine's address: %s", a)
	}
	if cfg := r.body["fields"].(map[string]any)["docs_api_config"].(string); !strings.Contains(cfg, `"mentionShare":false`) {
		t.Fatalf("a mention would seem to share: %s", cfg)
	}

	link := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/plan.docx", "type": "link", "permissions": 3}), 201)
	v := o.client()
	r = must(t, v.do("POST", "/api/v1/public/"+link.body["token"].(string)+"/office/open", map[string]any{"mode": "edit", "path": "/", "visitor": "visitor-123456", "name": "Vi"}), 200)
	info = wantStatus(t, "CheckFileInfo of a visitor", o.wopi(t, "GET", id, "", r.body["fields"].(map[string]any)["access_token"].(string), nil, nil), 200).json()
	if info["UserMentionPostMessage"] != false {
		t.Fatalf("offered to a link's visitor: %v", info["UserMentionPostMessage"])
	}
}

// TestOfficeCopyTold: a copy the editor saves is told to the person's page
// with the name asked for, so it can be moved to the folder they choose.
func TestOfficeCopyTold(t *testing.T) {
	o := newOfficeEnv(t, false)
	u := o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/notes.docx", "notes")
	upload(t, al, "/notes.pdf", "taken")
	token, _ := o.open(t, al, id, "edit")
	sub := o.app.Hub.Subscribe(u.ID, "")
	t.Cleanup(func() { o.app.Hub.Unsubscribe(sub) })
	wantStatus(t, "PutRelative", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "PUT_RELATIVE", "X-WOPI-SuggestedTarget": "notes.pdf"}, []byte("%PDF")), 200)
	got := copyOn(t, sub)
	if got.Path != "/notes (2).pdf" || got.Name != "notes.pdf" || got.Session == "" || !strings.HasSuffix(token, got.Session) || got.Session == token {
		t.Fatalf("told of %+v", got)
	}
	// A page whose stream was down asks, and only the person's own does.
	ask := "/api/v1/office/copies/" + got.Session
	if c := must(t, al.do("GET", ask, nil), 200).body["copy"].(map[string]any); c["path"] != got.Path || c["name"] != got.Name || c["id"] != float64(got.ID) {
		t.Fatalf("asked, it is %v", c)
	}
	o.user("bob", false, "user")
	bob := o.client()
	must(t, bob.signin("bob", pw), 200)
	for who, at := range map[*client]string{bob: ask, al: "/api/v1/office/copies/anothertab12"} {
		if r := must(t, who.do("GET", at, nil), 200); r.body["copy"] != nil {
			t.Fatalf("somebody else's copy: %v", r.body)
		}
	}
}

// copyOn waits for the event of a copy on a stream.
func copyOn(t *testing.T, sub *events.Sub) (c office.Copy) {
	t.Helper()
	late := time.After(5 * time.Second)
	for {
		select {
		case e := <-sub.C:
			if e.Type == office.EventCopy {
				if err := json.Unmarshal(e.Data, &c); err != nil {
					t.Fatal(err)
				}
				return c
			}
		case <-late:
			t.Fatal("the page was not told of the copy")
		}
	}
}
