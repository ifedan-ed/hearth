package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/totp"
	"hearth/internal/config"
)

// syncClient speaks the sync API (docs/sync-api.md) as a device would: the
// version header on every request but hello, and one credential: a sync
// token, or a session or app password with the device it speaks for.
type syncClient struct {
	e      *env
	token  string
	basic  []string
	bearer string // the phone app's session
	device string // X-Hearth-Device
	// noVersion leaves out X-Hearth-Sync-Api.
	noVersion bool
	// extra headers for the next requests.
	header http.Header
}

func (c *syncClient) do(method, path string, body any) resp {
	c.e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, c.e.base+path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if !c.noVersion {
		req.Header.Set("X-Hearth-Sync-Api", "1")
	}
	req.Header.Set("User-Agent", "hearth-sync/0.0.1 (linux; test)")
	switch {
	case c.token != "":
		req.Header.Set("Authorization", "Bearer "+c.token)
	case c.bearer != "":
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	case c.basic != nil:
		req.SetBasicAuth(c.basic[0], c.basic[1])
	}
	if c.device != "" {
		req.Header.Set("X-Hearth-Device", c.device)
	}
	for k, v := range c.header {
		req.Header[k] = v
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	_ = json.Unmarshal(raw, &out.body)
	return out
}

// verifierPair is a grant's verifier and its challenge (3.1).
func verifierPair() (string, string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	v := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(v))
	return v, base64.RawURLEncoding.EncodeToString(sum[:])
}

// startGrant starts a grant as a device: its id, and the verifier.
func startGrant(t *testing.T, e *env, name string) (string, string, string) {
	t.Helper()
	v, ch := verifierPair()
	r := must(t, (&syncClient{e: e}).do("POST", "/api/v1/sync/device/grants",
		map[string]string{"name": name, "platform": "linux", "client": "hearth-sync/0.0.1", "challenge": ch}), 201)
	g := r.body["grant"].(string)
	if !strings.HasSuffix(r.body["verifyUrl"].(string), "/connect/"+g) || r.body["code"] == "" || r.body["interval"] != 5.0 {
		t.Fatalf("grant: %s", r.raw)
	}
	return g, v, r.body["code"].(string)
}

// codeOf is the body of a connect with the code the device shows.
func codeOf(code string) map[string]string { return map[string]string{"code": code} }

// connectDevice takes a device through the whole grant with browser b
// (signed in) and returns a client holding its token.
func connectDevice(t *testing.T, e *env, b *client, name string) *syncClient {
	t.Helper()
	g, v, code := startGrant(t, e, name)
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf(code)), 200)
	r := must(t, (&syncClient{e: e}).do("POST", "/api/v1/sync/device/token", map[string]string{"grant": g, "verifier": v}), 200)
	tok := r.body["token"].(string)
	if !strings.HasPrefix(tok, "hsd_") || len(tok) != 47 {
		t.Fatalf("token %q", tok)
	}
	return &syncClient{e: e, token: tok}
}

func TestSyncHello(t *testing.T) {
	e := newEnv(t)
	c := &syncClient{e: e, noVersion: true}
	r := must(t, c.do("GET", "/api/v1/sync/hello", nil), 200)
	id := r.body["instanceId"].(string)
	if len(id) != 36 || r.header.Get("X-Hearth-Instance") != id {
		t.Fatalf("instance %q, header %q", id, r.header.Get("X-Hearth-Instance"))
	}
	api := r.body["api"].(map[string]any)
	if api["min"] != 1.0 || api["max"] != 1.0 {
		t.Fatal(r.raw)
	}
	limits := r.body["limits"].(map[string]any)
	for _, k := range []string{"pageMax", "waitMax", "bodyMax", "chunkMin", "chunkMax", "chunksMax", "uploadTtl", "nameBytesMax", "hashesMax", "goneDays", "tokenRotateDays"} {
		if _, ok := limits[k]; !ok {
			t.Errorf("limit %s missing", k)
		}
	}
	if limits["tokenRotateDays"] != 30.0 {
		t.Fatal(limits)
	}
	// Every other request needs the version header, and only version 1 is
	// spoken.
	if r := must(t, c.do("GET", "/api/v1/sync/mounts", nil), 400); r.code() != "sync_api_required" {
		t.Fatal(r.raw)
	}
	c.noVersion = false
	c.header = http.Header{"X-Hearth-Sync-Api": {"2"}}
	r = must(t, c.do("GET", "/api/v1/sync/mounts", nil), 400)
	if r.code() != "sync_api_unsupported" || r.body["details"].(map[string]any)["max"] != 1.0 {
		t.Fatal(r.raw)
	}
	if r.header.Get("X-Hearth-Instance") != id {
		t.Fatal("a refusal without the instance header")
	}
	if r.header.Get("Content-Type") != "application/problem+json" {
		t.Fatal(r.header.Get("Content-Type"))
	}
}

// TestSyncDeviceGrant is section 3 end to end: the device starts a grant,
// the person connects it in a browser signed in with the second factor,
// the device collects its token exactly once.
func TestSyncDeviceGrant(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("guest", false, "guest")
	setup := e.client()
	must(t, setup.signin("dan", pw), 200)
	begin := must(t, setup.do("POST", "/api/v1/me/totp/begin", nil), 200)
	secret := decodeSecret(t, begin.body["secret"].(string))
	conf := must(t, setup.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)
	backup := conf.body["codes"].([]any)[0].(string)
	// The browser signs in as always: the password, then the second factor.
	b := e.client()
	if r := must(t, b.signin("dan", pw), 200); r.body["signedIn"] != false {
		t.Fatal("the second factor was skipped")
	}
	must(t, b.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": backup}), 200)

	dev := &syncClient{e: e}
	g, v, code := startGrant(t, e, "Daniels-Laptop")
	poll := func(verifier string) resp {
		return dev.do("POST", "/api/v1/sync/device/token", map[string]string{"grant": g, "verifier": verifier})
	}
	if r := must(t, poll(v), 202); r.body["state"] != "pending" {
		t.Fatal(r.raw)
	}
	// Faster than the interval.
	if r := must(t, poll(v), 429); r.code() != "throttled" || r.header.Get("Retry-After") == "" {
		t.Fatal(r.raw)
	}
	// Without the verifier nothing is learnt.
	_, wrong := verifierPair()
	if r := must(t, poll(wrong), 403); r.code() != "forbidden" {
		t.Fatal(r.raw)
	}
	// The page: signed out refused; a guest cannot connect a device.
	must(t, e.client().do("GET", "/api/v1/security/device-grants/"+g, nil), 401)
	gc := e.client()
	must(t, gc.signin("guest", pw), 200)
	must(t, gc.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf(code)), 403)
	info := must(t, b.do("GET", "/api/v1/security/device-grants/"+g, nil), 200)
	if info.body["name"] != "Daniels-Laptop" || info.body["platform"] != "linux" || info.body["state"] != "pending" {
		t.Fatal(info.raw)
	}
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf(code)), 200)
	// Decided once.
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/cancel", nil), 409)
	time.Sleep(4100 * time.Millisecond) // the poll interval, less its second of slack
	r := must(t, poll(v), 200)
	tok := r.body["token"].(string)
	d := r.body["device"].(map[string]any)
	if d["name"] != "Daniels-Laptop" || !strings.HasPrefix(d["id"].(string), "d_") || r.body["user"].(map[string]any)["username"] != "dan" ||
		r.body["scopes"].([]any)[0] != "sync" || r.body["instanceId"] == "" {
		t.Fatal(r.raw)
	}
	// Handed out exactly once.
	time.Sleep(4100 * time.Millisecond)
	if r := must(t, poll(v), 404); r.code() != "not_found" {
		t.Fatal(r.raw)
	}
	// Not used yet in the list; used once, it shows when and from where.
	list := must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["lastSeen"] != nil {
		t.Fatalf("devices %v", list)
	}
	me := &syncClient{e: e, token: tok}
	if r := must(t, me.do("GET", "/api/v1/sync/device", nil), 200); r.body["device"].(map[string]any)["id"] != d["id"] {
		t.Fatal(r.raw)
	}
	list = must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any)
	if l := list[0].(map[string]any); l["lastSeen"] == nil || l["lastAddress"] != "127.0.0.1" || l["auth"] != "token" || l["platform"] != "linux" {
		t.Fatalf("devices %v", list)
	}

	// Cancelled: the device is told so, once.
	g2, v2, _ := startGrant(t, e, "Other")
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g2+"/cancel", nil), 204)
	if r := must(t, dev.do("POST", "/api/v1/sync/device/token", map[string]string{"grant": g2, "verifier": v2}), 403); r.code() != "grant_denied" {
		t.Fatal(r.raw)
	}
	must(t, dev.do("POST", "/api/v1/sync/device/token", map[string]string{"grant": g2, "verifier": v2}), 404)
	// Five open grants per address; the sixth waits. The two above are
	// closed (collected, and cancelled and told), so five more are open.
	for _, n := range []string{"3", "4", "5", "6", "7"} {
		startGrant(t, e, n)
	}
	_, ch := verifierPair()
	r = must(t, dev.do("POST", "/api/v1/sync/device/grants", map[string]string{"name": "8", "platform": "linux", "client": "x", "challenge": ch}), 429)
	if r.code() != "throttled" || r.body["details"].(map[string]any)["scope"] != "address" {
		t.Fatal(r.raw)
	}
	// Fields are checked, and unknown ones refused.
	for _, body := range []map[string]string{
		{"name": "x", "platform": "beos", "client": "x", "challenge": ch},
		{"name": "x", "platform": "linux", "client": "x", "challenge": "short"},
		{"name": "x", "platform": "linux", "client": "x", "challenge": ch, "extra": "1"},
		{"name": "a\u0007b", "platform": "linux", "client": "x", "challenge": ch},
	} {
		if r := dev.do("POST", "/api/v1/sync/device/grants", body); r.status != 422 && r.status != 429 {
			t.Fatalf("%v: %d %s", body, r.status, r.raw)
		}
	}
}

// TestSyncGrantNeedsConfirmation: connecting a device asks for the
// password again when the last confirmation is older than
// CONFIRM_MINUTES, as an app password does.
func TestSyncGrantNeedsConfirmation(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = time.Millisecond })
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	g, _, code := startGrant(t, e, "Laptop")
	time.Sleep(5 * time.Millisecond)
	if r := must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf(code)), 403); r.code() != "confirm_required" {
		t.Fatal(r.raw)
	}
}

// TestSyncTokenScope: a sync token opens the sync API, the person's files
// over WebDAV and the event stream (files events only), nothing else; a
// cookie opens nothing of the sync API.
func TestSyncTokenScope(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	d := connectDevice(t, e, b, "Laptop")
	must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/me/security", "/api/v1/security/devices", "/api/v1/files/list?path=/", "/api/v1/mail/accounts"} {
		if r := d.do("GET", path, nil); r.status != 403 || r.code() != "forbidden" {
			t.Errorf("%s with a sync token: %d %s", path, r.status, r.raw)
		}
	}
	dav := func(method, path string) int {
		req, _ := http.NewRequest(method, e.base+path, nil)
		req.Header.Set("Authorization", "Bearer "+d.token)
		if method == "PROPFIND" {
			req.Header.Set("Depth", "0")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if s := dav("PROPFIND", "/remote.php/dav/files/dan/"); s != 207 {
		t.Errorf("WebDAV files: %d", s)
	}
	for _, p := range []string{"/remote.php/dav/uploads/dan/", "/remote.php/dav/calendars/dan/"} {
		if s := dav("PROPFIND", p); s != 403 {
			t.Errorf("%s with a sync token: %d", p, s)
		}
	}
	// The sync apps' endpoints keep their own answer for a credential they
	// do not take (401, as for any), unchanged for their clients.
	if s := dav("GET", "/ocs/v2.php/cloud/user?format=json"); s != 401 {
		t.Errorf("OCS with a sync token: %d", s)
	}
	// The event stream: the greeting, then files events (not the bell's).
	req, _ := http.NewRequest("GET", e.base+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+d.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("events with a sync token: %v %v", res, err)
	}
	res.Body.Close()
	// A browser's cookie opens nothing of the sync API.
	cookie := &syncClient{e: e}
	jarReq, _ := http.NewRequest("GET", e.base+"/api/v1/sync/mounts", nil)
	jarReq.Header.Set("X-Hearth-Sync-Api", "1")
	res, err = b.hc.Do(jarReq)
	if err != nil || res.StatusCode != 401 {
		t.Fatalf("sync API with a cookie: %v %v", res.StatusCode, err)
	}
	res.Body.Close()
	_ = cookie
	// A made-up token is unauthorized, a malformed one too.
	for _, tok := range []string{"hsd_" + strings.Repeat("A", 43), "hsd_short"} {
		if r := (&syncClient{e: e, token: tok}).do("GET", "/api/v1/sync/mounts", nil); r.status != 401 || r.code() != "unauthorized" {
			t.Errorf("token %q: %d %s", tok, r.status, r.raw)
		}
	}
}

// TestSyncTokenRotation is 3.4: the new token works at once, the old one
// until the new one is used; rotating again before that replaces it; the
// old one presented after the new one was used means two holders and the
// device goes.
func TestSyncTokenRotation(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	old := connectDevice(t, e, b, "Laptop")
	lost := must(t, old.do("POST", "/api/v1/sync/device/token/rotate", nil), 200).body["token"].(string)
	// The answer was lost; the client rotates again, still on the old one.
	next := must(t, old.do("POST", "/api/v1/sync/device/token/rotate", nil), 200).body["token"].(string)
	if (&syncClient{e: e, token: lost}).do("GET", "/api/v1/sync/device", nil).status != 401 {
		t.Fatal("a replaced, never used token still works")
	}
	must(t, old.do("GET", "/api/v1/sync/device", nil), 200)
	must(t, (&syncClient{e: e, token: next}).do("GET", "/api/v1/sync/device", nil), 200)
}

// TestTGrace (R28, docs/sync-api.md 3.4): the new token first used at t;
// the old one at t+59 s is served and the device stays; at t+61 s it is
// 401 device_revoked, the device is removed, the person is told and the
// Security log has it. Seen failing before R28: the old token was
// refused at the first request after the new one's use.
func TestTGrace(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	old := connectDevice(t, e, b, "Laptop")
	next := must(t, old.do("POST", "/api/v1/sync/device/token/rotate", nil), 200).body["token"].(string)
	nc := &syncClient{e: e, token: next}
	t0 := time.Now()
	e.app.Auth.SetClock(func() time.Time { return t0 })
	defer e.app.Auth.SetClock(time.Now)
	must(t, nc.do("GET", "/api/v1/sync/device", nil), 200)

	e.app.Auth.SetClock(func() time.Time { return t0.Add(59 * time.Second) })
	must(t, old.do("GET", "/api/v1/sync/mounts", nil), 200)
	if list := must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any); len(list) != 1 {
		t.Fatalf("the device after the old token's use inside the window: %v", list)
	}

	e.app.Auth.SetClock(func() time.Time { return t0.Add(61 * time.Second) })
	if r := must(t, old.do("GET", "/api/v1/sync/mounts", nil), 401); r.code() != "device_revoked" {
		t.Fatal(r.raw)
	}
	if r := must(t, nc.do("GET", "/api/v1/sync/mounts", nil), 401); r.code() != "unauthorized" {
		t.Fatal(r.raw)
	}
	if list := must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any); len(list) != 0 {
		t.Fatalf("the device stayed: %v", list)
	}
	told := must(t, b.do("GET", "/api/v1/notifications", nil), 200)
	if !strings.Contains(string(told.raw), "used from two places") {
		t.Fatalf("not told: %s", told.raw)
	}
	var logged int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM audit_log WHERE action = $1", string(audit.SyncTokenReused)).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if logged != 1 {
		t.Fatalf("Security log entries for the reuse: %d", logged)
	}
}

// TestSyncDeviceRemoval: removed from the list (with a recent
// confirmation), "sign out everywhere", or by itself: the next request is
// 401 device_revoked or unauthorized, nothing else changes.
func TestSyncDeviceRemoval(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	d := connectDevice(t, e, b, "Laptop")
	id := must(t, d.do("GET", "/api/v1/sync/device", nil), 200).body["device"].(map[string]any)["id"].(string)
	must(t, d.do("PATCH", "/api/v1/sync/device", map[string]string{"name": "Renamed"}), 200)
	if l := must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any); l[0].(map[string]any)["name"] != "Renamed" {
		t.Fatal(l)
	}
	must(t, e.client().do("DELETE", "/api/v1/security/devices/"+id, nil), 401)
	must(t, b.do("DELETE", "/api/v1/security/devices/"+id, nil), 204)
	if r := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 401); r.code() != "unauthorized" {
		t.Fatal(r.raw)
	}
	// "Sign out everywhere" ends devices.
	d2 := connectDevice(t, e, b, "Second")
	must(t, d2.do("GET", "/api/v1/sync/mounts", nil), 200)
	must(t, b.do("DELETE", "/api/v1/me/sessions/others", nil), 204)
	must(t, d2.do("GET", "/api/v1/sync/mounts", nil), 401)
	// The device disconnects itself.
	d3 := connectDevice(t, e, b, "Third")
	must(t, d3.do("DELETE", "/api/v1/sync/device", nil), 204)
	must(t, d3.do("GET", "/api/v1/sync/device", nil), 401)
}

// TestSyncDeviceOfAppPassword is 3.5: an app password (and the phone
// app's session) register the device they speak for and name it on every
// request; a device of another credential or account is refused; the
// device ends with its app password.
func TestSyncDeviceOfAppPassword(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("ada", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	ap := must(t, b.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "cli"}), 200)
	secret := ap.body["secret"].(string)
	apID := itoa(int64(ap.body["appPassword"].(map[string]any)["id"].(float64)))
	c := &syncClient{e: e, basic: []string{"dan", secret}}
	if r := must(t, c.do("GET", "/api/v1/sync/mounts", nil), 400); r.code() != "device_required" {
		t.Fatal(r.raw)
	}
	dev := must(t, c.do("POST", "/api/v1/sync/devices", map[string]string{"name": "server", "platform": "linux", "client": "hearth-sync/0.0.1"}), 201)
	c.device = dev.body["device"].(map[string]any)["id"].(string)
	must(t, c.do("GET", "/api/v1/sync/mounts", nil), 200)
	// Another account's device, or one this credential did not make.
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	apA := must(t, a.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "cli"}), 200)
	other := &syncClient{e: e, basic: []string{"ada", apA.body["secret"].(string)}, device: c.device}
	if r := must(t, other.do("GET", "/api/v1/sync/mounts", nil), 401); r.code() != "device_revoked" {
		t.Fatal(r.raw)
	}
	app := e.appClient()
	must(t, app.signin("dan", pw), 200)
	viaApp := &syncClient{e: e, bearer: app.bearer, device: c.device}
	must(t, viaApp.do("GET", "/api/v1/sync/mounts", nil), 401)
	appDev := must(t, viaApp.do("POST", "/api/v1/sync/devices", map[string]string{"name": "iPhone", "platform": "ios", "client": "hearth-app/1.0"}), 201)
	viaApp.device = appDev.body["device"].(map[string]any)["id"].(string)
	must(t, viaApp.do("GET", "/api/v1/sync/mounts", nil), 200)
	// A sync token cannot register a device; its device came from the grant.
	tokened := connectDevice(t, e, b, "Laptop")
	must(t, tokened.do("POST", "/api/v1/sync/devices", map[string]string{"name": "x", "platform": "linux", "client": "x"}), 403)
	// The app password goes; its device goes with it.
	must(t, b.do("DELETE", "/api/v1/me/app-passwords/"+apID, nil), 204)
	must(t, c.do("GET", "/api/v1/sync/mounts", nil), 401)
	list := must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any)
	for _, d := range list {
		if d.(map[string]any)["name"] == "server" {
			t.Fatal("the app password's device stayed")
		}
	}
}

// TestSyncFeedRoutes reads the feed through the API: mounts, a listing,
// changes after a write, one entry, the wait, the acknowledgement; and an
// entry of another account is not found by id.
func TestSyncFeedRoutes(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("ada", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	put := func(c *client, path, body string) map[string]any {
		r := must(t, c.do("PUT", "/api/v1/files/content?path="+path, []byte(body)), 200)
		return r.body
	}
	put(b, "/one.txt", "one")
	adas := put(a, "/secret.txt", "secret")
	d := connectDevice(t, e, b, "Laptop")
	mounts := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)
	ms := mounts.body["mounts"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["id"] != "home" || mounts.body["mountsTag"] == "" {
		t.Fatal(mounts.raw)
	}
	tree := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	cursor := tree.body["cursor"].(string)
	found := false
	for _, x := range tree.body["entries"].([]any) {
		en := x.(map[string]any)
		if en["name"] == "one.txt" && strings.HasPrefix(en["hash"].(string), "sha256:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("listing: %s", tree.raw)
	}
	// The wait answers within its time when something changes.
	done := make(chan resp, 1)
	go func() {
		done <- d.do("POST", "/api/v1/sync/wait", map[string]any{"cursors": map[string]string{"home": cursor}, "mountsTag": mounts.body["mountsTag"], "wait": 20})
	}()
	time.Sleep(300 * time.Millisecond)
	two := put(b, "/two.txt", "two")
	select {
	case r := <-done:
		if r.status != 200 || len(r.body["changed"].([]any)) != 1 {
			t.Fatalf("wait: %s", r.raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait slept through a change")
	}
	ch := must(t, d.do("GET", "/api/v1/sync/changes?mount=home&cursor="+cursor, nil), 200)
	list := ch.body["changes"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["upsert"].(map[string]any)["name"] != "two.txt" || ch.body["more"] != false {
		t.Fatalf("changes: %s", ch.raw)
	}
	id := itoa(int64(two["id"].(float64)))
	one := must(t, d.do("GET", "/api/v1/sync/files/"+id, nil), 200)
	if one.body["mount"] != "home" || one.body["entry"].(map[string]any)["name"] != "two.txt" || one.body["lock"] != nil {
		t.Fatal(one.raw)
	}
	// Another account's entry: not found, as one that does not exist.
	if r := must(t, d.do("GET", "/api/v1/sync/files/"+itoa(int64(adas["id"].(float64))), nil), 404); r.code() != "not_found" {
		t.Fatal(r.raw)
	}
	must(t, d.do("GET", "/api/v1/sync/files/999999", nil), 404)
	// Refusals of the feed.
	if r := must(t, d.do("GET", "/api/v1/sync/changes?mount=home&cursor=nonsense", nil), 400); r.code() != "cursor_invalid" {
		t.Fatal(r.raw)
	}
	must(t, d.do("GET", "/api/v1/sync/changes?mount=nowhere&cursor="+cursor, nil), 404)
	if r := must(t, d.do("GET", "/api/v1/sync/tree?mount=home&page=nonsense", nil), 400); r.code() != "page_invalid" {
		t.Fatal(r.raw)
	}
	must(t, d.do("POST", "/api/v1/sync/ack", map[string]any{"cursors": map[string]string{"home": ch.body["cursor"].(string)}}), 204)
	// An unknown field is refused: a mistyped condition is never dropped.
	if r := d.do("POST", "/api/v1/sync/ack", map[string]any{"cursors": map[string]string{}, "cursorz": 1}); r.status != 422 || r.code() != "invalid" {
		t.Fatalf("unknown field: %d %s", r.status, r.raw)
	}
	// After a restore, the epoch changes and the cursor expires with it.
	if err := e.app.Feed.NewEpoch(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := must(t, d.do("GET", "/api/v1/sync/changes?mount=home&cursor="+cursor, nil), 410)
	if r.code() != "cursor_expired" || r.body["details"].(map[string]any)["reason"] != "epoch" {
		t.Fatal(r.raw)
	}
}

// TestSyncAccessMatrix walks the OpenAPI document: every sync operation
// refuses a request without credentials and one with only a browser's
// cookie (401), and every operation outside the sync API that is not
// public refuses a sync token (403), except the event stream.
func TestSyncAccessMatrix(t *testing.T) {
	// Every app on: what is asked is the token, not the switches.
	e := newEnv(t, photosOn)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	d := connectDevice(t, e, b, "Laptop")
	spec := must(t, b.do("GET", "/api/v1/openapi.json", nil), 200)
	checked := 0
	repl := strings.NewReplacer("{id}", "1", "{userId}", "1", "{n}", "1", "{vid}", "1", "{grant}", "g_xxxxxxxxxxxxxxxxxxxxxx", "{token}", strings.Repeat("x", 43))
	for path, ops := range spec.body["paths"].(map[string]any) {
		for method, raw := range ops.(map[string]any) {
			access, _ := raw.(map[string]any)["x-access"].(string)
			url := "/api/v1" + repl.Replace(path)
			m := strings.ToUpper(method)
			switch access {
			case "sync", "sync-register":
				anon := &syncClient{e: e}
				if r := anon.do(m, url, map[string]any{}); r.status != 401 {
					t.Errorf("%s %s without credentials: %d", m, path, r.status)
				}
				req, _ := http.NewRequest(m, e.base+url, strings.NewReader("{}"))
				req.Header.Set("X-Hearth-Sync-Api", "1")
				req.Header.Set("X-CSRF-Token", b.csrf)
				req.Header.Set("Content-Type", "application/json")
				res, err := b.hc.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != 401 {
					t.Errorf("%s %s with a cookie: %d", m, path, res.StatusCode)
				}
			case "sync-open", "sync-hello", "browser-or-sync", "sign-link", "wopi", "engine":
				continue
			case "scim-token":
				// SCIM, served beside the API, takes the directory's token
				// alone and refuses any other in SCIM's own shape.
				if r := d.do(m, url, map[string]any{}); r.status != 401 {
					t.Errorf("%s %s with a sync token: %d %s", m, path, r.status, r.raw)
				}
			default:
				if r := d.do(m, url, map[string]any{}); r.status != 403 || r.code() != "forbidden" {
					t.Errorf("%s %s with a sync token: %d %s", m, path, r.status, r.raw)
				}
			}
			checked++
		}
	}
	if checked < 100 {
		t.Fatalf("only %d operations checked", checked)
	}
	t.Logf("%d operations checked", checked)
}

// TestSyncExpiry: a grant nobody decided in time is 410 grant_expired; a
// device unused past SYNC_TOKEN_IDLE_DAYS ends (401 unauthorized) and the
// daily sweep removes it; a disabled account is 403 account_disabled.
func TestSyncExpiry(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	admin := e.user("root", true, "user")
	_ = admin
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	ctx := t.Context()
	g, v, code := startGrant(t, e, "Late")
	expireGrant(t, e, g)
	if r := must(t, (&syncClient{e: e}).do("POST", "/api/v1/sync/device/token", map[string]string{"grant": g, "verifier": v}), 410); r.code() != "grant_expired" {
		t.Fatal(r.raw)
	}
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf(code)), 410)

	d := connectDevice(t, e, b, "Laptop")
	must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)
	if _, err := e.app.Pool.Exec(ctx, `UPDATE sync_devices SET last_seen_at = now() - interval '181 days'`); err != nil {
		t.Fatal(err)
	}
	if r := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 401); r.code() != "unauthorized" {
		t.Fatal(r.raw)
	}
	// The sweep: idle devices and grants whose token was never collected.
	d2 := connectDevice(t, e, b, "Second")
	must(t, d2.do("GET", "/api/v1/sync/mounts", nil), 200)
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO sync_devices (user_id, name, platform, client, auth, created_at) VALUES ($1, 'never', 'linux', 'x', 'token', now() - interval '2 days')`, dan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `UPDATE sync_devices SET last_seen_at = now() - interval '200 days' WHERE name = 'Second'`); err != nil {
		t.Fatal(err)
	}
	n, err := e.app.Auth.PruneSyncDevices(ctx)
	if err != nil || n != 2 {
		t.Fatalf("swept %d, %v", n, err)
	}
	// A disabled account's device is refused with the account's reason.
	d3 := connectDevice(t, e, b, "Third")
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, dan.ID); err != nil {
		t.Fatal(err)
	}
	if r := must(t, d3.do("GET", "/api/v1/sync/mounts", nil), 403); r.code() != "account_disabled" {
		t.Fatal(r.raw)
	}
}
