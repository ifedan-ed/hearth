package httpapi_test

// The optional real-provider run uses a fresh Immich server with a private
// database and file store. The runner destroys the whole instance afterwards.
// No deployed account, password, key or photo is an input to this test.

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/immichlive"
	"hearth/internal/photos/meta/metatest"
)

// disposableImmich provisions the isolated server and checks its answers
// independently of Hearth. Authentication stays in memory. Report only
// the operation and status on failure, never headers, URLs or response data.
type disposableImmich struct {
	t     *testing.T
	base  string
	http  *http.Client
	token string
}

func (s *disposableImmich) call(method, path string, input, out any, status int) {
	s.t.Helper()
	operation, _, _ := strings.Cut(path, "?")
	if strings.HasPrefix(operation, "api-keys/") {
		operation = "api-keys/{id}"
	}
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			s.t.Fatal("cannot encode Immich test request")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, s.base+"/api/"+path, body)
	if err != nil {
		s.t.Fatal("invalid Immich test request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	r, err := s.http.Do(req)
	if err != nil {
		s.t.Fatalf("isolated Immich %s %s failed", method, operation)
	}
	defer r.Body.Close()
	if r.StatusCode != status {
		s.t.Fatalf("Immich %s %s returned HTTP %d, want %d", method, operation, r.StatusCode, status)
	}
	if out != nil && json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(out) != nil {
		s.t.Fatalf("invalid Immich %s %s response", method, operation)
	}
}

func (s *disposableImmich) login(email, password string, admin bool) {
	s.t.Helper()
	var session struct {
		AccessToken string
		IsAdmin     *bool
	}
	s.token = ""
	s.call("POST", "auth/login", map[string]string{"email": email, "password": password}, &session, 201)
	if session.AccessToken == "" || session.IsAdmin == nil || *session.IsAdmin != admin {
		s.t.Fatal("unexpected disposable Immich account role")
	}
	s.token = session.AccessToken
}

// key is for the regular synthetic user only. Revoke each test key even
// on a failure between connection and disconnect.
func (s *disposableImmich) key(name string, extra ...string) string {
	s.t.Helper()
	var key struct{ ID, Secret string }
	permissions := append([]string{}, immichlive.Required...)
	s.call("POST", "api-keys", map[string]any{"name": name, "permissions": append(permissions, extra...)}, &key, 201)
	if !immichlive.ValidID(key.ID) || key.Secret == "" {
		s.t.Fatal("incomplete test key response")
	}
	s.t.Cleanup(func() { s.call("DELETE", "api-keys/"+key.ID, nil, nil, 204) })
	return key.Secret
}

// count observes the user's actual assets, independently of response codes
// and of the picture picker, which can lag behind a background job.
func (s *disposableImmich) count(filter string, want int) {
	s.t.Helper()
	var stats struct{ Total *int }
	s.call("GET", "assets/statistics"+filter, nil, &stats, 200)
	if stats.Total == nil || *stats.Total != want {
		s.t.Fatalf("unexpected Immich asset count for %q, want %d", filter, want)
	}
}

func TestImmichIsolatedServer(t *testing.T) {
	base, enabled := os.LookupEnv("TEST_IMMICH_URL")
	if !enabled {
		t.Skip("requires a fresh, disposable Immich server on loopback")
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() != "127.0.0.1" || base != "http://127.0.0.1:"+u.Port() {
		t.Fatal("TEST_IMMICH_URL must be a plain 127.0.0.1 HTTP origin with an explicit port")
	}
	if p, err := strconv.Atoi(u.Port()); err != nil || p < 1024 || p > 65535 {
		t.Fatal("invalid disposable Immich port")
	}
	e := newEnv(t)
	// Never use a system proxy or follow a redirect from the test port.
	hc := &http.Client{Transport: &http.Transport{}, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(hc.CloseIdleConnections)
	s := &disposableImmich{t: t, base: base, http: hc}
	var version immichlive.Version
	s.call("GET", "server/version", nil, &version, 200)
	if version.Major != 3 && version.Major != 4 {
		t.Fatal("unexpected Immich version")
	}
	var config struct{ IsInitialized *bool }
	s.call("GET", "server/config", nil, &config, 200)
	if config.IsInitialized == nil || *config.IsInitialized {
		t.Fatal("refusing to use an initialized or unrecognised server")
	}
	t.Logf("isolated Immich %s", version)
	rootPW, memberPW := rand.Text(), rand.Text()
	s.call("POST", "auth/admin-sign-up", map[string]string{
		"email": "admin@example.invalid", "password": rootPW, "name": "Test admin",
	}, nil, 201)
	s.login("admin@example.invalid", rootPW, true)
	s.call("POST", "admin/users", map[string]any{
		"email": "member@example.invalid", "password": memberPW, "name": "Test member",
		"notify": false, "shouldChangePassword": false, "isAdmin": false,
	}, nil, 201)
	s.login("member@example.invalid", memberPW, false)
	read := s.key("Picker")
	send := s.key("Transfer", "asset.upload", "asset.update", "asset.delete")

	e.user("root", true, "user")
	e.user("ada", false, "user")
	admin, ada := e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/immich", map[string]string{"defaultUrl": base}), 200)
	const endpoint = "/api/v1/immich"
	connect := func(key string, writable bool) {
		t.Helper()
		r := ada.do("PUT", endpoint, map[string]string{"url": base, "key": key})
		if r.status != 200 || r.body["connected"] != true || r.body["send"] != writable {
			t.Fatalf("Hearth could not connect with the expected permissions, HTTP %d", r.status)
		}
		boot := must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body
		if boot["immich"] != true || (boot["immichSend"] == true) != writable {
			t.Fatal("incorrect Immich actions at sign-in")
		}
	}
	connect(read, false)
	disconnected := false
	t.Cleanup(func() {
		if !disconnected {
			must(t, ada.do("DELETE", endpoint, nil), 204)
		}
	})
	picture := metatest.Photo{W: 300, H: 200, Seed: 42, Taken: june}.JPEG()
	must(t, ada.putBytes("/sample.jpg", picture), 200)
	id := num(t, must(t, ada.do("GET", "/api/v1/files/stat?path=/sample.jpg", nil), 200).body, "id")
	upload := func(status int) map[string]any {
		t.Helper()
		return must(t, ada.do("POST", endpoint+"/send", map[string]int64{"file": id}), status).body
	}
	must(t, ada.do("GET", endpoint+"/months", nil), 200)
	upload(403)
	s.count("", 0)

	connect(send, true)
	first := upload(200)
	again := upload(200)
	link, _ := first["url"].(string)
	asset, valid := strings.CutPrefix(link, base+"/photos/")
	if first["already"] != false || again["already"] != true || again["url"] != link || !valid || !immichlive.ValidID(asset) {
		t.Fatal("expected one new asset and then a duplicate of the same asset")
	}
	s.count("", 1)
	original := endpoint + "/assets/" + asset + "/original"
	res, raw := ada.raw("GET", original, nil, nil)
	if res.StatusCode != 200 || !bytes.Equal(raw, picture) {
		t.Fatal("the Immich original differs from the generated picture")
	}
	fav := endpoint + "/assets/" + asset + "/favourite"
	for _, on := range []bool{true, false} {
		must(t, ada.do("PUT", fav, map[string]bool{"favourite": on}), 204)
		s.count("?isFavorite=true", map[bool]int{true: 1, false: 0}[on])
	}

	// The provider processes uploads asynchronously. Check the real picker
	// with a read-only key after the upload, including its selected id.
	connect(read, false)
	deadline := time.Now().Add(45 * time.Second)
	for {
		months, _ := must(t, ada.do("GET", endpoint+"/months", nil), 200).body["months"].([]any)
		if len(months) == 1 {
			bucket := months[0].(map[string]any)["bucket"].(string)
			items := must(t, ada.do("GET", endpoint+"/month?bucket="+url.QueryEscape(bucket), nil), 200).body
			if ids, ok := items["ids"].([]any); ok && len(ids) == 1 && ids[0] == asset {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the picker did not show exactly the uploaded asset")
		}
		time.Sleep(500 * time.Millisecond)
	}
	trash := map[string][]string{"assets": {asset}}
	upload(403)
	must(t, ada.do("PUT", fav, map[string]bool{"favourite": true}), 403)
	must(t, ada.do("POST", endpoint+"/trash", trash), 403)
	s.count("", 1)
	s.count("?isFavorite=true", 0)

	connect(send, true)
	must(t, ada.do("POST", endpoint+"/trash", trash), 204)
	s.count("", 0)
	s.count("?isTrashed=true", 1)

	must(t, ada.do("DELETE", endpoint, nil), 204)
	disconnected = true
	boot := must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body
	if boot["immich"] == true || boot["immichSend"] == true {
		t.Fatal("disconnect left the picker or Send available")
	}
	must(t, ada.do("GET", endpoint+"/months", nil), 404)
}
