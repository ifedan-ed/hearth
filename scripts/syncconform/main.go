// Command syncconform checks a Hearth server against the sync API's
// contract (docs/sync-api.md, version 1), end to end, as a client would:
// discovery, the device grant of both kinds (approved in the browser, and
// with the code a device without a browser shows; the browser's half done
// through the web API with the person's password), listings, the feed after each kind of
// write, the sync API's own writes and content reads with their
// conditions (sections 7 to 9), the device's epoch on every write (8.1),
// the waits, every refusal it can provoke, cursor expiry, rotation and a
// removed device. It is the reference the sync
// engine's simulated server is checked against: each check names the
// contract's section.
//
//	syncconform --url URL --user NAME --password-file FILE [--epoch-cmd CMD]
//	            [--sharer NAME --sharer-password-file FILE]
//
// The account should be a temporary one made for the run (it creates and
// deletes files, devices and an app password in it). --sharer names a
// second temporary account, which shares a folder with the first, for
// the checks that need a mount on another storage (8.1, changelog (m));
// without it they are skipped. --epoch-cmd, on a
// throwaway server only, is the command that gives every storage a new
// epoch (`hearth sync new-epoch` with the server's settings); without it
// the expiry check is skipped. scripts/test-sync-api.sh runs it.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

func main() {
	base := flag.String("url", "", "the server's address, e.g. https://hearth.example.com")
	user := flag.String("user", "", "the temporary account's username")
	pwFile := flag.String("password-file", "", "a file holding its password")
	epochCmd := flag.String("epoch-cmd", "", "a throwaway server's new-epoch command (empty: skip that check)")
	sharer := flag.String("sharer", "", "a second temporary account's username, to share a folder with the first (empty: skip those checks)")
	sharerPwFile := flag.String("sharer-password-file", "", "a file holding the second account's password")
	uploadMiB := flag.Int("upload-mib", 24, "the size of the file sent in an upload session, in MiB")
	blocksMiB := flag.Int("blocks-mib", 64, "the size of the file sent by blocks, in MiB")
	flag.Parse()
	if *base == "" || *user == "" || *pwFile == "" {
		flag.Usage()
		os.Exit(2)
	}
	pw, err := os.ReadFile(*pwFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	r := &run{base: strings.TrimRight(*base, "/"), user: *user, password: strings.TrimSpace(string(pw)), epochCmd: *epochCmd, uploadMiB: *uploadMiB, blocksMiB: *blocksMiB}
	if *sharer != "" {
		spw, err := os.ReadFile(*sharerPwFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		r.sharer, r.sharerPassword = *sharer, strings.TrimSpace(string(spw))
	}
	r.all()
	fmt.Printf("\n%d checks, %d failed\n", r.passed+r.failed, r.failed)
	if r.failed > 0 {
		os.Exit(1)
	}
}

// run is one conformance run: the browser (cookies), the device's token,
// and the tally.
type run struct {
	base, user, password, epochCmd string
	sharer, sharerPassword         string
	uploadMiB, blocksMiB           int
	browser                        *http.Client
	csrf                           string
	token                          string
	passed, failed                 int
}

// check records one expectation, named by the contract's section.
func (r *run) check(section, what string, ok bool, detail ...any) bool {
	if ok {
		r.passed++
		fmt.Printf("ok    %-6s %s\n", section, what)
	} else {
		r.failed++
		fmt.Printf("FAIL  %-6s %s %s\n", section, what, fmt.Sprint(detail...))
	}
	return ok
}

// answer is one response: status, headers, the JSON body.
type answer struct {
	status int
	header http.Header
	body   map[string]any
	raw    []byte
}

func (a answer) code() string { s, _ := a.body["code"].(string); return s }

func (a answer) details() map[string]any { d, _ := a.body["details"].(map[string]any); return d }

func (a answer) String() string { return fmt.Sprintf("(%d %s)", a.status, bytes.TrimSpace(a.raw)) }

// req is one request's shape.
type req struct {
	method, path string
	body         any               // JSON, or []byte as it is
	header       map[string]string // added
	auth         string            // "token" (default), "none", "basic:<user>:<pw>", "bearer:<token>"
	noVersion    bool
}

func (r *run) do(q req) answer {
	var rd io.Reader
	switch b := q.body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	hr, _ := http.NewRequest(q.method, r.base+q.path, rd)
	if _, ok := q.body.([]byte); ok {
		hr.Header.Set("Content-Type", "application/octet-stream")
	} else if rd != nil {
		hr.Header.Set("Content-Type", "application/json")
	}
	hr.Header.Set("User-Agent", "hearth-sync/0.0.0 (linux; syncconform)")
	if !q.noVersion {
		hr.Header.Set("X-Hearth-Sync-Api", "1")
	}
	switch {
	case q.auth == "none":
	case strings.HasPrefix(q.auth, "basic:"):
		parts := strings.SplitN(strings.TrimPrefix(q.auth, "basic:"), ":", 2)
		hr.SetBasicAuth(parts[0], parts[1])
	case strings.HasPrefix(q.auth, "bearer:"):
		hr.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(q.auth, "bearer:"))
	default:
		if r.token != "" {
			hr.Header.Set("Authorization", "Bearer "+r.token)
		}
	}
	for k, v := range q.header {
		hr.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		return answer{status: -1, raw: []byte(err.Error())}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	a := answer{status: res.StatusCode, header: res.Header, raw: raw}
	_ = json.Unmarshal(raw, &a.body)
	return a
}

// web is a request of the browser: the person's session and CSRF token.
func (r *run) web(method, path string, body any) answer {
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	hr, _ := http.NewRequest(method, r.base+path, rd)
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Origin", r.base)
	hr.Header.Set("X-CSRF-Token", r.csrf)
	res, err := r.browser.Do(hr)
	if err != nil {
		return answer{status: -1, raw: []byte(err.Error())}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	a := answer{status: res.StatusCode, header: res.Header, raw: raw}
	_ = json.Unmarshal(raw, &a.body)
	if tok, ok := a.body["csrf"].(string); ok && tok != "" {
		r.csrf = tok
	}
	return a
}

// dav is a WebDAV request with the device's token (it opens the
// person's files there too, 3.3): how this run changes files behind the
// sync API's back, as another client would.
func (r *run) dav(method, p string, body []byte, header map[string]string) int {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	hr, _ := http.NewRequest(method, r.base+"/remote.php/dav/files/"+url.PathEscape(r.user)+p, rd)
	hr.Header.Set("Authorization", "Bearer "+r.token)
	for k, v := range header {
		hr.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		return -1
	}
	res.Body.Close()
	return res.StatusCode
}

func verifierPair() (string, string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	v := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(v))
	return v, base64.RawURLEncoding.EncodeToString(sum[:])
}

func (r *run) signInBrowser() bool {
	jar, _ := cookiejar.New(nil)
	r.browser = &http.Client{Jar: jar}
	a := r.web("POST", "/api/v1/auth/signin", map[string]string{"login": r.user, "password": r.password})
	return r.check("3.2", "the person signs in in the browser", a.status == 200 && a.body["signedIn"] == true, a)
}

// all runs every check in order; each part leaves the account as it
// found it as far as it can.
func (r *run) all() {
	instance := r.hello()
	if !r.signInBrowser() {
		return
	}
	if !r.grant(instance) {
		return
	}
	r.deviceSelf()
	mount := r.mounts()
	if mount == nil {
		return
	}
	cursor := r.listing(mount)
	cursor = r.feedAfterWrites(mount, cursor)
	r.feedRefusals(mount, cursor)
	cursor = r.writes(mount, cursor)
	r.waits(mount, cursor)
	r.appPasswordDevice()
	r.expiry(mount, cursor)
	r.uploads(mount)
	r.blocks(mount)
	r.epochWrites(mount)
	r.rotation()
	r.removal()
}

// hello is section 2, and 1.2's version header.
func (r *run) hello() string {
	a := r.do(req{method: "GET", path: "/api/v1/sync/hello", noVersion: true, auth: "none"})
	id, _ := a.body["instanceId"].(string)
	r.check("2", "hello answers without sign-in", a.status == 200 && len(id) == 36, a)
	r.check("1.9", "X-Hearth-Instance is the instance's id", a.header.Get("X-Hearth-Instance") == id && id != "")
	api, _ := a.body["api"].(map[string]any)
	r.check("2", "api range 1 to 1", api["min"] == 1.0 && api["max"] == 1.0, a)
	feats, _ := a.body["features"].([]any)
	r.check("2", "features list feed, wait, uploads, hashes, copy, exec and blocks", contains(feats, "feed") && contains(feats, "wait") &&
		contains(feats, "uploads") && contains(feats, "hashes") && contains(feats, "copy") && contains(feats, "exec") && contains(feats, "blocks"), a)
	r.check("2", "features list grant-browser", contains(feats, "grant-browser"), a)
	r.check("2", "features list epoch-writes", contains(feats, "epoch-writes"), a)
	lim, _ := a.body["limits"].(map[string]any)
	r.check("21.2", "the limits of block transfer: cdc1, 8 MiB and a byte, 100000 chunks, 8 sources", lim["blocksChunker"] == "cdc1" &&
		lim["blocksMinFile"] == 8388609.0 && lim["blocksChunksMax"] == 100000.0 && lim["blocksSourcesMax"] == 8.0, lim)
	limits, _ := a.body["limits"].(map[string]any)
	all := true
	for _, k := range []string{"pageMax", "waitMax", "bodyMax", "chunkMin", "chunkMax", "chunksMax", "uploadTtl", "nameBytesMax", "hashesMax", "goneDays", "tokenRotateDays"} {
		if _, ok := limits[k]; !ok {
			all = false
		}
	}
	r.check("2", "every limit is given", all, a)
	b := r.do(req{method: "GET", path: "/api/v1/sync/mounts", noVersion: true, auth: "none"})
	r.check("1.2", "a request without the version header: 400 sync_api_required", b.status == 400 && b.code() == "sync_api_required", b)
	c := r.do(req{method: "GET", path: "/api/v1/sync/mounts", header: map[string]string{"X-Hearth-Sync-Api": "2"}, auth: "none"})
	r.check("1.2", "an unknown version: 400 sync_api_unsupported with min and max", c.status == 400 && c.code() == "sync_api_unsupported" && c.details()["max"] == 1.0, c)
	r.check("1.8", "errors are problem+json", strings.HasPrefix(c.header.Get("Content-Type"), "application/problem+json"), c.header.Get("Content-Type"))
	d := r.do(req{method: "GET", path: "/api/v1/sync/mounts", auth: "none"})
	r.check("1.3", "no credentials: 401 unauthorized", d.status == 401 && d.code() == "unauthorized", d)
	return id
}

// startGrant is 3.1 as a device: approval is "browser", "code", or empty
// to leave the field out as a client built before it does. It answers the
// grant's id, the verifier kept, and the whole answer.
func (r *run) startGrant(name, approval string) (string, string, answer) {
	v, ch := verifierPair()
	body := map[string]string{"name": name, "platform": "linux", "client": "syncconform/0.0.0", "challenge": ch}
	if approval != "" {
		body["approval"] = approval
	}
	a := r.do(req{method: "POST", path: "/api/v1/sync/device/grants", auth: "none", body: body})
	g, _ := a.body["grant"].(string)
	return g, v, a
}

// poll is 3.3: the device asking for its token.
func (r *run) poll(grant, verifier string) answer {
	return r.do(req{method: "POST", path: "/api/v1/sync/device/token", auth: "none", body: map[string]string{"grant": grant, "verifier": verifier}})
}

// grant is section 3.1 to 3.3 for both kinds of grant. The device the
// rest of the run uses is the one approved in the browser, the ordinary
// way.
func (r *run) grant(instance string) bool {
	r.codeGrant(instance)
	return r.browserGrant(instance)
}

// browserGrant is a grant approved in the browser (3.1 `approval:
// "browser"`, 3.2, 3.6): Allow with nothing typed.
func (r *run) browserGrant(instance string) bool {
	g, v, a := r.startGrant("syncconform", "browser")
	_, coded := a.body["code"]
	if !r.check("3.1", "a browser grant starts: 201 with grant and verifyUrl, no code, 120 seconds, polled every 2", a.status == 201 && g != "" &&
		strings.HasSuffix(fmt.Sprint(a.body["verifyUrl"]), "/connect/"+g) && !coded && a.body["expiresIn"] == 120.0 && a.body["interval"] == 2.0, a) {
		return false
	}
	p := r.poll(g, v)
	r.check("3.3", "nobody decided: 202 pending", p.status == 202 && p.body["state"] == "pending", p)
	p = r.poll(g, v)
	r.check("3.3", "polled faster than its interval: 429 throttled", p.status == 429 && p.code() == "throttled", p)
	info := r.web("GET", "/api/v1/security/device-grants/"+g, nil)
	_, same := info.body["sameAddress"].(bool)
	started, _ := info.body["started"].(float64)
	age := time.Since(time.UnixMicro(int64(started)))
	r.check("3.6", "the page: approval browser, pending, the request's address and time, whether it is this browser's",
		info.status == 200 && info.body["approval"] == "browser" && info.body["state"] == "pending" &&
			info.body["address"] != "" && info.body["address"] != nil && same && age > -time.Minute && age < 2*time.Minute, info)
	w := r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{"code": "AAAA-0000"})
	r.check("3.6", "a code sent to a browser grant: 422 invalid", w.status == 422 && w.code() == "invalid", w)
	signedOut := r.do(req{method: "POST", path: "/api/v1/security/device-grants/" + g + "/connect", auth: "none", body: map[string]string{},
		header: map[string]string{"Origin": r.base}})
	r.check("3.2", "Allow without the person's session: 401", signedOut.status == 401, signedOut)
	c := r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{})
	if !r.check("3.2", "Allow, with nothing typed", c.status == 200, c) {
		return false
	}
	c = r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{})
	r.check("3.6", "allowed again: 409 grant_decided", c.status == 409 && c.code() == "grant_decided", c)
	time.Sleep(1100 * time.Millisecond)
	_, other := verifierPair()
	p = r.poll(g, other)
	r.check("3.3", "another verifier after Allow: 403 forbidden", p.status == 403 && p.code() == "forbidden", p)
	p = r.poll(g, v)
	tok, _ := p.body["token"].(string)
	user, _ := p.body["user"].(map[string]any)
	scopes, _ := p.body["scopes"].([]any)
	r.check("3.3", "the token: hsd_ and 43 characters, scopes sync, the instance, the account that allowed", p.status == 200 && strings.HasPrefix(tok, "hsd_") && len(tok) == 47 &&
		contains(scopes, "sync") && p.body["instanceId"] == instance && user["username"] == r.user, p)
	r.token = tok
	p = r.poll(g, v)
	r.check("3.3", "handed out once: then 404 not_found", p.status == 404 && p.code() == "not_found", p)
	g2, v2, _ := r.startGrant("syncconform cancelled", "browser")
	r.web("POST", "/api/v1/security/device-grants/"+g2+"/cancel", nil)
	p = r.poll(g2, v2)
	r.check("3.3", "cancelled: 403 grant_denied", p.status == 403 && p.code() == "grant_denied", p)
	_, _, bad := r.startGrant("syncconform unknown", "link")
	r.check("3.1", "an unknown approval: 422 invalid", bad.status == 422 && bad.code() == "invalid", bad)
	return tok != ""
}

// codeGrant is a grant for a device without a browser (3.1 with no
// `approval`, which is `code`; 3.2, 3.6): the person types the code the
// device shows. Its device is disconnected again at the end.
func (r *run) codeGrant(instance string) {
	g, v, a := r.startGrant("syncconform code", "")
	if !r.check("3.1", "a grant without approval is a code grant: 201 with grant, code, verifyUrl, 600 seconds, polled every 5", a.status == 201 && g != "" &&
		strings.HasSuffix(fmt.Sprint(a.body["verifyUrl"]), "/connect/"+g) && a.body["code"] != nil && a.body["expiresIn"] == 600.0 && a.body["interval"] == 5.0, a) {
		return
	}
	poll := r.poll
	p := poll(g, v)
	r.check("3.3", "nobody decided: 202 pending", p.status == 202 && p.body["state"] == "pending", p)
	p = poll(g, v)
	r.check("3.3", "polled faster than the interval: 429 throttled", p.status == 429 && p.code() == "throttled", p)
	_, other := verifierPair()
	p = poll(g, other)
	r.check("3.3", "a verifier that does not match: 403 forbidden", p.status == 403 && p.code() == "forbidden", p)
	info := r.web("GET", "/api/v1/security/device-grants/"+g, nil)
	_, shown := info.body["code"]
	r.check("3.2", "the page shows the device's name and approval code, never the code itself", info.status == 200 && info.body["name"] == "syncconform code" &&
		info.body["approval"] == "code" && !shown && !strings.Contains(string(info.raw), fmt.Sprint(a.body["code"])), info)
	n := r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{})
	r.check("3.6", "a code grant allowed without its code: 422 invalid, not counted", n.status == 422 && n.code() == "invalid", n)
	w := r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{"code": "AAAA-0000"})
	r.check("3.6", "a wrong code: 403 grant_code with the tries left", w.status == 403 && w.code() == "grant_code" && w.details()["left"] == 4.0, w)
	c := r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{"code": fmt.Sprint(a.body["code"])})
	if !r.check("3.2", "Connect with the code the device shows", c.status == 200, c) {
		return
	}
	time.Sleep(4100 * time.Millisecond)
	p = poll(g, v)
	tok, _ := p.body["token"].(string)
	r.check("3.3", "a code grant's token", p.status == 200 && strings.HasPrefix(tok, "hsd_") && len(tok) == 47 && p.body["instanceId"] == instance, p)
	// Its device has done its part: disconnected by itself (3.6).
	r.token = tok
	d := r.do(req{method: "DELETE", path: "/api/v1/sync/device"})
	r.check("3.6", "the code grant's device disconnects itself", d.status == 204, d)
	r.token = ""
}

// deviceSelf is 3.6 for the device itself.
func (r *run) deviceSelf() {
	a := r.do(req{method: "GET", path: "/api/v1/sync/device"})
	r.check("3.6", "GET /sync/device", a.status == 200, a)
	b := r.do(req{method: "PATCH", path: "/api/v1/sync/device", body: map[string]string{"name": "syncconform renamed"}})
	d, _ := b.body["device"].(map[string]any)
	r.check("3.6", "PATCH /sync/device renames it", b.status == 200 && d["name"] == "syncconform renamed", b)
	// Only this run's own device is looked at: the account may hold
	// devices that were registered and never used, whose lastSeen is null
	// and lastAddress empty, and that is correct for them.
	list := r.web("GET", "/api/v1/security/devices", nil)
	var mine map[string]any
	devs, _ := list.body["devices"].([]any)
	for _, x := range devs {
		if dv, ok := x.(map[string]any); ok && d != nil && dv["id"] == d["id"] {
			mine = dv
		}
	}
	r.check("3.6", "the person's list shows it, last seen and from where", mine != nil && mine["name"] == "syncconform renamed" &&
		mine["lastSeen"] != nil && str(mine, "lastAddress") != "", list)
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/me/security"} {
		x := r.do(req{method: "GET", path: path})
		r.check("3.3", "a sync token does not open "+path+": 403", x.status == 403, x)
	}
}

// mounts is section 4; it returns the home mount.
func (r *run) mounts() map[string]any {
	a := r.do(req{method: "GET", path: "/api/v1/sync/mounts"})
	ms, _ := a.body["mounts"].([]any)
	var home map[string]any
	for _, m := range ms {
		if mm := m.(map[string]any); mm["id"] == "home" {
			home = mm
		}
	}
	r.check("4", "mounts: the home mount, with a tag", a.status == 200 && home != nil && a.body["mountsTag"] != "", a)
	return home
}

// listing is 6.4: a whole listing in small pages, then its cursor.
func (r *run) listing(m map[string]any) string {
	seen := map[string]bool{}
	page, cursor := "", ""
	pages := 0
	for {
		q := "/api/v1/sync/tree?mount=home&limit=2"
		if page != "" {
			q += "&page=" + url.QueryEscape(page)
		}
		a := r.do(req{method: "GET", path: q})
		if !r.check("6.4", fmt.Sprintf("tree page %d", pages+1), a.status == 200, a) {
			return ""
		}
		pages++
		if cursor == "" {
			cursor, _ = a.body["cursor"].(string)
		} else if a.body["cursor"] != cursor {
			r.check("6.4", "every page carries the first page's cursor", false, a)
		}
		for _, e := range a.body["entries"].([]any) {
			seen[e.(map[string]any)["id"].(string)] = true
		}
		next, _ := a.body["page"].(string)
		if next == "" {
			break
		}
		page = next
	}
	r.check("6.4", "the listing includes the mount's root", seen[m["root"].(string)])
	return cursor
}

// changes reads the feed from cursor until more is false.
func (r *run) changes(cursor string) ([]map[string]any, string, answer) {
	var out []map[string]any
	for {
		a := r.do(req{method: "GET", path: "/api/v1/sync/changes?mount=home&cursor=" + url.QueryEscape(cursor)})
		if a.status != 200 {
			return out, cursor, a
		}
		for _, c := range a.body["changes"].([]any) {
			out = append(out, c.(map[string]any))
		}
		cursor = a.body["cursor"].(string)
		if a.body["more"] != true {
			return out, cursor, a
		}
	}
}

// upsertNamed finds the upsert of a name among changes.
func upsertNamed(cs []map[string]any, name string) map[string]any {
	for _, c := range cs {
		if u, ok := c["upsert"].(map[string]any); ok && u["name"] == name {
			return u
		}
	}
	return nil
}

func goneOf(cs []map[string]any, id string) map[string]any {
	for _, c := range cs {
		if g, ok := c["gone"].(map[string]any); ok && g["id"] == id {
			return g
		}
	}
	return nil
}

// feedAfterWrites is 6.3 and 6.10: each kind of write by another client
// (WebDAV here) shows in the feed as the contract says.
func (r *run) feedAfterWrites(m map[string]any, cursor string) string {
	dir := fmt.Sprintf("/syncconform-%d", time.Now().UnixNano())
	r.dav("MKCOL", dir, nil, nil)
	cs, cursor, a := r.changes(cursor)
	folder := upsertNamed(cs, dir[1:])
	r.check("6.10", "a folder made: an upsert, type folder, no etag", folder != nil && folder["type"] == "folder" && folder["etag"] == nil, a)
	r.dav("PUT", dir+"/a.txt", []byte("alpha"), nil)
	cs, cursor, a = r.changes(cursor)
	file := upsertNamed(cs, "a.txt")
	sum := sha256.Sum256([]byte("alpha"))
	want := fmt.Sprintf("sha256:%x", sum)
	r.check("6.10", "a file made: an upsert with its size and hash", file != nil && file["size"] == 5.0 && file["hash"] == want, a)
	if file == nil {
		return cursor
	}
	r.dav("PUT", dir+"/a.txt", []byte("beta!"), nil)
	cs, cursor, a = r.changes(cursor)
	changed := upsertNamed(cs, "a.txt")
	r.check("6.10", "content changed: same id, new etag and hash", changed != nil && changed["id"] == file["id"] && changed["etag"] != file["etag"] && changed["hash"] != file["hash"], a)
	r.dav("MOVE", dir+"/a.txt", nil, map[string]string{"Destination": r.base + "/remote.php/dav/files/" + url.PathEscape(r.user) + dir + "/b.txt"})
	cs, cursor, a = r.changes(cursor)
	moved := upsertNamed(cs, "b.txt")
	r.check("6.10", "renamed: same id, new name, no marker", moved != nil && moved["id"] == file["id"] && goneOf(cs, file["id"].(string)) == nil, a)
	one := r.do(req{method: "GET", path: "/api/v1/sync/files/" + file["id"].(string)})
	e, _ := one.body["entry"].(map[string]any)
	r.check("6.5", "one entry by id", one.status == 200 && one.body["mount"] == "home" && e["name"] == "b.txt", one)
	r.dav("DELETE", dir+"/b.txt", nil, nil)
	cs, cursor, a = r.changes(cursor)
	g := goneOf(cs, file["id"].(string))
	r.check("6.10", "deleted with a trash: gone, trashed", g != nil && g["reason"] == "trashed", a)
	x := r.do(req{method: "GET", path: "/api/v1/sync/files/" + file["id"].(string)})
	r.check("6.5", "an entry in the trash: 404", x.status == 404 && x.code() == "not_found", x)
	r.dav("DELETE", dir, nil, nil)
	_, cursor, _ = r.changes(cursor)
	return cursor
}

// feedRefusals is 6.3, 6.4 and 1.1's refusals.
func (r *run) feedRefusals(m map[string]any, cursor string) {
	a := r.do(req{method: "GET", path: "/api/v1/sync/changes?mount=home&cursor=not-a-cursor"})
	r.check("6.3", "a cursor this server did not make: 400 cursor_invalid", a.status == 400 && a.code() == "cursor_invalid", a)
	a = r.do(req{method: "GET", path: "/api/v1/sync/changes?mount=nowhere&cursor=" + url.QueryEscape(cursor)})
	r.check("6.3", "no such mount: 404 not_found", a.status == 404 && a.code() == "not_found", a)
	a = r.do(req{method: "GET", path: "/api/v1/sync/tree?mount=home&page=not-a-page"})
	r.check("6.4", "a page this server did not make: 400 page_invalid", a.status == 400 && a.code() == "page_invalid", a)
	a = r.do(req{method: "GET", path: "/api/v1/sync/files/999999999999"})
	r.check("6.5", "an id nobody has: 404 not_found", a.status == 404 && a.code() == "not_found", a)
	a = r.do(req{method: "POST", path: "/api/v1/sync/ack", body: map[string]any{"cursors": map[string]string{"home": cursor}, "extra": true}})
	r.check("0.3", "an unknown field: 422 invalid", a.status == 422 && a.code() == "invalid", a)
	a = r.do(req{method: "POST", path: "/api/v1/sync/ack", body: map[string]any{"cursors": map[string]string{"home": cursor}}})
	r.check("6.7", "ack: 204", a.status == 204, a)
}

// waits is 6.7: at once when there is something, within its time when a
// change comes, empty after its time.
func (r *run) waits(m map[string]any, cursor string) {
	tag, _ := r.do(req{method: "GET", path: "/api/v1/sync/mounts"}).body["mountsTag"].(string)
	body := map[string]any{"cursors": map[string]string{"home": cursor}, "mountsTag": tag, "wait": 2}
	t0 := time.Now()
	a := r.do(req{method: "POST", path: "/api/v1/sync/wait", body: body})
	r.check("6.7", "nothing new: an empty answer after the wait", a.status == 200 && len(a.body["changed"].([]any)) == 0 && time.Since(t0) >= 2*time.Second, a)
	body["wait"] = 30
	done := make(chan answer, 1)
	go func() { done <- r.do(req{method: "POST", path: "/api/v1/sync/wait", body: body}) }()
	time.Sleep(500 * time.Millisecond)
	name := fmt.Sprintf("/syncconform-wait-%d.txt", time.Now().UnixNano())
	t1 := time.Now()
	r.dav("PUT", name, []byte("w"), nil)
	select {
	case a := <-done:
		r.check("6.9", "F7: a change answers an open wait within 2 seconds", a.status == 200 && len(a.body["changed"].([]any)) == 1 && time.Since(t1) < 3*time.Second, a)
	case <-time.After(5 * time.Second):
		r.check("6.9", "F7: a change answers an open wait within 2 seconds", false, "no answer in 5 s")
	}
	body["mountsTag"] = "m_other"
	a = r.do(req{method: "POST", path: "/api/v1/sync/wait", body: body})
	r.check("6.7", "another mounts tag: answered at once with mountsChanged", a.status == 200 && a.body["mountsChanged"] == true, a)
	r.dav("DELETE", name, nil, nil)
}

// appPasswordDevice is 1.3 and 3.5: an app password names its device.
func (r *run) appPasswordDevice() {
	ap := r.web("POST", "/api/v1/me/app-passwords", map[string]string{"name": "syncconform"})
	secret, _ := ap.body["secret"].(string)
	apInfo, _ := ap.body["appPassword"].(map[string]any)
	if !r.check("3.5", "an app password for the run", ap.status == 200 && secret != "", ap) {
		return
	}
	defer r.web("DELETE", fmt.Sprintf("/api/v1/me/app-passwords/%v", apInfo["id"]), nil)
	basic := "basic:" + r.user + ":" + secret
	a := r.do(req{method: "GET", path: "/api/v1/sync/mounts", auth: basic})
	r.check("1.3", "an app password without X-Hearth-Device: 400 device_required", a.status == 400 && a.code() == "device_required", a)
	d := r.do(req{method: "POST", path: "/api/v1/sync/devices", auth: basic, body: map[string]string{"name": "syncconform cli", "platform": "linux", "client": "syncconform/0.0.0"}})
	dev, _ := d.body["device"].(map[string]any)
	if !r.check("3.5", "it registers its device: 201", d.status == 201 && dev["id"] != nil, d) {
		return
	}
	a = r.do(req{method: "GET", path: "/api/v1/sync/mounts", auth: basic, header: map[string]string{"X-Hearth-Device": dev["id"].(string)}})
	r.check("3.5", "and syncs naming it", a.status == 200, a)
	a = r.do(req{method: "GET", path: "/api/v1/sync/mounts", auth: basic, header: map[string]string{"X-Hearth-Device": "d_999999999"}})
	r.check("1.3", "a device it did not make: 401 device_revoked", a.status == 401 && a.code() == "device_revoked", a)
}

// expiry is 6.8 on a throwaway server: a new epoch expires the cursor.
func (r *run) expiry(m map[string]any, cursor string) {
	if r.epochCmd == "" {
		fmt.Println("skip  6.8    cursor expiry by a new epoch (no --epoch-cmd: not on a live server)")
		return
	}
	cmd := exec.Command("sh", "-c", r.epochCmd)
	out, err := cmd.CombinedOutput()
	if !r.check("6.8", "hearth sync new-epoch", err == nil, string(out)) {
		return
	}
	a := r.do(req{method: "GET", path: "/api/v1/sync/changes?mount=home&cursor=" + url.QueryEscape(cursor)})
	r.check("6.8", "a cursor of the old epoch: 410 cursor_expired, reason epoch", a.status == 410 && a.code() == "cursor_expired" && a.details()["reason"] == "epoch", a)
	t := r.do(req{method: "GET", path: "/api/v1/sync/tree?mount=home"})
	c, _ := t.body["cursor"].(string)
	b := r.do(req{method: "GET", path: "/api/v1/sync/changes?mount=home&cursor=" + url.QueryEscape(c)})
	r.check("6.8", "resync: a new listing's cursor reads on", t.status == 200 && b.status == 200, b)
}

// rotation is 3.4: the replaced token's 60 seconds (R28), then a second
// holder's removal.
func (r *run) rotation() {
	a := r.do(req{method: "POST", path: "/api/v1/sync/device/token/rotate"})
	next, _ := a.body["token"].(string)
	if !r.check("3.4", "rotate: a new token", a.status == 200 && strings.HasPrefix(next, "hsd_"), a) {
		return
	}
	old := r.token
	b := r.do(req{method: "GET", path: "/api/v1/sync/device"})
	r.check("3.4", "the old token works until the new one is used", b.status == 200, b)
	r.token = next
	b = r.do(req{method: "GET", path: "/api/v1/sync/device"})
	r.check("3.4", "the new token works", b.status == 200, b)
	r.token = old
	b = r.do(req{method: "GET", path: "/api/v1/sync/device"})
	r.check("3.4", "the old one inside its 60 seconds after the new one's first use: served", b.status == 200, b)
	time.Sleep(61 * time.Second)
	b = r.do(req{method: "GET", path: "/api/v1/sync/device"})
	r.check("3.4", "the old one after its 60 seconds: 401 device_revoked", b.status == 401 && b.code() == "device_revoked", b)
	r.token = next
	b = r.do(req{method: "GET", path: "/api/v1/sync/device"})
	r.check("3.4", "and the device is gone with both tokens", b.status == 401, b)
}

// removal is 3.6: a device removed in the list is refused at once.
func (r *run) removal() {
	g, v, _ := r.startGrant("syncconform removal", "browser")
	r.web("POST", "/api/v1/security/device-grants/"+g+"/connect", map[string]string{})
	p := r.poll(g, v)
	r.token, _ = p.body["token"].(string)
	dev, _ := p.body["device"].(map[string]any)
	if !r.check("3.6", "a second device connected", p.status == 200 && dev != nil, p) {
		return
	}
	d := r.web("DELETE", "/api/v1/security/devices/"+dev["id"].(string), nil)
	r.check("3.6", "removed from the list", d.status == 204, d)
	b := r.do(req{method: "GET", path: "/api/v1/sync/mounts"})
	r.check("3.6", "its next request: 401", b.status == 401, b)
}

func contains(xs []any, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// hashOf is a content hash as this API writes it (1.5).
func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return fmt.Sprintf("sha256:%x", sum)
}

// entryOf is the entry of a write's answer.
func entryOf(a answer) map[string]any {
	e, _ := a.body["entry"].(map[string]any)
	if e == nil {
		e = map[string]any{}
	}
	return e
}

// str is a JSON string field ("" when absent).
func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// writes is sections 7 to 9: every write of this API with its conditions
// and the refusals the conditions give, and the content read. It works in
// a folder of its own, removed at the end, and gives the cursor read past
// its changes.
func (r *run) writes(m map[string]any, cursor string) string {
	caught := func() string { _, c, _ := r.changes(cursor); return c }
	sync := "/api/v1/sync"
	root := str(m, "root")
	mtime := fmt.Sprint(time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC).UnixMicro())
	dirName := fmt.Sprintf("syncconform-w-%d", time.Now().UnixNano())

	// 9.4: a folder.
	a := r.do(req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": root, "name": dirName}})
	dir := entryOf(a)
	if !r.check("9.4", "a folder made: 201, type folder", a.status == 201 && dir["type"] == "folder", a) {
		return caught()
	}
	a = r.do(req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": root, "name": dirName}})
	r.check("9.4", "the name taken: 409 exists with the entry", a.status == 409 && a.code() == "exists" && a.details()["entry"] != nil, a)
	dirID := str(dir, "id")

	put := func(name string, body []byte, hdr map[string]string) answer {
		h := map[string]string{"X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": mtime}
		for k, v := range hdr {
			h[k] = v
		}
		return r.do(req{method: "PUT", path: sync + "/files?parent=" + url.QueryEscape(dirID) + "&name=" + url.QueryEscape(name), body: body, header: h})
	}

	// 9.1: create.
	alpha := []byte("alpha")
	a = put("w.txt", alpha, nil)
	r.check("8.1", "a create without If-None-Match: 428 precondition_required", a.status == 428 && a.code() == "precondition_required", a)
	a = r.do(req{method: "PUT", path: sync + "/files?parent=" + url.QueryEscape(dirID) + "&name=bad.txt", body: alpha,
		header: map[string]string{"If-None-Match": "*", "X-Hearth-Hash": hashOf([]byte("alphA")), "X-Hearth-MTime": mtime}})
	r.check("9.1", "a body that is not the announced bytes: 422 hash_mismatch", a.status == 422 && a.code() == "hash_mismatch", a)
	a = put("w.txt", alpha, map[string]string{"If-None-Match": "*"})
	w := entryOf(a)
	if !r.check("9.1", "a file made: 201 with its hash, size, time and an etag header", a.status == 201 && w["hash"] == hashOf(alpha) &&
		w["size"] == 5.0 && fmt.Sprintf("%.0f", w["mtime"]) == mtime && a.header.Get("ETag") == `"`+str(w, "etag")+`"`, a) {
		return caught()
	}
	a = put("w.txt", alpha, map[string]string{"If-None-Match": "*"})
	r.check("9.1", "made again: 409 exists with the entry", a.status == 409 && a.code() == "exists", a)
	a = put("bad.txt", alpha, map[string]string{"If-None-Match": "*", "X-Hearth-MTime": "soon"})
	r.check("9.1", "a time that is not microseconds: 422 invalid", a.status == 422, a)
	wID, wTag := str(w, "id"), str(w, "etag")

	// 9.2: replace.
	replace := func(body []byte, hdr map[string]string) answer {
		h := map[string]string{"X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": mtime}
		for k, v := range hdr {
			h[k] = v
		}
		return r.do(req{method: "PUT", path: sync + "/files/" + wID + "/content", body: body, header: h})
	}
	beta := []byte("beta!")
	a = replace(beta, nil)
	r.check("8.1", "a replace without a condition: 428", a.status == 428 && a.code() == "precondition_required", a)
	a = replace(beta, map[string]string{"If-Match": `"not-the-etag"`})
	r.check("8.4", "a stale If-Match: 412 naming ifMatch, with the present entry", a.status == 412 && a.details()["failed"] == "ifMatch" &&
		a.details()["entry"] != nil, a)
	a = replace(beta, map[string]string{"If-Match": `"` + wTag + `"`})
	w2 := entryOf(a)
	r.check("9.2", "replaced: 200, same id, new etag and hash", a.status == 200 && w2["id"] == wID && w2["etag"] != wTag && w2["hash"] == hashOf(beta), a)
	a = replace(beta, map[string]string{"X-Hearth-If-Hash": hashOf(beta)})
	w3 := entryOf(a)
	r.check("9.2", "the same bytes and time again: nothing changes (etag and number kept)", a.status == 200 && w3["etag"] == w2["etag"] && w3["seq"] == w2["seq"], a)
	wTag = str(w3, "etag")

	// 9.3: time and execute bit.
	a = r.do(req{method: "PATCH", path: sync + "/files/" + wID, body: map[string]any{"exec": true}})
	r.check("9.3", "a change of the bit without a condition: 428", a.status == 428, a)
	a = r.do(req{method: "PATCH", path: sync + "/files/" + wID, body: map[string]any{"ifMatch": wTag, "exec": true}})
	w4 := entryOf(a)
	r.check("9.3", "the execute bit set: 200, exec, a new etag", a.status == 200 && w4["exec"] == true && w4["etag"] != wTag, a)
	wTag = str(w4, "etag")

	// 7: the content.
	a = r.do(req{method: "GET", path: sync + "/files/" + wID + "/content"})
	r.check("7", "a read without If-Match: 428", a.status == 428, a)
	a = r.do(req{method: "GET", path: sync + "/files/" + wID + "/content", header: map[string]string{"If-Match": `"` + wTag + `"`}})
	r.check("7", "a read by its etag: 200, the bytes, their hash", a.status == 200 && string(a.raw) == "beta!" && a.header.Get("X-Hearth-Hash") == hashOf(beta), a)
	a = r.do(req{method: "GET", path: sync + "/files/" + wID + "/content", header: map[string]string{"If-Match": `"` + wTag + `"`, "Range": "bytes=1-2"}})
	r.check("7", "a range: 206 and those bytes", a.status == 206 && string(a.raw) == "et" && a.header.Get("Content-Range") == "bytes 1-2/5", a)
	a = r.do(req{method: "GET", path: sync + "/files/" + wID + "/content", header: map[string]string{"If-Match": `"not-the-etag"`}})
	r.check("7", "another etag: 412", a.status == 412, a)

	// 9.6: copy.
	a = r.do(req{method: "POST", path: sync + "/files/" + wID + "/copy", body: map[string]any{"parent": dirID, "name": "copy.txt", "ifHash": hashOf(alpha)}})
	r.check("9.6", "a copy of bytes the file no longer has: 412 ifHash", a.status == 412 && a.details()["failed"] == "ifHash", a)
	a = r.do(req{method: "POST", path: sync + "/files/" + wID + "/copy", body: map[string]any{"parent": dirID, "name": "copy.txt", "ifHash": hashOf(beta)}})
	c := entryOf(a)
	r.check("9.6", "copied: 201, a new id, the same hash", a.status == 201 && c["id"] != wID && c["hash"] == hashOf(beta), a)

	// 9.5: move, and move over a file.
	a = r.do(req{method: "POST", path: sync + "/files/" + wID + "/move", body: map[string]any{"parent": dirID, "name": "moved.txt"}})
	r.check("9.5", "a move without a condition: 428", a.status == 428, a)
	a = r.do(req{method: "POST", path: sync + "/files/" + wID + "/move", body: map[string]any{"parent": dirID, "name": "moved.txt", "ifMatch": wTag, "extra": 1}})
	r.check("0.3", "an unknown field in a write: 422 invalid", a.status == 422, a)
	a = r.do(req{method: "POST", path: sync + "/files/" + wID + "/move", body: map[string]any{"parent": dirID, "name": "moved.txt", "ifMatch": wTag}})
	mv := entryOf(a)
	r.check("9.5", "renamed: 200, same id, the new name, a new etag", a.status == 200 && mv["id"] == wID && mv["name"] == "moved.txt" && mv["etag"] != wTag, a)
	wTag = str(mv, "etag")
	cID, cTag := str(c, "id"), str(c, "etag")
	a = r.do(req{method: "POST", path: sync + "/files/" + wID + "/move", body: map[string]any{"parent": dirID, "name": "copy.txt", "ifMatch": wTag,
		"replace": map[string]any{"id": cID, "ifHash": hashOf(alpha)}}})
	r.check("9.5", "over a file whose bytes are not the ones named: 412 replace.ifHash", a.status == 412 && a.details()["failed"] == "replace.ifHash", a)
	a = r.do(req{method: "POST", path: sync + "/files/" + wID + "/move", body: map[string]any{"parent": dirID, "name": "copy.txt", "ifMatch": wTag,
		"replace": map[string]any{"id": cID, "ifMatch": cTag}}})
	over := entryOf(a)
	r.check("9.5", "over the named file: 200, the mover has the name", a.status == 200 && over["id"] == wID && over["name"] == "copy.txt", a)
	a = r.do(req{method: "GET", path: sync + "/files/" + cID})
	r.check("9.5", "the replaced file went to the trash: 404 by id", a.status == 404, a)
	wTag = str(over, "etag")

	// 9.7: delete.
	a = r.do(req{method: "DELETE", path: sync + "/files/" + wID})
	r.check("9.7", "a delete without a condition: 428", a.status == 428, a)
	a = r.do(req{method: "DELETE", path: sync + "/files/" + wID, header: map[string]string{"If-Match": `"` + wTag + `"`}})
	g, _ := a.body["gone"].(map[string]any)
	r.check("9.7", "deleted: 200, gone, trashed", a.status == 200 && g != nil && g["id"] == wID && g["reason"] == "trashed", a)
	a = r.do(req{method: "DELETE", path: sync + "/files/" + dirID})
	r.check("9.7", "a folder's delete without X-Hearth-If-Unchanged-Since: 428", a.status == 428, a)
	// A cursor of now: a listing's first page carries one (6.4).
	cur := str(r.do(req{method: "GET", path: sync + "/tree?mount=home&limit=1"}).body, "cursor")
	a = r.do(req{method: "DELETE", path: sync + "/files/" + dirID, header: map[string]string{"X-Hearth-If-Unchanged-Since": cur}})
	r.check("9.7", "a folder nothing changed in since the cursor: deleted", a.status == 200, a)
	return caught()
}
