package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/backup/dbcopy"
	"hearth/internal/httpapi"
	"hearth/internal/kv"
	"hearth/internal/testenv"
)

// outside stands in for every service outside Hearth: it notes each
// connection and answers none.
type outside struct {
	ln    net.Listener
	mu    sync.Mutex
	heard []string
}

func newOutside(t *testing.T) *outside {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o := &outside{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b := make([]byte, 80)
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				n, _ := c.Read(b)
				o.mu.Lock()
				o.heard = append(o.heard, strings.ToValidUTF8(string(b[:n]), "?"))
				o.mu.Unlock()
			}()
		}
	}()
	return o
}

func (o *outside) all() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.heard)
}

// settings point every outside service Hearth knows at o.
func (o *outside) settings(secret string) []string {
	addr := o.ln.Addr().String()
	host, port, _ := net.SplitHostPort(addr)
	web := "http://" + addr
	return []string{
		"MAIL_SMTP_HOST=" + host, "MAIL_SMTP_PORT=" + port, "MAIL_SMTP_TLS=none", "MAIL_FROM=hearth@example.com",
		"MAIL_PROVISION_URL=" + web, "MAIL_PROVISION_TOKEN_FILE=" + secret, "MAIL_ALLOW_PRIVATE_SERVERS=true",
		"LITELLM_URL=" + web, "LITELLM_KEY_FILE=" + secret, "QDRANT_URL=" + web, "QDRANT_API_KEY_FILE=" + secret,
		"LANGUAGETOOL_URL=" + web, "LIBRETRANSLATE_URL=" + web, "CLAMAV_ADDRESS=" + addr,
		"ERROR_REPORTS_SERVER_DSN=http://key@" + addr + "/1", "OTEL_EXPORTER_OTLP_ENDPOINT=" + web,
		"VAULTWARDEN_URL=" + web, "VAULTWARDEN_ADMIN_TOKEN_FILE=" + secret, "VAULTWARDEN_EMAIL_DOMAIN=example.com",
		"CALLS_LIVEKIT_URL=ws://" + addr, "CALLS_LIVEKIT_API_URL=" + web, "CALLS_LIVEKIT_KEY=k", "CALLS_LIVEKIT_SECRET=" + strings.Repeat("s", 40),
		"TELEGRAM_BOT_TOKEN=1:x", "TELEGRAM_API_URL=" + web, "TALK=true", "TALK_SEALED_COPY_DEFAULT=false",
	}
}

// state is everything a copy holds: each table's rows by checksum, each
// sequence's place and each stored file by its hash.
func state(t *testing.T, pool *pgxpool.Pool, dir string) map[string]string {
	t.Helper()
	sum, err := dbcopy.Dump(context.Background(), pool, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, tb := range sum.Tables {
		out["table "+tb.Name] = fmt.Sprintf("%d rows %s", tb.Rows, tb.SHA256)
	}
	for _, s := range sum.Sequences {
		out["sequence "+s.Name] = fmt.Sprint(s.Last, s.IsCalled)
	}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			out["file "+rel+"/"] = "folder"
			return nil
		}
		b, err := os.ReadFile(p)
		h := sha256.Sum256(b)
		info, _ := d.Info()
		out["file "+rel] = hex.EncodeToString(h[:]) + " " + info.ModTime().UTC().String()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// changed names what differs between two states.
func changed(a, b map[string]string) []string {
	var out []string
	for k, v := range a {
		if b[k] != v {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k+" (new)")
		}
	}
	sort.Strings(out)
	return out
}

// ask is one request whatever its answer.
func (b *browser) ask(method, path string, body []byte) (int, string, []byte) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, b.base+path, bytes.NewReader(body))
	req.Header.Set("Origin", b.base)
	req.Header.Set("X-CSRF-Token", b.csrf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := b.hc.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var e struct{ Code string }
	_ = json.Unmarshal(raw, &e)
	return res.StatusCode, e.Code, raw
}

// field reads one top-level number or string of a JSON answer.
func (b *browser) field(method, path string, body any, name string) string {
	b.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	res := b.do(method, path, "application/json", rd)
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	switch v := m[name].(type) {
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case string:
		return v
	}
	return ""
}

var pathParam = regexp.MustCompile(`\{([^}.]+)(\.\.\.)?\}`)

// Looking back (docs/look-back.md), the whole round as real processes: a
// server with files, a deleted file, an event with reminders due now, a
// subscription, a legal hold and a retention rule is backed up, and the
// run restored twice. Started as an ordinary server the first copy calls
// the services outside at once, which shows the stand-in hears them.
// Started from --look-back the second calls nobody, refuses every changing
// request of the whole API and every other mount, answers every read, and
// ends as it began but for the audit's own rows.
func TestLookBack(t *testing.T) {
	restic := os.Getenv("TEST_RESTIC")
	if restic == "" {
		t.Skip("TEST_RESTIC not set (scripts/fetch-restic.sh; scripts/test.sh sets it)")
	}
	ctx := context.Background()
	dir := t.TempDir()
	key, secret := filepath.Join(dir, "master.key"), filepath.Join(dir, "secret")
	_ = os.WriteFile(key, []byte(strings.Repeat("ab", 32)), 0o600)
	_ = os.WriteFile(secret, []byte("a-made-up-secret-of-some-length-0123456789"), 0o600)
	page := filepath.Join(dir, "web")
	_ = os.MkdirAll(page, 0o700)
	_ = os.WriteFile(filepath.Join(page, "index.html"), []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head><body></body></html>`), 0o600)
	targets := filepath.Join(dir, "targets")

	// Each server has a database, a Valkey and a store of its own.
	type server struct {
		*split
		addr, base, store string
		pool              *pgxpool.Pool
	}
	kvURL, err := url.Parse(os.Getenv("TEST_VALKEY_URL"))
	if err != nil {
		t.Fatal(err)
	}
	make1 := func(name string, n int, extra ...string) *server {
		pool, dbURL := testenv.FreshDatabase(t)
		u := *kvURL
		u.Path = "/" + strconv.Itoa(n)
		c, err := kv.Open(ctx, u.String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Do(ctx, c.B().Flushdb().Build()).Error()
		c.Close()
		own := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Join(own, "lineage"), 0o700)
		addr := freePort(t)
		_, port, _ := net.SplitHostPort(addr)
		s := &server{addr: addr, base: "http://localhost:" + port, store: filepath.Join(own, "files"), pool: pool}
		s.split = &split{t: t, dir: own, env: append([]string{
			"DATABASE_URL=" + dbURL, "VALKEY_URL=" + u.String(), "PUBLIC_URL=" + s.base, "MASTER_KEY_FILE=" + key,
			"STORAGE=local", "STORAGE_DIR=" + s.store, "SYNC_LINEAGE_DIR=" + filepath.Join(own, "lineage"), "WEB_DIR=" + page,
			"BACKUP_RESTIC=" + restic, "BACKUP_WORK_DIR=" + filepath.Join(own, "work"), "BACKUP_LOCAL_ROOTS=" + targets,
			"LOG_LEVEL=warn", "METRICS_LISTEN=", "HEARTH_ROLE=", "SIGNIN_FAILURES_PER_IP=1000",
		}, extra...)}
		return s
	}

	const pw = "a-long-test-password-1"
	src := make1("source", 1)
	src.once(pw, "user", "create", "--username", "boss", "--email", "boss@example.com", "--admin")
	// One who never signed in: what a first visit makes (a calendar, a
	// notebook) cannot be made in a copy, and the screens open without it.
	src.once(pw, "user", "create", "--username", "newboss", "--email", "newboss@example.com", "--admin")
	src.once(pw, "user", "create", "--username", "alice", "--email", "alice@example.com")
	stop := src.serve("all", src.addr)
	boss, alice := signIn(t, src.base, "boss", pw), signIn(t, src.base, "alice", pw)
	for _, b := range []*browser{boss, alice} {
		b.do("POST", "/api/v1/files/folder", "application/json", strings.NewReader(`{"path":"/Case"}`)).Body.Close()
		for _, f := range []string{"/Case/letter.txt", "/old.txt"} {
			b.do("PUT", "/api/v1/files/content?path="+url.QueryEscape(f), "text/plain", strings.NewReader("what it said that night: "+f)).Body.Close()
		}
		b.do("DELETE", "/api/v1/files?path="+url.QueryEscape("/old.txt"), "", nil).Body.Close()
	}
	// The backup's target, a policy that keeps deleted files, a hold.
	boss.do("POST", "/api/v1/admin/backups/places", "application/json", strings.NewReader(`{"name":"Folder","kind":"local","params":{"path":"`+filepath.Join(targets, "hearth")+`"}}`)).Body.Close()
	var aliceID int64
	if err := src.pool.QueryRow(ctx, "SELECT id FROM users WHERE username = 'alice'").Scan(&aliceID); err != nil {
		t.Fatal(err)
	}
	boss.do("PUT", fmt.Sprintf("/api/v1/admin/holds/%d", aliceID), "application/json", strings.NewReader(`{"reason":"Case 12"}`)).Body.Close()
	// An event whose reminders, by mail and in Hearth, come due over the
	// next minutes.
	cal := boss.field("POST", "/api/v1/pim/collections", map[string]any{"kind": "calendar", "name": "Hearings", "components": []string{"VEVENT"}}, "id")
	at := time.Now().UTC().Add(4 * time.Minute)
	var alarms []map[string]any
	for _, m := range []int{1, 2, 3} {
		alarms = append(alarms, map[string]any{"action": "EMAIL", "trigger": fmt.Sprintf("-PT%dM", m)}, map[string]any{"action": "DISPLAY", "trigger": fmt.Sprintf("-PT%dM", m)})
	}
	uri := boss.field("POST", "/api/v1/pim/calendars/"+cal+"/events", map[string]any{"title": "Hearing", "start": at.Format("2006-01-02T15:04:05"),
		"end": at.Add(time.Hour).Format("2006-01-02T15:04:05"), "timeZone": "UTC", "alarms": alarms}, "uri")
	// One administrator has opened every app before, the other none.
	for _, p := range []string{"/photos/timeline", "/references/libraries", "/tasks/settings", "/notes/notebooks", "/deck/boards", "/pim/collections", "/signing/certificates", "/theming", "/admin/sso"} {
		boss.do("GET", "/api/v1"+p, "", nil).Body.Close()
	}
	var letter int64
	if err := src.pool.QueryRow(ctx, "SELECT id FROM fs_entries WHERE storage_key = (SELECT 'home:' || id FROM users WHERE username = 'boss') AND path = 'Case/letter.txt'").Scan(&letter); err != nil {
		t.Fatal(err)
	}
	src.once("", "backup", "run")
	kit := src.command(nil, "backup", "kit")
	raw, err := kit.Output()
	if err != nil {
		t.Fatalf("the kit: %v", err)
	}
	kitFile := filepath.Join(dir, "kit.json")
	_ = os.WriteFile(kitFile, raw, 0o600)
	_ = stop.Process.Signal(os.Interrupt)
	// A deleted file so old that any clean-up would take it, and a queued
	// job: in the backup's own past, so written into each copy's source
	// before a second run.
	if _, err := src.pool.Exec(ctx, "UPDATE trash_items SET deleted_at = now() - interval '400 days'"); err != nil {
		t.Fatal(err)
	}
	src.once("", "backup", "run")

	// The control: the same run as an ordinary server.
	loud := newOutside(t)
	plain := make1("plain", 2, loud.settings(secret)...)
	plain.once("", "backup", "restore-server", "--kit", kitFile)
	// Not a backup of its own: a second server on the same target would
	// forget the runs the next restore reads.
	if _, err := plain.pool.Exec(ctx, "UPDATE backup_settings SET schedule_on = false"); err != nil {
		t.Fatal(err)
	}
	plain.serve("all", plain.addr)

	quiet := newOutside(t)
	look := make1("look", 3, quiet.settings(secret)...)
	look.once("", "backup", "restore-server", "--kit", kitFile, "--look-back")
	before := state(t, look.pool, look.store)
	look.serve("all", look.addr)

	// Only an administrator signs in, with the password of that night, or
	// one made on the command line, once.
	try := func(login, password string) (int, string) {
		jar, _ := cookiejar.New(nil)
		b := &browser{t: t, base: look.base, hc: &http.Client{Jar: jar}}
		body, _ := json.Marshal(map[string]string{"login": login, "password": password})
		st, code, _ := b.ask("POST", "/api/v1/auth/signin", body)
		return st, code
	}
	if st, code := try("alice", pw); st != 403 || code != "look_back_admins" {
		t.Errorf("someone not an administrator signs in: %d %s", st, code)
	}
	once, err := look.command(nil, "backup", "look-back-password", "--username", "boss").Output()
	if err != nil {
		t.Fatalf("a password from the command line: %v", err)
	}
	if st, _ := try("boss", strings.TrimSpace(string(once))); st != 200 {
		t.Errorf("the one-time password: %d", st)
	}
	if st, _ := try("boss", strings.TrimSpace(string(once))); st != 401 {
		t.Errorf("the one-time password a second time: %d", st)
	}
	if out, err := look.command(nil, "backup", "look-back-password", "--username", "alice").CombinedOutput(); err == nil {
		t.Errorf("a one-time password for someone not an administrator: %s", out)
	}

	me, fresh := signIn(t, look.base, "boss", pw), signIn(t, look.base, "newboss", pw)
	for _, b := range []*browser{me, fresh} {
		b.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}

	// What was there that night reads as it was.
	if st, _, b := me.ask("GET", "/api/v1/files/content?path="+url.QueryEscape("/Case/letter.txt"), nil); st != 200 || !strings.Contains(string(b), "what it said that night") {
		t.Errorf("the letter: %d %s", st, b)
	}
	for path, want := range map[string]string{
		"/api/v1/files/list?path=%2F": `"Case"`, "/api/v1/trash": "old.txt", "/api/v1/admin/holds": "Case 12",
		"/api/v1/pim/calendars/" + cal + "/events/" + url.PathEscape(uri): "Hearing", "/api/v1/admin/users": "alice",
	} {
		if st, _, b := me.ask("GET", path, nil); st != 200 || !strings.Contains(string(b), want) {
			t.Errorf("GET %s: %d, without %q: %.300s", path, st, want, b)
		}
	}

	// The whole API, from its own document: no change is taken, every read
	// is answered.
	doc := httpapi.Document()
	posts, reads, refusedReads := 0, 0, []string{}
	fill := func(path string) string {
		return httpapi.Prefix + pathParam.ReplaceAllStringFunc(path, func(m string) string {
			if strings.HasPrefix(path, "/pim/calendars/{id}") && m == "{id}" {
				return cal
			}
			if m == "{id}" {
				return strconv.FormatInt(letter, 10)
			}
			return "1"
		})
	}
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		item := doc.Paths[p]
		for method, op := range map[string]any{"POST": item.Post, "PUT": item.Put, "PATCH": item.Patch, "DELETE": item.Delete} {
			if fmt.Sprintf("%v", op) == "<nil>" {
				continue
			}
			posts++
			if httpapi.LookBackServes(method, method+" "+httpapi.Prefix+p) {
				continue
			}
			for _, body := range [][]byte{nil, []byte(`{}`)} {
				if st, code, b := me.ask(method, fill(p), body); st != 403 || code != "look_back" {
					t.Errorf("%s %s is not refused: %d %.200s", method, p, st, b)
				}
			}
		}
		if item.Get == nil {
			continue
		}
		if r := item.Get.Responses["200"]; r != nil && r.Content["text/event-stream"] != nil {
			continue
		}
		u := fill(p)
		q := url.Values{}
		for _, prm := range item.Get.Parameters {
			if prm.In == "query" && prm.Required {
				switch prm.Name {
				case "path":
					q.Set("path", "/Case/letter.txt")
				case "from", "start":
					q.Set(prm.Name, time.Now().UTC().Format("2006-01-02"))
				case "to", "end":
					q.Set(prm.Name, time.Now().UTC().Add(48*time.Hour).Format("2006-01-02"))
				default:
					q.Set(prm.Name, "1")
				}
			}
		}
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
		for who, b := range map[string]*browser{"": me, " (never signed in before)": fresh} {
			st, code, raw := b.ask("GET", u, nil)
			reads++
			// 503 with "..._off": a part this copy has not got, as on a server
			// that never set it up.
			if st >= 500 && !(st == 503 && (strings.HasSuffix(code, "_off") || code == "references_no_literature")) {
				t.Errorf("GET %s%s: %d %.300s", p, who, st, raw)
			}
			if code == "look_back" {
				refusedReads = append(refusedReads, p+who)
			}
		}
	}
	// Reads a copy refuses are for others than an administrator's browser:
	// links, engines, devices, directories, providers. A screen's own read
	// here is a fault (its handler wrote something: lookback.Refused).
	for _, p := range refusedReads {
		if !slices.ContainsFunc([]string{"/admin/forward-auth", "/apps/native", "/auth/saml/", "/auth/sso/", "/elink/", "/interview/", "/interview-dates/", "/mail-console/", "/native/dav-profile/",
			"/public/", "/scim/", "/server-invites/open/", "/sign/", "/signing/ca.", "/sync/", "/talk/guest/", "/talk/meet/", "/typst/packages/", "/wopi/",
			// Hearth's signing authority is made the first time it is needed.
			"/signing/certificates"}, func(pre string) bool { return strings.HasPrefix(p, pre) }) {
			t.Errorf("GET %s is refused: a read of an administrator's own screens", p)
		}
	}
	t.Logf("%d changing operations refused but the few of signing in, %d reads asked; refused as not in a copy: %s", posts, reads, strings.Join(refusedReads, " "))
	if posts < 500 || reads < 600 {
		t.Errorf("only %d changing operations and %d reads: is the document whole?", posts, reads)
	}

	// Every other mount, by its own method.
	for _, r := range [][2]string{
		{"PROPFIND", "/remote.php/dav/files/boss/"}, {"GET", "/remote.php/dav/files/boss/Case/letter.txt"}, {"PUT", "/remote.php/dav/files/boss/x"},
		{"REPORT", "/remote.php/dav/calendars/boss/"}, {"PROPFIND", "/remote.php/dav/addressbooks/users/boss/"}, {"PROPFIND", "/public.php/webdav/"},
		{"GET", "/.well-known/caldav"}, {"GET", "/status.php"}, {"POST", "/index.php/login/v2"}, {"POST", "/ocm/shares"},
		{"GET", "/p/book/x"}, {"POST", "/p/book/x"}, {"GET", "/p/f/x"}, {"GET", "/p/s/x"}, {"GET", "/p/calendar/x"}, {"POST", "/p/answer/x"},
		{"GET", "/api/v1/scim/v2/Users"}, {"POST", "/internal/mail/auth"}, {"POST", "/"},
	} {
		if st, code, b := me.ask(r[0], r[1], nil); st != 403 || code != "look_back" {
			t.Errorf("%s %s is not refused: %d %.100s", r[0], r[1], st, b)
		}
	}

	// Commands meet the closed database too.
	for _, args := range [][]string{{"user", "create", "--username", "eve", "--admin"}, {"sync", "new-epoch"}, {"backup", "run"}} {
		c := look.command(nil, args...)
		c.Stdin = strings.NewReader(pw)
		if out, err := c.CombinedOutput(); err == nil {
			t.Errorf("hearth %s changed the copy: %s", strings.Join(args, " "), out)
		}
	}
	// So does an ordinary start of the same database without this code: the
	// guard is in the database (internal/lookback's test asks each table).

	// Reminders of the night come due meanwhile; the ordinary copy has
	// called out by now.
	deadline := time.Now().Add(90 * time.Second)
	mailed := func() bool {
		return slices.ContainsFunc(loud.all(), func(s string) bool { return s == "" })
	}
	for time.Now().Before(deadline) && !(mailed() && len(loud.all()) > 3) {
		time.Sleep(time.Second)
	}
	if len(loud.all()) == 0 {
		t.Error("the ordinary copy called nobody: the stand-in would not hear a look-back copy either")
	}
	t.Logf("the ordinary copy called out %d times: %q", len(loud.all()), loud.all()[:min(6, len(loud.all()))])
	if h := quiet.all(); len(h) > 0 {
		t.Errorf("the look-back copy called out %d times: %q", len(h), h)
	}

	// Who looked is kept, and nothing else changed.
	var opened, signedIn int
	if err := look.pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM audit_reads WHERE username = 'boss' AND target = $1), (SELECT count(*) FROM audit_log WHERE action = 'signin.ok' AND at > now() - interval '10 minutes')", strconv.FormatInt(letter, 10)).Scan(&opened, &signedIn); err != nil {
		t.Fatal(err)
	}
	if opened == 0 || signedIn == 0 {
		t.Errorf("who looked is not kept: %d reads, %d sign-ins", opened, signedIn)
	}
	var other []string
	for _, c := range changed(before, state(t, look.pool, look.store)) {
		// A refused insert has taken its number already: Postgres gives no
		// number back. Nothing is made with it.
		if !strings.HasPrefix(c, "table public.audit_") && !strings.HasPrefix(c, "sequence ") {
			other = append(other, c)
		}
	}
	if len(other) > 0 {
		t.Errorf("changed in the copy: %s", strings.Join(other, ", "))
	}
}
