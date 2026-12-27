package httpapi_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/config"
)

// invite makes an invitation; its token and link.
func invite(t *testing.T, c *client) (token, link string) {
	t.Helper()
	link = must(t, c.do("POST", "/api/v1/server-invites", nil), 201).body["link"].(string)
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("token"), link
}

// contacts are a person's on other servers: "name, address" each.
func contacts(t *testing.T, c *client) string {
	t.Helper()
	var out []string
	for _, p := range must(t, c.do("GET", "/api/v1/server-contacts", nil), 200).body["people"].([]any) {
		m := p.(map[string]any)
		out = append(out, m["name"].(string)+", "+m["address"].(string))
	}
	return strings.Join(out, "; ")
}

// TestTalkInvitations: an invitation from one server accepted on another:
// both are in each other's contacts and found in Share with, and a chat
// either starts is not asked for. It is good once, and for whom the
// policies let deal with other servers.
func TestTalkInvitations(t *testing.T) {
	ctx := context.Background()
	here, there, admins := twoServers(t, talkOn)
	dan, ana, bo := newTalker(t, here, "dan"), newTalker(t, there, "ana"), newTalker(t, there, "bo")
	here.setProfile("dan", "Dan Reyes", "dan@example.org")
	there.setProfile("ana", "Ana Sousa", "ana@example.org")
	anaAt, danAt := "ana@"+there.base, "dan@"+here.base
	accept := func(c *client, invitation string) resp {
		t.Helper()
		return c.do("POST", "/api/v1/server-invites/accept", map[string]any{"invitation": invitation})
	}
	open := func() int {
		return len(must(t, dan.do("GET", "/api/v1/server-invites", nil), 200).body["invitations"].([]any))
	}

	// The link's page, for anybody: who invites, and the way to the other
	// server's page.
	token, link := invite(t, dan.client)
	outside := e0(here)
	at := "/api/v1/server-invites/open/" + token
	page := must(t, outside.do("GET", at, nil), 200)
	code := page.body["code"].(string)
	if raw, err := base64.RawURLEncoding.DecodeString(code); err != nil || string(raw) != token+"@"+here.base || page.body["name"] != "Dan Reyes" {
		t.Fatalf("the page: %s", page.raw)
	}
	for _, server := range []string{there.base, "ana@" + there.base + "/"} {
		want := there.base + "/settings/servers?" + url.Values{"token": {token}, "providerDomain": {here.base}}.Encode()
		if got := must(t, outside.do("GET", at+"/dialog?server="+q(server), nil), 200).body["url"]; got != want {
			t.Errorf("the way from %s: %v, not %s", server, got, want)
		}
	}
	if r := outside.do("GET", at+"/dialog?server="+q(olderServer(t)), nil); r.status != 409 || r.code() != "server_no_invites" {
		t.Errorf("a server without a page: %d %s", r.status, r.raw)
	}
	must(t, outside.do("GET", "/api/v1/server-invites/open/nothing/dialog?server="+q(there.base), nil), 410)

	// Accepted by its link.
	for _, bad := range []string{"hello there", "nothing@" + here.base, here.base + "/invite/server?token=nothing"} {
		if r := accept(ana.client, bad); r.status < 400 || r.status >= 500 {
			t.Errorf("%q: %d %s", bad, r.status, r.raw)
		}
	}
	if r := accept(dan.client, link); r.status != 422 || r.code() != "talk_address_here" {
		t.Errorf("one's own: %d %s", r.status, r.raw)
	}
	if got := must(t, accept(ana.client, link), 200).body; got["name"] != "Dan Reyes" || got["address"] != danAt {
		t.Fatalf("accepted: %v", got)
	}
	if a, d := contacts(t, ana.client), contacts(t, dan.client); a != "Dan Reyes, "+danAt || d != "Ana Sousa, "+anaAt {
		t.Fatalf("contacts: %q and %q", a, d)
	}
	if got := elsewhere(t, dan.client, "sousa"); got != "Ana Sousa, "+anaAt {
		t.Errorf("found in Share with: %q", got)
	}
	if n := must(t, dan.do("GET", "/api/v1/notifications", nil), 200); !strings.Contains(string(n.raw), "Ana Sousa of "+there.base+" accepted your invitation") {
		t.Errorf("told of it: %s", n.raw)
	}
	// By the same person again, no harm; by nobody else, nor opened.
	must(t, accept(ana.client, code), 200)
	if r := accept(bo.client, code); r.status != 410 {
		t.Errorf("by another: %d %s", r.status, r.raw)
	}
	must(t, outside.do("GET", at, nil), 410)
	if open() != 0 {
		t.Error("an accepted invitation is still open")
	}

	// The chat needs no asking, and a server away leaves the contact.
	start := there.stop(t)
	if r := dan.do("POST", "/api/v1/talk/far", map[string]any{"address": anaAt}); r.status != 409 || r.code() != "talk_server_away" {
		t.Errorf("with the server away: %d %s", r.status, r.raw)
	}
	start()
	if got := contacts(t, dan.client); got != "Ana Sousa, "+anaAt {
		t.Fatalf("after a chat that could not start: %q", got)
	}
	room := startFar(t, dan.client, anaAt)
	dan.say(t, room, "Hello, you")
	var in int64
	soon(t, "the chat there", func() bool {
		if r := farRoom(t, ana.client, 0); r != nil {
			in = int64(r["id"].(float64))
		}
		return in != 0 && peerOf(farRoom(t, dan.client, room))["state"] == nil
	})
	if len(asking(t, ana.client)) != 0 {
		t.Error("asked for, though invited")
	}
	soon(t, "its message", func() bool { return strings.Contains(chatOf(t, there, in), "Hello, you") })
	danID := must(t, ana.do("GET", "/api/v1/server-contacts", nil), 200).body["people"].([]any)[0].(map[string]any)["id"].(float64)
	must(t, ana.do("DELETE", "/api/v1/server-contacts/"+itoa(int64(danID)), nil), 404)

	// An invitation answers a chat that waits: Bo asked, Dan invites Bo.
	asked := startFar(t, bo.client, danAt)
	soon(t, "asked", func() bool { return len(asking(t, dan.client)) == 1 })
	_, link = invite(t, dan.client)
	must(t, accept(bo.client, link), 200)
	soon(t, "the chat accepted with it", func() bool {
		return len(asking(t, dan.client)) == 0 && peerOf(farRoom(t, bo.client, asked))["state"] == nil
	})

	// Taken back; too old; against Dan's policy.
	_, link = invite(t, dan.client)
	id := must(t, dan.do("GET", "/api/v1/server-invites", nil), 200).body["invitations"].([]any)[0].(map[string]any)["id"].(float64)
	must(t, dan.do("DELETE", "/api/v1/server-invites/"+itoa(int64(id)), nil), 204)
	must(t, accept(ana.client, link), 410)
	_, link = invite(t, dan.client)
	if _, err := here.app.Pool.Exec(ctx, "UPDATE server_invites SET expires_at = now()"); err != nil {
		t.Fatal(err)
	}
	must(t, accept(ana.client, link), 410)
	_, link = invite(t, dan.client)
	ward := groupID(t, here, "Ward")
	setPolicy(t, admins[0], ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noFederation": true})
	if err := here.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, dan.p.User, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	must(t, accept(ana.client, link), 410)
	must(t, dan.do("POST", "/api/v1/server-invites", nil), 403)
	must(t, accept(dan.client, "x@"+there.base), 403)
}

// cloudWithIDs stands in for OpenCloud and ownCloud Infinite Scale: a
// server that signs nothing, names its people by ids that hold an @, and
// has their form of the calls. What it was sent is in got, by path.
type cloudWithIDs struct {
	*httptest.Server
	mu  sync.Mutex
	got map[string]string
	// withdrawn: the file it shares (/dav/ocm/plans) is shared no more.
	withdrawn bool
}

const alanID = "4c510ada-c86b-4815-8820-42cdf82c3d51@cloud.example.org"

func newCloudWithIDs(t *testing.T) *cloudWithIDs {
	t.Helper()
	c := &cloudWithIDs{got: map[string]string{}}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.got[r.URL.Path] = string(body)
		c.mu.Unlock()
		answer := map[string]any{}
		switch r.URL.Path {
		case "/.well-known/ocm":
			answer = map[string]any{"enabled": true, "apiVersion": "1.2.0", "endPoint": c.URL + "/ocm", "provider": "OpenCloud",
				"resourceTypes": []any{map[string]any{"name": "file", "shareTypes": []string{"user"}, "protocols": map[string]string{"webdav": "/dav/ocm"}}},
				"capabilities":  []string{"invites", "webdav-uri", "protocol-object", "invite-wayf"}, "inviteAcceptDialog": "/open-cloud-mesh/accept-invite"}
		case "/dav/ocm/plans":
			c.mu.Lock()
			withdrawn := c.withdrawn
			c.mu.Unlock()
			if withdrawn {
				w.WriteHeader(http.StatusInternalServerError) // as OpenCloud does
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/ocm/plans</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>5</d:getcontentlength></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
			return
		case "/ocm/invite-accepted":
			answer = map[string]any{"userID": alanID, "email": "alan@example.org", "name": "Alan Turing"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *cloudWithIDs) sent(path string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	var v map[string]any
	_ = json.Unmarshal([]byte(c.got[path]), &v)
	return v
}

// TestTalkInvitationsOtherSoftware: the same with a server that is no
// Hearth, both ways, and a file shared with who was met.
func TestTalkInvitationsOtherSoftware(t *testing.T) {
	t.Run("with Talk", func(t *testing.T) { otherSoftware(t, 409, "talk_not_there", talkOn) })
	t.Run("without Talk", func(t *testing.T) { otherSoftware(t, 404, "talk_off") })
}

// otherSoftware ends with a chat refused with status and code.
func otherSoftware(t *testing.T, status int, code string, tweaks ...func(*config.Config)) {
	e := newEnv(t, append(tweaks, federated)...)
	e.user("dan", false, "user")
	e.setProfile("dan", "Dan Reyes", "dan@example.org")
	dan := e.client()
	must(t, dan.signin("dan", pw), 200)
	cloud := newCloudWithIDs(t)
	alanAt := alanID + "@" + cloud.URL
	outside := e0(e)

	// The page on it, though it names a path only.
	token, _ := invite(t, dan)
	got := must(t, outside.do("GET", "/api/v1/server-invites/open/"+token+"/dialog?server="+q(cloud.URL), nil), 200).body["url"]
	want := cloud.URL + "/open-cloud-mesh/accept-invite?" + url.Values{"token": {token}, "providerDomain": {e.base}}.Encode()
	if got != want {
		t.Errorf("its page: %v", got)
	}
	// It says Alan accepted, as it does: not signed. A server that signs
	// cannot be spoken for like that.
	said := map[string]any{"recipientProvider": cloud.URL, "token": token, "userID": alanID, "email": "alan@example.org", "name": "Alan Turing"}
	said["recipientProvider"] = otherServer(t).Host()
	must(t, outside.do("POST", "/ocm/invite-accepted", said), 401)
	said["recipientProvider"], said["token"] = cloud.URL, "nothing"
	must(t, outside.do("POST", "/ocm/invite-accepted", said), 400)
	said["token"] = token
	if r := must(t, outside.do("POST", "/ocm/invite-accepted", said), 200); r.body["userID"] != "dan" || r.body["email"] != "dan@example.org" || r.body["name"] != "Dan Reyes" {
		t.Errorf("what it learns: %s", r.raw)
	}
	if got := contacts(t, dan); got != "Alan Turing, "+alanAt {
		t.Fatalf("contacts: %s", got)
	}

	// Removed, and met again the other way round.
	id := must(t, dan.do("GET", "/api/v1/server-contacts?q=turing", nil), 200).body["people"].([]any)[0].(map[string]any)["id"].(float64)
	must(t, dan.do("DELETE", "/api/v1/server-contacts/"+itoa(int64(id)), nil), 204)
	if got := contacts(t, dan); got != "" {
		t.Fatalf("after removing: %s", got)
	}
	must(t, dan.do("POST", "/api/v1/server-invites/accept", map[string]any{"invitation": cloud.URL + "/open-cloud-mesh/wayf?token=abc"}), 200)
	if in := cloud.sent("/ocm/invite-accepted"); in["token"] != "abc" || in["userID"] != "dan" || in["recipientProvider"] != e.base {
		t.Errorf("what it was sent: %v", in)
	}

	// A folder for Alan: found by name, sent to the id his server gave, and
	// withdrawn so that his server finds it.
	if got := elsewhere(t, dan, "alan"); got != "Alan Turing, "+alanAt {
		t.Fatalf("found: %s", got)
	}
	must(t, dan.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Machines"}), 201)
	share := must(t, dan.do("POST", "/api/v1/shares", map[string]any{"path": "/Machines", "type": "remote", "with": alanAt, "permissions": 1}), 201).body
	if in := cloud.sent("/ocm/shares"); in["shareWith"] != alanAt || in["sender"] != "dan@"+e.base {
		t.Errorf("the share sent: %v", in)
	}
	if l := must(t, dan.do("GET", "/api/v1/shares?path="+q("/Machines"), nil), 200).body["shares"].([]any); len(l) != 1 || l[0].(map[string]any)["withName"] != "Alan Turing" {
		t.Errorf("the share listed: %v", l)
	}
	must(t, dan.do("DELETE", "/api/v1/shares/"+itoa(int64(share["id"].(float64))), nil), 204)
	soon(t, "the withdrawal", func() bool {
		n, _ := cloud.sent("/ocm/notifications")["notification"].(map[string]any)
		return n["grantee"] == alanID
	})

	// A file of Alan's for Dan, whose address some servers write with the
	// server twice. That it is withdrawn is said without any proof, so it
	// is believed only when his server gives the file no more.
	must(t, outside.do("POST", "/ocm/shares", map[string]any{"shareWith": "dan@" + e.base + "@" + e.base, "name": "Plans.txt", "providerId": "p-1",
		"owner": alanAt, "sender": alanAt, "senderDisplayName": "Alan Turing", "shareType": "user", "resourceType": "file",
		"protocol": map[string]any{"name": "multi", "options": map[string]any{}, "webdav": map[string]any{
			"uri": cloud.URL + "/dav/ocm/plans", "sharedSecret": "s", "permissions": []string{"read"}}}}), 201)
	offers := func() int {
		return len(must(t, dan.do("GET", "/api/v1/shares/remote", nil), 200).body["shares"].([]any))
	}
	gone := map[string]any{"notificationType": "SHARE_UNSHARED", "resourceType": "file", "providerId": "p-1", "notification": map[string]any{"grantee": "dan"}}
	must(t, outside.do("POST", "/ocm/notifications", gone), 403)
	if offers() != 1 {
		t.Error("withdrawn, though it is still there")
	}
	cloud.mu.Lock()
	cloud.withdrawn = true
	cloud.mu.Unlock()
	must(t, outside.do("POST", "/ocm/notifications", gone), 201)
	if offers() != 0 {
		t.Error("not withdrawn")
	}

	// No Hearth: no chat, and Alan stays a contact.
	if r := dan.do("POST", "/api/v1/talk/far", map[string]any{"address": alanAt}); r.status != status || r.code() != code {
		t.Errorf("a chat: %d %s", r.status, r.raw)
	}
	if got := contacts(t, dan); got != "Alan Turing, "+alanAt {
		t.Errorf("contacts at the end: %s", got)
	}
}
