package httpapi_test

import (
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/config"
	"hearth/internal/fault"
)

// startBrowserGrant starts a grant approved in the browser (3.1): its id
// and the verifier. Its answer must be a browser grant's: no code at all,
// two minutes, polled every two seconds.
func startBrowserGrant(t *testing.T, e *env, name string) (string, string) {
	t.Helper()
	v, ch := verifierPair()
	r := must(t, (&syncClient{e: e}).do("POST", "/api/v1/sync/device/grants",
		map[string]string{"name": name, "platform": "linux", "client": "hearth-sync/0.0.1", "challenge": ch, "approval": "browser"}), 201)
	g := r.body["grant"].(string)
	if _, has := r.body["code"]; has || r.body["expiresIn"] != 120.0 || r.body["interval"] != 2.0 ||
		!strings.HasSuffix(r.body["verifyUrl"].(string), "/connect/"+g) {
		t.Fatalf("a browser grant: %s", r.raw)
	}
	return g, v
}

// allow is the body of a browser grant's connect: Allow, nothing typed.
var allow = map[string]string{}

// grantStored reads a grant as the server keeps it.
func grantStored(t *testing.T, e *env, g string) map[string]any {
	t.Helper()
	raw, err := e.app.KV.Do(t.Context(), e.app.KV.B().Get().Key("hearth:sgrant:"+g).Build()).ToString()
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// expireGrant moves a grant's end into the past, as its minutes would.
func expireGrant(t *testing.T, e *env, g string) {
	t.Helper()
	st := grantStored(t, e, g)
	st["expires"] = time.Now().Add(-time.Second).UnixMilli()
	next, _ := json.Marshal(st)
	if err := e.app.KV.Do(t.Context(), e.app.KV.B().Set().Key("hearth:sgrant:"+g).Value(string(next)).Keepttl().Build()).Error(); err != nil {
		t.Fatal(err)
	}
}

// devicesOf is the person's device list as their browser reads it.
func devicesOf(t *testing.T, b *client) []any {
	t.Helper()
	return must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any)
}

// TestCBrowser (R33 as decided on 2026-11-27, docs/sync-api.md 3.1 to 3.3,
// 3.6): a grant approved in the browser. Allow with nothing typed makes
// one device and hands its token out once, to the verifier's holder only;
// the two kinds of grant cannot be answered as each other; everything
// that stands in front of Allow (the session, its request token, the
// page's own origin, a member's account) refuses without connecting.
// Seen failing with decideForm taken out (a code grant then connects on
// {}) and with the grant's compare-and-set replaced by a plain write (the
// Allows at once then make several devices).
func TestCBrowser(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("guest", false, "guest")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	dev := &syncClient{e: e}
	poll := func(g, v string) resp {
		return dev.do("POST", "/api/v1/sync/device/token", map[string]string{"grant": g, "verifier": v})
	}
	connect := "/connect"
	door := func(g, what string) string { return "/api/v1/security/device-grants/" + g + what }

	hello := must(t, (&syncClient{e: e, noVersion: true}).do("GET", "/api/v1/sync/hello", nil), 200)
	if !strings.Contains(string(hello.raw), `"grant-browser"`) {
		t.Fatalf("hello does not list grant-browser: %s", hello.raw)
	}

	before := time.Now()
	g, v := startBrowserGrant(t, e, "Daniels-Laptop")
	// Two minutes, kept as such on the server; no code is even made.
	st := grantStored(t, e, g)
	if life := time.UnixMilli(int64(st["expires"].(float64))).Sub(before); life < 119*time.Second || life > 121*time.Second {
		t.Fatalf("a browser grant lives %v", life)
	}
	if _, has := st["code"]; has || st["approval"] != "browser" {
		t.Fatalf("stored: %v", st)
	}
	// The page: what kind it is, and where and when the request was made.
	info := must(t, b.do("GET", door(g, ""), nil), 200)
	started := time.UnixMicro(int64(info.body["started"].(float64)))
	if info.body["approval"] != "browser" || info.body["state"] != "pending" || info.body["name"] != "Daniels-Laptop" ||
		info.body["address"] != "127.0.0.1" || info.body["sameAddress"] != true ||
		started.Before(before.Add(-time.Second)) || started.After(time.Now()) {
		t.Fatalf("the page: %s", info.raw)
	}
	// Read from another network, the same grant says so.
	other, err := e.app.Auth.GrantInfo(t.Context(), auth.Client{IP: netip.MustParseAddr("203.0.113.9")}, g)
	if err != nil || other.SameAddress {
		t.Fatalf("read from another address: %+v %v", other, err)
	}

	// What stands in front of Allow. None of these connects anything.
	must(t, e.client().do("POST", door(g, connect), allow), 401) // signed out
	gc := e.client()
	must(t, gc.signin("guest", pw), 200)
	must(t, gc.do("POST", door(g, connect), allow), 403) // a guest
	forged := *b
	forged.csrf = ""
	if r := must(t, forged.do("POST", door(g, connect), allow), 403); r.code() != "csrf" { // no request token
		t.Fatal(r.raw)
	}
	forged = *b
	forged.origin = "https://elsewhere.example"
	must(t, forged.do("POST", door(g, connect), allow), 403) // another site's page
	// A browser grant takes no code: said, not ignored, and nothing changes.
	must(t, b.do("POST", door(g, connect), codeOf("KXTR-4492")), 422)
	// Allow is a POST with a body and nothing else: reading the page, or
	// asking for connect any other way, allows nothing.
	if r := b.do("GET", door(g, connect), nil); r.status < 400 {
		t.Fatalf("GET connect: %d", r.status)
	}
	if r := b.do("POST", door(g, connect), nil); r.status < 400 {
		t.Fatalf("connect without a body: %d", r.status)
	}
	if r := must(t, poll(g, v), 202); r.body["state"] != "pending" {
		t.Fatal(r.raw)
	}
	if list := devicesOf(t, b); len(list) != 0 {
		t.Fatalf("a device was made: %v", list)
	}

	// Allow, many times at once (two tabs, a double press, a request
	// repeated): one device, one winner. The requests wait at a gate so
	// that they reach the grant together.
	var wg sync.WaitGroup
	gate := make(chan struct{})
	results := make([]int, 24)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := *b
			<-gate
			results[i] = c.do("POST", door(g, connect), allow).status
		}()
	}
	close(gate)
	wg.Wait()
	won := 0
	for _, s := range results {
		switch s {
		case 200:
			won++
		case 409:
		default:
			t.Fatalf("Allow at once: %v", results)
		}
	}
	if list := devicesOf(t, b); won != 1 || len(list) != 1 {
		t.Fatalf("Allow at once: %d succeeded, %d devices (%v)", won, len(list), results)
	}
	// Decided once: neither again nor cancelled afterwards.
	if r := must(t, b.do("POST", door(g, connect), allow), 409); r.code() != "grant_decided" {
		t.Fatal(r.raw)
	}
	must(t, b.do("POST", door(g, "/cancel"), nil), 409)
	if s := must(t, b.do("GET", door(g, ""), nil), 200).body["state"]; s != "approved" {
		t.Fatalf("state %v", s)
	}
	// The Security log says how it was approved and from where it asked;
	// the person is told of the new device.
	var approval, from string
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT details->>'approval', details->>'from' FROM audit_log WHERE action = $1",
		string(audit.SyncDeviceAdded)).Scan(&approval, &from); err != nil || approval != "browser" || from != "127.0.0.1" {
		t.Fatalf("the Security log: %q %q %v", approval, from, err)
	}
	if n := strings.Count(string(must(t, b.do("GET", "/api/v1/notifications", nil), 200).raw), "New device connected: Daniels-Laptop"); n != 1 {
		t.Fatalf("%d notices of the new device", n)
	}

	// The token goes to the verifier's holder only, once. The poll's
	// interval is the grant's two seconds (less the second of slack).
	time.Sleep(1100 * time.Millisecond)
	_, wrong := verifierPair()
	if r := must(t, poll(g, wrong), 403); r.code() != "forbidden" {
		t.Fatal(r.raw)
	}
	r := must(t, poll(g, v), 200)
	if !strings.HasPrefix(r.body["token"].(string), "hsd_") || r.body["user"].(map[string]any)["username"] != "dan" {
		t.Fatal(r.raw)
	}
	must(t, (&syncClient{e: e, token: r.body["token"].(string)}).do("GET", "/api/v1/sync/mounts", nil), 200)
	if r := must(t, poll(g, v), 404); r.code() != "not_found" {
		t.Fatal(r.raw)
	}
	// Spent: the link allows nothing more.
	must(t, b.do("POST", door(g, connect), allow), 404)

	// Polled faster than two seconds: throttled, and told the interval.
	g2, v2 := startBrowserGrant(t, e, "Fast")
	must(t, poll(g2, v2), 202)
	if r := must(t, poll(g2, v2), 429); r.code() != "throttled" || r.header.Get("Retry-After") != "2" {
		t.Fatalf("%s (Retry-After %q)", r.raw, r.header.Get("Retry-After"))
	}
	// Cancel: the device is told so.
	must(t, b.do("POST", door(g2, "/cancel"), nil), 204)
	must(t, b.do("POST", door(g2, connect), allow), 409)
	time.Sleep(1100 * time.Millisecond)
	if r := must(t, poll(g2, v2), 403); r.code() != "grant_denied" {
		t.Fatal(r.raw)
	}

	// Two minutes on: nothing to allow, and the device hears "expired".
	g3, v3 := startBrowserGrant(t, e, "Late")
	expireGrant(t, e, g3)
	if s := must(t, b.do("GET", door(g3, ""), nil), 200).body["state"]; s != "expired" {
		t.Fatalf("state %v", s)
	}
	if r := must(t, b.do("POST", door(g3, connect), allow), 410); r.code() != "grant_expired" {
		t.Fatal(r.raw)
	}
	if r := must(t, poll(g3, v3), 410); r.code() != "grant_expired" {
		t.Fatal(r.raw)
	}
	if list := devicesOf(t, b); len(list) != 1 {
		t.Fatalf("devices %v", list)
	}

	// A code grant is not allowed without its code, by the same page's
	// request: refused as a mistake, not counted as a wrong code.
	gcode, _, code := startGrant(t, e, "Server")
	if s := must(t, b.do("GET", door(gcode, ""), nil), 200).body["approval"]; s != "code" {
		t.Fatalf("approval %v", s)
	}
	must(t, b.do("POST", door(gcode, connect), allow), 422)
	if r := must(t, b.do("POST", door(gcode, connect), codeOf("AAAA-0000")), 403); r.body["details"].(map[string]any)["left"] != 4.0 {
		t.Fatalf("the form mistake was counted: %s", r.raw)
	}
	must(t, b.do("POST", door(gcode, connect), codeOf(code)), 200)

	// Asked for by name, a code grant is the same as one asked for by
	// leaving approval out; an unknown kind is refused.
	_, ch := verifierPair()
	named := must(t, dev.do("POST", "/api/v1/sync/device/grants",
		map[string]string{"name": "Named", "platform": "linux", "client": "x", "challenge": ch, "approval": "code"}), 201)
	if named.body["code"] == nil || named.body["expiresIn"] != 600.0 || named.body["interval"] != 5.0 {
		t.Fatal(named.raw)
	}
	must(t, dev.do("POST", "/api/v1/sync/device/grants",
		map[string]string{"name": "x", "platform": "linux", "client": "x", "challenge": ch, "approval": "link"}), 422)
}

// TestCBrowserLimit (3.1): browser and code grants count together against
// the five open per address, for as long as each is open: a two-minute
// browser grant started after a ten-minute code grant does not end the
// count early. Seen failing with the count's expiry set to the newest
// grant's (its key then goes after two minutes, the code grant with it).
func TestCBrowserLimit(t *testing.T) {
	e := newEnv(t)
	startGrant(t, e, "4")
	startGrant(t, e, "5")
	for _, n := range []string{"1", "2", "3"} {
		startBrowserGrant(t, e, n)
	}
	ttl, err := e.app.KV.Do(t.Context(), e.app.KV.B().Pttl().Key("hearth:sgrant-ip:127.0.0.1").Build()).AsInt64()
	if err != nil || time.Duration(ttl)*time.Millisecond < 9*time.Minute {
		t.Fatalf("the count of open grants lives %d ms (%v); a code grant lives ten minutes", ttl, err)
	}
	_, ch := verifierPair()
	for _, approval := range []string{"browser", "code"} {
		r := must(t, (&syncClient{e: e}).do("POST", "/api/v1/sync/device/grants",
			map[string]string{"name": "6", "platform": "linux", "client": "x", "challenge": ch, "approval": approval}), 429)
		if r.code() != "throttled" || r.body["details"].(map[string]any)["scope"] != "address" {
			t.Fatal(r.raw)
		}
		// Retry-After: when the first of the five runs out, a browser
		// grant's two minutes.
		if wait, _ := strconv.Atoi(r.header.Get("Retry-After")); wait < 100 || wait > 120 {
			t.Fatalf("Retry-After %q", r.header.Get("Retry-After"))
		}
	}
	// A name that would not read as it was sent: a right-to-left
	// override, a zero-width space, a line separator.
	for _, name := range []string{"Laptop\u202Ewolla", "Lap\u200Btop", "Lap\u2028top"} {
		must(t, (&syncClient{e: e}).do("POST", "/api/v1/sync/device/grants",
			map[string]string{"name": name, "platform": "linux", "client": "x", "challenge": ch, "approval": "browser"}), 422)
	}
}

// TestCNetworkLimit (3.1): open grants are counted for a whole network, an
// IPv6 subscriber's /64 whichever of its addresses asks, a told refusal
// gives its place back to that network, and how many begin in a minute is
// bounded for everybody together.
func TestCNetworkLimit(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	start := func(ip string) (id, verifier string, err error) {
		v, ch := verifierPair()
		g, err := e.app.Auth.StartGrant(t.Context(), auth.Client{IP: netip.MustParseAddr(ip)},
			auth.GrantRequest{Name: "Laptop", Platform: "linux", Client: "x", Challenge: ch})
		return g.ID, v, err
	}
	held := func(err error) bool {
		f, ok := fault.As(err)
		return ok && f.Status == 429 && f.RetryAfter > 0
	}
	first, verifier, err := start("2001:db8:1:2::1")
	if err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"2001:db8:1:2::2", "2001:db8:1:2:1::3", "2001:db8:1:2:2::4", "2001:db8:1:2:ffff::5"} {
		if _, _, err := start(ip); err != nil {
			t.Fatalf("%s: %v", ip, err)
		}
	}
	if _, _, err := start("2001:db8:1:2:abcd::6"); !held(err) {
		t.Fatalf("a sixth open grant from one network: %v", err)
	}
	if _, _, err := start("2001:db8:1:3::1"); err != nil {
		t.Fatalf("another network: %v", err)
	}
	if _, err := e.app.Auth.DecideGrant(t.Context(), first, dan.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Auth.CollectToken(t.Context(), first, verifier); !errors.Is(err, auth.ErrGrantDenied) {
		t.Fatalf("the cancelled grant's poll: %v", err)
	}
	if _, _, err := start("2001:db8:1:2:abcd::6"); err != nil {
		t.Fatalf("after one was cancelled and told: %v", err)
	}
	spend(t, e, "sync-grant-all", 1000)
	if _, _, err := start("192.0.2.9"); !held(err) {
		t.Fatalf("past the overall share: %v", err)
	}
}

// TestCBrowserNeedsConfirmation (3.2): Allow asks for the password again
// when the session's last confirmation is older than CONFIRM_MINUTES, and
// connects nothing until then.
func TestCBrowserNeedsConfirmation(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = time.Millisecond })
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	g, _ := startBrowserGrant(t, e, "Laptop")
	time.Sleep(5 * time.Millisecond)
	if r := must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", allow), 403); r.code() != "confirm_required" {
		t.Fatal(r.raw)
	}
	if s := must(t, b.do("GET", "/api/v1/security/device-grants/"+g, nil), 200).body["state"]; s != "pending" {
		t.Fatalf("state %v", s)
	}
	if list := devicesOf(t, b); len(list) != 0 {
		t.Fatalf("a device was made: %v", list)
	}
}

// TestGrantStoredBeforeKinds: a grant that was open when the server began
// to tell the two kinds apart has no kind stored. It was a code grant and
// stays one: Allow without its code is refused.
func TestGrantStoredBeforeKinds(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	g, _, code := startGrant(t, e, "Old")
	st := grantStored(t, e, g)
	delete(st, "approval")
	delete(st, "started")
	old, _ := json.Marshal(st)
	if err := e.app.KV.Do(t.Context(), e.app.KV.B().Set().Key("hearth:sgrant:"+g).Value(string(old)).Keepttl().Build()).Error(); err != nil {
		t.Fatal(err)
	}
	info := must(t, b.do("GET", "/api/v1/security/device-grants/"+g, nil), 200)
	if info.body["approval"] != "code" || time.Since(time.UnixMicro(int64(info.body["started"].(float64)))) > time.Minute {
		t.Fatal(info.raw)
	}
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", allow), 422)
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf(code)), 200)
}
