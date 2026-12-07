package httpapi_test

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
)

// sseEvent is one event of the event stream.
type sseEvent struct{ name, data string }

// openTokenStream opens the event stream with a sync token; its events arrive
// on the channel, which is closed when the stream ends.
func openTokenStream(t *testing.T, e *env, token string) (<-chan sseEvent, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", e.base+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		cancel()
		t.Fatalf("events with a sync token: %v %v", res, err)
	}
	out := make(chan sseEvent, 64)
	go func() {
		defer close(out)
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			case line == "" && ev.name != "":
				out <- ev
				ev = sseEvent{}
			}
		}
	}()
	return out, cancel
}

// TestDEnd (R32, R36; docs/sync-api.md 3.3, 3.6, 6.7): a device with an
// open event stream and an open wait is removed: both end within 5
// seconds, the wait with 401; its next request is 401 unauthorized.
// Every event the stream carried had the data `{}`; a share appearing
// sent a `mounts` event. Seen failing before R36: the stream sent a
// greeting and files events with their names and paths, no `mounts`
// event, and the stream and the wait stayed open after the removal.
func TestDEnd(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	e.user("ada", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	d := connectDevice(t, e, b, "Laptop")
	events, stop := openTokenStream(t, e, d.token)
	defer stop()

	// A file written and a share received while the stream is open.
	must(t, b.do("PUT", "/api/v1/files/content?path=/one.txt", []byte("one")), 200)
	must(t, a.do("POST", "/api/v1/files/folder", map[string]any{"path": "/For Dan"}), 201)
	shareTo(t, a, map[string]any{"path": "/For Dan", "type": "user", "withId": dan.ID, "permissions": 31})
	seen := map[string]bool{}
	deadline := time.After(10 * time.Second)
	for !seen["files"] || !seen["mounts"] {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("the stream ended early")
			}
			if ev.data != "{}" || (ev.name != "files" && ev.name != "mounts" && ev.name != "ping") {
				t.Fatalf("a sync token's stream carried %s %s", ev.name, ev.data)
			}
			seen[ev.name] = true
		case <-deadline:
			t.Fatalf("events seen: %v (want files and mounts)", seen)
		}
	}

	mounts := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)
	tree := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	waited := make(chan resp, 1)
	go func() {
		waited <- d.do("POST", "/api/v1/sync/wait", map[string]any{"cursors": map[string]string{"home": tree.body["cursor"].(string)},
			"mountsTag": mounts.body["mountsTag"], "wait": 55})
	}()
	time.Sleep(500 * time.Millisecond)
	id := must(t, d.do("GET", "/api/v1/sync/device", nil), 200).body["device"].(map[string]any)["id"].(string)
	removed := time.Now()
	must(t, b.do("DELETE", "/api/v1/security/devices/"+id, nil), 204)

	select {
	case r := <-waited:
		if r.status != 401 {
			t.Fatalf("the open wait after the device's removal: %d %s", r.status, r.raw)
		}
	case <-time.After(5*time.Second - time.Since(removed)):
		t.Fatal("the wait outlived the device by 5 seconds")
	}
	for ended := false; !ended; {
		select {
		case ev, ok := <-events:
			if !ok {
				ended = true
				break
			}
			if ev.data != "{}" {
				t.Fatalf("a sync token's stream carried %s %s", ev.name, ev.data)
			}
		case <-time.After(5*time.Second - time.Since(removed)):
			t.Fatal("the stream outlived the device by 5 seconds")
		}
	}
	if r := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 401); r.code() != "unauthorized" {
		t.Fatal(r.raw)
	}
}

// TestCCode (R33, docs/sync-api.md 3.2, 3.6): a grant's page read returns
// no code; connect without the code or with a wrong one connects nothing;
// the fifth wrong code denies the grant; the right code, with spaces, a
// dash or lower case as typed, connects. Seen failing before R33: the
// page's read returned the code and connect needed none.
func TestCCode(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	dev := &syncClient{e: e}

	g, v, code := startGrant(t, e, "Laptop")
	info := must(t, b.do("GET", "/api/v1/security/device-grants/"+g, nil), 200)
	if _, has := info.body["code"]; has || strings.Contains(string(info.raw), code) {
		t.Fatalf("the page's read carries the code: %s", info.raw)
	}
	if r := b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", nil); r.status < 400 {
		t.Fatalf("connect without a code: %d %s", r.status, r.raw)
	}
	for left := 4; left >= 1; left-- {
		r := must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf("AAAA-0000")), 403)
		if r.code() != "grant_code" || r.body["details"].(map[string]any)["left"] != float64(left) {
			t.Fatalf("a wrong code with %d left: %s", left, r.raw)
		}
	}
	if list := must(t, b.do("GET", "/api/v1/security/devices", nil), 200).body["devices"].([]any); len(list) != 0 {
		t.Fatalf("a device was made: %v", list)
	}
	// The fifth: the grant is denied, and the device is told so.
	if r := must(t, b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf("AAAA-0000")), 403); r.code() != "grant_code" {
		t.Fatal(r.raw)
	}
	if r := must(t, dev.do("POST", "/api/v1/sync/device/token", map[string]string{"grant": g, "verifier": v}), 403); r.code() != "grant_denied" {
		t.Fatal(r.raw)
	}
	if r := b.do("POST", "/api/v1/security/device-grants/"+g+"/connect", codeOf(code)); r.status == 200 {
		t.Fatal("a denied grant connected with the right code")
	}

	// Typed loosely: lower case, spaces, no dash.
	g2, _, code2 := startGrant(t, e, "Desktop")
	typed := " " + strings.ToLower(strings.ReplaceAll(code2, "-", " ")) + " "
	must(t, b.do("POST", "/api/v1/security/device-grants/"+g2+"/connect", codeOf(typed)), 200)
}

// TestUGuest (R34, docs/sync-api.md 3.5): a guest's app password, a
// guest's app session and a token of a device made before the account
// became a guest's open nothing of the sync API: POST /sync/devices and
// GET /sync/mounts are 403 forbidden, and the token opens neither the
// event stream nor WebDAV. Seen failing before R34 (a guest's app
// password registered a device and listed its mounts), and for the
// token on the event stream and WebDAV before the refusal moved into
// auth.
func TestUGuest(t *testing.T) {
	e := newEnv(t)
	// A guest makes no app password (TestGuestOnlyMailedCodes): this one
	// was made while the account was a member's, before it became a
	// guest's.
	e.user("guest", false, "user")
	g := e.client()
	must(t, g.signin("guest", pw), 200)
	ap := must(t, g.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "cli"}), 200)
	if _, err := e.app.Pool.Exec(context.Background(), "UPDATE users SET kind = 'guest' WHERE username = 'guest'"); err != nil {
		t.Fatal(err)
	}
	app := e.appClient()
	must(t, app.signin("guest", pw), 200)
	for _, c := range []*syncClient{{e: e, basic: []string{"guest", ap.body["secret"].(string)}}, {e: e, bearer: app.bearer}} {
		if r := must(t, c.do("POST", "/api/v1/sync/devices", map[string]string{"name": "x", "platform": "linux", "client": "x"}), 403); r.code() != "forbidden" {
			t.Fatal(r.raw)
		}
		c.device = "d_1"
		if r := must(t, c.do("GET", "/api/v1/sync/mounts", nil), 403); r.code() != "forbidden" {
			t.Fatal(r.raw)
		}
	}

	// A person's device, then the account made a guest's.
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	d := connectDevice(t, e, b, "Laptop")
	if _, err := e.app.Pool.Exec(context.Background(), "UPDATE users SET kind = 'guest' WHERE username = 'dan'"); err != nil {
		t.Fatal(err)
	}
	if r := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 403); r.code() != "forbidden" {
		t.Fatal(r.raw)
	}
	for _, path := range []string{"/api/v1/events", "/remote.php/dav/files/dan/"} {
		req, _ := http.NewRequest("GET", e.base+path, nil)
		if strings.HasPrefix(path, "/remote.php") {
			req.Method = "PROPFIND"
			req.Header.Set("Depth", "0")
		}
		req.Header.Set("Authorization", "Bearer "+d.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("a guest's sync token on %s: %d", path, res.StatusCode)
		}
	}
}

// TestMDownMounts (R31, docs/sync-api.md section 4): when the mounts
// cannot be read whole (the database fails), /sync/mounts answers 503
// `unavailable` with Retry-After and nothing else, never a shorter list.
// Seen failing (500) with the mapping taken away.
func TestMDownMounts(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	d := connectDevice(t, e, b, "Laptop")
	must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)
	ctx := context.Background()
	// One table the mounts are read from, gone for a moment: the
	// database's failure as a reader of the mounts meets it.
	if _, err := e.app.Pool.Exec(ctx, "ALTER TABLE share_mounts RENAME TO share_mounts_away"); err != nil {
		t.Fatal(err)
	}
	r := d.do("GET", "/api/v1/sync/mounts", nil)
	if _, err := e.app.Pool.Exec(ctx, "ALTER TABLE share_mounts_away RENAME TO share_mounts"); err != nil {
		t.Fatal(err)
	}
	if r.status != 503 || r.code() != "unavailable" || r.header.Get("Retry-After") == "" {
		t.Fatalf("mounts that cannot be read: %d %s", r.status, r.raw)
	}
	if _, has := r.body["mounts"]; has {
		t.Fatalf("a 503 carried a list: %s", r.raw)
	}
	must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)
}

// TestDEndApp (R36, docs/sync-api.md 3.5, 3.6): the phone app's device
// ends with its session: an open wait of that device ends within 5
// seconds of the app's sign-out, with 401. Seen failing when the check
// looked only at the device's row.
func TestDEndApp(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	app := e.appClient()
	must(t, app.signin("dan", pw), 200)
	c := &syncClient{e: e, bearer: app.bearer}
	dev := must(t, c.do("POST", "/api/v1/sync/devices", map[string]string{"name": "iPhone", "platform": "ios", "client": "hearth-app/1.0"}), 201)
	c.device = dev.body["device"].(map[string]any)["id"].(string)
	mounts := must(t, c.do("GET", "/api/v1/sync/mounts", nil), 200)
	tree := must(t, c.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	waited := make(chan resp, 1)
	go func() {
		waited <- c.do("POST", "/api/v1/sync/wait", map[string]any{"cursors": map[string]string{"home": tree.body["cursor"].(string)},
			"mountsTag": mounts.body["mountsTag"], "wait": 55})
	}()
	time.Sleep(500 * time.Millisecond)
	out := time.Now()
	must(t, app.do("POST", "/api/v1/auth/signout", nil), 204)
	select {
	case r := <-waited:
		if r.status != 401 {
			t.Fatalf("the wait after the app's sign-out: %d %s", r.status, r.raw)
		}
	case <-time.After(5*time.Second - time.Since(out)):
		t.Fatal("the wait outlived the app's session by 5 seconds")
	}
}

// TestReuseToldOnce (R28, 3.4): many requests with a token reused after
// its window, at once: the device is removed, and the person is told
// once and the Security log has one entry. Seen failing (two or more of
// each) when every request that found the old token recorded it, whether
// or not its own removal of the device found it still there.
func TestReuseToldOnce(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	old := connectDevice(t, e, b, "Laptop")
	next := must(t, old.do("POST", "/api/v1/sync/device/token/rotate", nil), 200).body["token"].(string)
	t0 := time.Now()
	e.app.Auth.SetClock(func() time.Time { return t0 })
	defer e.app.Auth.SetClock(time.Now)
	must(t, (&syncClient{e: e, token: next}).do("GET", "/api/v1/sync/device", nil), 200)
	e.app.Auth.SetClock(func() time.Time { return t0.Add(2 * time.Minute) })
	done := make(chan int, 12)
	for range 12 {
		go func() { done <- old.do("GET", "/api/v1/sync/device", nil).status }()
	}
	for range 12 {
		if s := <-done; s != 401 {
			t.Fatalf("a reused token answered %d", s)
		}
	}
	var logged int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM audit_log WHERE action = $1", string(audit.SyncTokenReused)).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	told := strings.Count(string(must(t, b.do("GET", "/api/v1/notifications", nil), 200).raw), "used from two places")
	if logged != 1 || told != 1 {
		t.Fatalf("one reuse: %d Security log entries, %d notices", logged, told)
	}
}
