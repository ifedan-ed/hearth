package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/kv"
	"hearth/internal/ocm"
	"hearth/internal/shares"
	"hearth/internal/testenv"
)

// federated lets a test server reach the other one, over http here.
func federated(c *config.Config) {
	c.Federation = config.Federation{Enabled: true, AllowInsecure: true}
}

// twoServers are two whole Hearths that reach each other, each with an
// administrator "boss" signed in: databases, Valkey databases and master
// keys of their own.
func twoServers(t *testing.T, tweak ...func(*config.Config)) (here, there *env, admins [2]*client) {
	t.Helper()
	there = anotherServer(t, 1, tweak...)
	here = newEnv(t, append(tweak, federated)...)
	for i, e := range []*env{here, there} {
		e.user("boss", true, "")
		admins[i] = e.client()
		must(t, admins[i].signin("boss", pw), 200)
	}
	return here, there, admins
}

// anotherServer is one with a database and a cache (by number) of its
// own.
func anotherServer(t *testing.T, number int, tweak ...func(*config.Config)) *env {
	t.Helper()
	pool, url := testenv.FreshDatabase(t)
	if err := db.Migrate(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	cache := strings.TrimSuffix(os.Getenv("TEST_VALKEY_URL"), "/0") + "/" + strconv.Itoa(number)
	// Emptied, as newEnv does the first one's: how many offers somebody had
	// (publink.Limiter) is kept there, and would count for the next test.
	vk, err := kv.Open(context.Background(), cache)
	if err != nil {
		t.Fatal(err)
	}
	defer vk.Close()
	if err := vk.Do(context.Background(), vk.B().Flushdb().Build()).Error(); err != nil {
		t.Fatal(err)
	}
	return newEnv(t, append(tweak, federated, func(c *config.Config) {
		c.DatabaseURL = url
		c.ValkeyURL = cache
	})...)
}

// connect has an administrator add a server, and answers its id.
func connect(t *testing.T, admin *client, address string) string {
	t.Helper()
	return itoa(int64(must(t, admin.do("POST", "/api/v1/admin/connected-servers", map[string]any{"address": address}), 201).body["id"].(float64)))
}

// elsewhere is whom a person finds on the connected servers: "name, address".
func elsewhere(t *testing.T, c *client, words string) string {
	t.Helper()
	var out []string
	for _, p := range must(t, c.do("GET", "/api/v1/shares/recipients/elsewhere?q="+q(words), nil), 200).body["people"].([]any) {
		m := p.(map[string]any)
		out = append(out, m["name"].(string)+", "+m["address"].(string))
	}
	return strings.Join(out, "; ")
}

// TestConnectedServers: two servers that list each other find each
// other's people by name, and only then; what is shared with one found
// is accepted, opened, declined and left on the other server.
func TestConnectedServers(t *testing.T) {
	here, there, admins := twoServers(t)
	here.user("dan", false, "user")
	dan := here.client()
	must(t, dan.signin("dan", pw), 200)
	there.user("ana", false, "user")
	there.setProfile("ana", "Ana Sousa", "ana@example.org")
	ana := there.client()
	must(t, ana.signin("ana", pw), 200)
	address := "ana@" + there.base

	// Listed on one side only, either side: nobody is found.
	toThere := connect(t, admins[0], there.base+"/")
	if got := elsewhere(t, dan, "ana"); got != "" {
		t.Fatalf("found before the other server listed this one: %s", got)
	}
	must(t, admins[0].do("DELETE", "/api/v1/admin/connected-servers/"+toThere, nil), 204)
	connect(t, admins[1], here.base)
	if got := elsewhere(t, dan, "ana"); got != "" {
		t.Fatalf("found on a server not on the list: %s", got)
	}

	// Both: by name and by username, with the address to share with.
	connect(t, admins[0], strings.ToUpper(there.base))
	for _, words := range []string{"ana", "sousa", "Ana S"} {
		if got := elsewhere(t, dan, words); got != "Ana Sousa, "+address {
			t.Fatalf("%q finds %q", words, got)
		}
	}

	// The list: no server twice, not this one, nothing that is no address,
	// and administrators only.
	at := "/api/v1/admin/connected-servers"
	must(t, admins[0].do("POST", at, map[string]any{"address": there.base}), 409)
	must(t, admins[0].do("POST", at, map[string]any{"address": here.base}), 422)
	must(t, admins[0].do("POST", at, map[string]any{"address": "ana@cloud.example.org"}), 422)
	must(t, dan.do("GET", at, nil), 403)

	// Not found, as there or by their policy: guests, switched-off
	// accounts, people kept from sharing with other servers.
	there.user("anagram", false, "guest")
	gone := there.user("anatole", false, "user")
	must(t, admins[1].do("PATCH", "/api/v1/admin/users/"+itoa(gone.ID), map[string]any{"disabled": true}), 200)
	anita := there.user("anita", false, "user")
	ward := groupID(t, there, "Ward")
	if err := there.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, anita.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	setPolicy(t, admins[1], ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noFederation": true})
	for _, words := range []string{"ana", "anagram", "ani"} {
		if got := elsewhere(t, dan, words); strings.Contains(got, "anagram") || strings.Contains(got, "anatole") || strings.Contains(got, "anita") {
			t.Fatalf("%q finds %q", words, got)
		}
	}

	// Shared with whom was found: offered, accepted, opened.
	must(t, dan.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Trip"}), 201)
	must(t, dan.put("/Trip/plan.txt", "by train"), 200)
	share := func(path string) {
		t.Helper()
		must(t, dan.do("POST", "/api/v1/shares", map[string]any{"path": path, "type": "remote", "with": address, "permissions": 1}), 201)
	}
	offers := func() []any { return must(t, ana.do("GET", "/api/v1/shares/remote", nil), 200).body["shares"].([]any) }
	answer := func(o any, how string) string {
		t.Helper()
		id := itoa(int64(o.(map[string]any)["id"].(float64)))
		must(t, ana.do("POST", "/api/v1/shares/remote/"+id+"/"+how, nil), 204)
		return id
	}
	shared := func() int { return len(must(t, dan.do("GET", "/api/v1/shares/mine", nil), 200).body["shares"].([]any)) }

	share("/Trip")
	got := offers()
	if len(got) != 1 || got[0].(map[string]any)["accepted"] != false || got[0].(map[string]any)["owner"] != "dan@"+here.base {
		t.Fatalf("offered: %v", got)
	}
	answer(got[0], "accept")
	if o := offers()[0].(map[string]any); o["accepted"] != true || o["path"] != "/Trip" {
		t.Fatalf("accepted: %v", o)
	}
	if res, b := ana.raw("GET", "/api/v1/files/content?path="+q("/Trip/plan.txt"), nil, nil); res.StatusCode != 200 || string(b) != "by train" {
		t.Fatalf("read over there: %d %s", res.StatusCode, b)
	}
	// Left from one's files, as any share; the sharer's is gone with it.
	must(t, ana.do("DELETE", "/api/v1/files?path="+q("/Trip"), nil), 204)
	if o := offers(); len(o) != 0 {
		t.Fatalf("still there after leaving: %v", o)
	}
	eventually(t, "the sharer told of the leaving", 10*time.Second, func() bool { return shared() == 0 })

	// One file that she may change: saved here, changed there.
	must(t, dan.do("POST", "/api/v1/shares", map[string]any{"path": "/Trip/plan.txt", "type": "remote", "with": address, "permissions": 3}), 201)
	answer(offers()[0], "accept")
	for _, text := range []string{"by boat", "by bicycle"} {
		must(t, ana.put("/plan.txt", text), 200)
		if res, b := dan.raw("GET", "/api/v1/files/content?path="+q("/Trip/plan.txt"), nil, nil); res.StatusCode != 200 || string(b) != text {
			t.Fatalf("one file, saved from there: %d %s", res.StatusCode, b)
		}
		if res, b := ana.raw("GET", "/api/v1/files/content?path="+q("/plan.txt"), nil, nil); res.StatusCode != 200 || string(b) != text {
			t.Fatalf("one file, read again there: %d %s", res.StatusCode, b)
		}
	}
	must(t, ana.do("DELETE", "/api/v1/files?path="+q("/plan.txt"), nil), 204)
	eventually(t, "the sharer told of leaving the file", 10*time.Second, func() bool { return shared() == 0 })

	// Withdrawn by the sharer: gone there.
	share("/Trip")
	answer(offers()[0], "accept")
	mine := must(t, dan.do("GET", "/api/v1/shares/mine", nil), 200).body["shares"].([]any)[0].(map[string]any)
	must(t, dan.do("DELETE", "/api/v1/shares/"+itoa(int64(mine["id"].(float64))), nil), 204)
	eventually(t, "the recipient's gone with the share", 10*time.Second, func() bool { return len(offers()) == 0 })

	// Declined, and left from Shared.
	share("/Trip/plan.txt")
	answer(offers()[0], "decline")
	eventually(t, "the sharer told of the refusal", 10*time.Second, func() bool { return shared() == 0 })
	share("/Trip/plan.txt")
	id := answer(offers()[0], "accept")
	if m := must(t, ana.do("GET", "/api/v1/files/stat?path="+q("/plan.txt"), nil), 200).body["mime"]; m != "text/plain" {
		t.Fatalf("a shared text file is of the type %v", m)
	}
	must(t, ana.do("DELETE", "/api/v1/shares/remote/"+id, nil), 204)
	eventually(t, "the sharer told of the leaving", 10*time.Second, func() bool { return shared() == 0 })

	// A server that never answers holds a search up for two seconds and
	// hides nobody else.
	away := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer away.Close()
	connect(t, admins[0], away.URL)
	start := time.Now()
	if got := elsewhere(t, dan, "sousa"); got != "Ana Sousa, "+address {
		t.Fatalf("beside a server that is away: %q", got)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("a server that is away held the search up for %v", took)
	}
}

// otherServer is another server that signs its requests: its half of
// internal/ocm, with its document and keys served.
func otherServer(t *testing.T) *ocm.Service {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	other := ocm.New(ocm.Config{Log: slog.Default(), Origin: srv.URL, MasterKey: []byte(srv.URL), Enabled: true, AllowInsecure: true})
	mux.HandleFunc("GET /.well-known/ocm", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(other.Document(false)) })
	mux.HandleFunc("GET /ocm/jwks", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(other.Keys()) })
	return other
}

// olderServer is another server that signs nothing; its address.
func olderServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"enabled": true, "apiVersion": "1.0-proposal1", "endPoint": "http://localhost/ocm"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestPeopleSearchProven: the search between servers answers only a
// server on the list, and only when that server signed the request;
// everything else gets one and the same refusal.
func TestPeopleSearchProven(t *testing.T) {
	e := newEnv(t, federated)
	e.user("boss", true, "")
	e.user("ana", false, "user")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	listed, another, older := otherServer(t), otherServer(t), olderServer(t)
	ask := func(as *ocm.Service, name string) (int, string) {
		t.Helper()
		status, answer, err := as.Post(context.Background(), e.base, "/people", shares.PeopleRequest{SenderDomain: name, Query: "ana"})
		if err != nil {
			t.Fatal(err)
		}
		return status, string(answer)
	}

	status, refusal := ask(listed, listed.Host())
	if status != 401 {
		t.Fatalf("before it is on the list: %d %s", status, refusal)
	}
	connect(t, admin, listed.Host())
	connect(t, admin, older)
	if status, answer := ask(listed, listed.Host()); status != 200 || !strings.Contains(answer, `"username":"ana"`) {
		t.Fatalf("from a server on the list: %d %s", status, answer)
	}
	for what, name := range map[string]string{"in its own name": another.Host(), "in the name of one on the list": listed.Host(),
		"in the name of one that signs nothing": older, "in no name": ""} {
		if status, answer := ask(another, name); status != 401 || answer != refusal {
			t.Errorf("another server, %s: %d %s", what, status, answer)
		}
	}
	outside := e.client()
	outside.origin, outside.csrf = "", ""
	for _, name := range []string{listed.Host(), older} {
		if r := outside.do("POST", "/ocm/people", shares.PeopleRequest{SenderDomain: name, Query: "ana"}); r.status != 401 {
			t.Errorf("not signed, as %s: %d %s", name, r.status, r.raw)
		}
	}
}

// TestOffersProven: an offer in the name of a server that signs is taken
// only with that server's signature, and so is what it says of a share
// afterwards; a server's address for the share is used as it gave it.
func TestOffersProven(t *testing.T) {
	e := newEnv(t, federated)
	e.user("dan", false, "user")
	dan := e.client()
	must(t, dan.signin("dan", pw), 200)
	owner, another := otherServer(t), otherServer(t)
	offer := map[string]any{"shareWith": "dan@" + strings.TrimPrefix(e.base, "http://"), "name": "Plans", "providerId": "p-1",
		"owner": "ann@" + owner.Host(), "sender": "ann@" + owner.Host(), "senderDisplayName": "Ann", "shareType": "user", "resourceType": "folder",
		"protocol": map[string]any{"name": "multi", "webdav": map[string]any{"uri": "abc", "sharedSecret": "s3cret", "permissions": []string{"read"}}}}
	outside := e.client()
	outside.origin, outside.csrf = "", ""
	post := func(as *ocm.Service, path string, body any) int {
		t.Helper()
		status, _, err := as.Post(context.Background(), e.base, path, body)
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	offers := func() int {
		return len(must(t, dan.do("GET", "/api/v1/shares/remote", nil), 200).body["shares"].([]any))
	}

	must(t, outside.do("POST", "/ocm/shares", offer), 401)
	if got := post(another, "/shares", offer); got != 401 || offers() != 0 {
		t.Fatalf("offered by another server than the owner's: %d", got)
	}
	needs := offer["protocol"].(map[string]any)["webdav"].(map[string]any)
	needs["requirements"] = []string{"must-exchange-token"}
	if got := post(owner, "/shares", offer); got != 501 {
		t.Fatalf("with a requirement Hearth does not meet: %d", got)
	}
	delete(needs, "requirements")
	if got := post(owner, "/shares", offer); got != 201 || offers() != 1 {
		t.Fatalf("offered by the owner's server: %d", got)
	}

	// Withdrawn as the specification has it, without the secret.
	gone := map[string]any{"notificationType": "SHARE_UNSHARED", "senderDomain": owner.Host(), "resourceType": "folder",
		"notification": map[string]any{"file": map[string]any{"providerId": "p-1"}}}
	must(t, outside.do("POST", "/ocm/notifications", gone), 403)
	if got := post(another, "/notifications", gone); got != 403 || offers() != 1 {
		t.Fatalf("withdrawn by another server: %d", got)
	}
	if got := post(owner, "/notifications", map[string]any{"notificationType": "SOMETHING_NEW", "senderDomain": owner.Host()}); got != 201 {
		t.Fatalf("a kind nobody knows: %d", got)
	}
	if got := post(owner, "/notifications", gone); got != 201 || offers() != 0 {
		t.Fatalf("withdrawn by the owner's server: %d", got)
	}
}
