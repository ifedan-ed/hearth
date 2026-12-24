package httpapi_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"hearth/internal/apps"
	"hearth/internal/appswitch"
	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/httpapi"
	"hearth/internal/notifications"
)

// Which apps a server offers (internal/apps, internal/appswitch;
// Administration, Apps).

// addresses are the document's operations as method and path, in order.
func addresses() [][2]string {
	var out [][2]string
	for k := range operations(httpapi.Document()) {
		method, path, _ := strings.Cut(k, " ")
		out = append(out, [2]string{method, path})
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[1]+a[0], b[1]+b[0]) })
	return out
}

// TestEveryAddressHasItsApp: each address of the API is an app's, and is
// refused while it is off, or is named in apps.Core as always there. A
// new module fails here until internal/apps says what off means for it.
func TestEveryAddressHasItsApp(t *testing.T) {
	used := map[string]bool{}
	for _, op := range addresses() {
		path := op[1]
		if apps.OfAPI(path) == "" && !apps.Under(path, apps.Core) && !slices.ContainsFunc(apps.All, func(a apps.App) bool { return apps.Under(path, a.Except) }) {
			t.Errorf("%s %s belongs to no app: name it in internal/apps (an app's API, or Core)", op[0], path)
		}
		for _, a := range apps.All {
			for _, p := range slices.Concat(a.API, a.Except) {
				used[p] = used[p] || apps.Under(path, []string{p})
			}
		}
		for _, p := range apps.Core {
			used[p] = used[p] || apps.Under(path, []string{p})
		}
	}
	for _, a := range apps.All {
		for _, p := range slices.Concat(a.API, a.Except) {
			if !used[p] {
				t.Errorf("%s names %s, which the API does not have", a.ID, p)
			}
		}
	}
	for _, p := range apps.Core {
		if !used[p] {
			t.Errorf("Core names %s, which the API does not have", p)
		}
	}
}

// TestAppsOffByServer: with every app off in the server's settings, each
// of their addresses refuses, to anybody, with one code; what is every
// app's stays; nobody has them; and Administration cannot turn them on.
func TestAppsOffByServer(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.AppsOff = apps.IDs() })
	e.user("ada", true, "")
	admin, nobody := e.client(), e.client()
	must(t, admin.signin("ada", pw), 200)
	refused := map[string]bool{}
	for _, op := range addresses() {
		id := apps.OfAPI(op[1])
		if id == "" {
			continue
		}
		path := httpapi.Prefix + pathParam.ReplaceAllString(op[1], "1")
		for who, c := range map[string]*client{"an admin": admin, "nobody": nobody} {
			r := c.do(op[0], path, nil)
			if r.status != 403 || r.code() != appswitch.Code || !strings.HasSuffix(fmt.Sprint(r.body["message"]), "is turned off on this server") {
				t.Errorf("%s %s to %s: %d %s", op[0], op[1], who, r.status, r.raw)
			}
		}
		refused[id] = true
	}
	for _, id := range apps.IDs() {
		if !refused[id] {
			t.Errorf("%s: no address was refused", id)
		}
		a, _ := apps.ByID(id)
		for _, p := range a.DAV {
			if st, _ := e.plain(t, "PROPFIND", p+"/ada/"); st != 403 {
				t.Errorf("%s: %s answered %d", id, p, st)
			}
		}
		for _, p := range a.Public {
			if st, page := e.plain(t, "GET", p+"/sometoken"); st != 403 || !strings.Contains(page, "This page is not available") {
				t.Errorf("%s: %s answered %d %s", id, p, st, page)
			}
		}
	}
	// Files and the frame stay, and nobody has the rest.
	must(t, admin.do("GET", "/api/v1/files/list?path=/", nil), 200)
	me := must(t, admin.do("GET", "/api/v1/auth/me", nil), 200)
	if got := fmt.Sprint(appIDs(me)); got != "[home files]" {
		t.Errorf("the apps left: %s", got)
	}
	if l := list(must(t, admin.do("GET", "/api/v1/pim/collections", nil), 200), "collections"); len(l) != 0 {
		t.Errorf("collections of apps that are off: %v", l)
	}
	for _, id := range apps.IDs() {
		if v := e.offered(t, admin, id); v["on"] != false || v["why"] != "server" || fmt.Sprint(v["settings"]) != "[APPS_OFF]" {
			t.Errorf("%s in Administration: %v", id, v)
		}
		if r := admin.do("PUT", "/api/v1/admin/apps/"+id, map[string]any{"on": true}); r.status != 409 || r.code() != "app_in_server_settings" {
			t.Errorf("%s turned on against the server's settings: %d %s", id, r.status, r.raw)
		}
	}
}

// photosOn: the harness sets Photos up only where a test is about it.
func photosOn(c *config.Config) { c.Photos.Enabled = true }

// TestEveryAppOn: with nothing switched, no address is refused for being
// off, and the page's data says nothing of switches.
func TestEveryAppOn(t *testing.T) {
	e := newEnv(t, photosOn)
	e.user("una", false, "")
	c := e.client()
	me := must(t, c.signin("una", pw), 200)
	if _, ok := me.body["off"]; ok {
		t.Errorf("off with every app on: %v", me.body["off"])
	}
	nobody := e.client()
	for _, op := range addresses() {
		if op[0] != "GET" || op[1] == "/events" {
			continue
		}
		if r := nobody.do(op[0], httpapi.Prefix+pathParam.ReplaceAllString(op[1], "1"), nil); r.code() == appswitch.Code {
			t.Errorf("%s %s refused as off", op[0], op[1])
		}
	}
	if st, page := e.plain(t, "GET", "/p/book/none"); strings.Contains(page, "This page is not available") {
		t.Errorf("a booking page: %d", st)
	}
}

// TestSwitchingAnApp: an admin switches Calendar off: Tasks and
// Appointments go with it, people are told nothing, the bell leaves out
// what it had, nothing is deleted, and turning it on brings all of it
// back, Tasks as it was.
func TestSwitchingAnApp(t *testing.T) {
	e := newEnv(t, photosOn)
	e.user("ada", true, "")
	una := e.user("una", false, "")
	admin, c := e.client(), e.client()
	must(t, admin.signin("ada", pw), 200)
	must(t, c.signin("una", pw), 200)
	must(t, c.do("PUT", "/api/v1/admin/apps/calendar", map[string]any{"on": false}), 403)

	must(t, c.do("POST", "/api/v1/tasks/quick", map[string]any{"text": "Call the bank", "zone": "Europe/Berlin"}), 201)
	tell := func(kind, link string) {
		t.Helper()
		announce, err := e.app.Notifications().Notify(context.Background(), nil, una.ID, kind, "Something", link)
		if err != nil {
			t.Fatal(err)
		}
		announce()
	}
	bell := func() int {
		return len(list(must(t, c.do("GET", "/api/v1/notifications", nil), 200), "items"))
	}
	tell(notifications.KindCalendar, "/calendar")
	tell(notifications.KindShare, "/files/shared")
	if n := bell(); n != 2 {
		t.Fatalf("before: %d in the bell", n)
	}

	v := e.offered(t, admin, "calendar")
	if fmt.Sprint(v["with"]) != "[Tasks Appointments]" || len(list(resp{body: v}, "stops")) < 4 {
		t.Fatalf("what goes with Calendar: %v", v)
	}
	must(t, admin.do("PUT", "/api/v1/admin/apps/calendar", map[string]any{"on": false}), 200)
	if v := e.offered(t, admin, "tasks"); v["on"] != false || v["why"] != "needs" || fmt.Sprint(v["needs"]) != "[Calendar]" {
		t.Errorf("Tasks without Calendar: %v", v)
	}
	me := must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	if hasApp(me, "calendar") || hasApp(me, "tasks") || hasApp(me, "appointments") || !hasApp(me, "contacts") {
		t.Errorf("una's apps: %v", appIDs(me))
	}
	if got := fmt.Sprint(me.body["off"]); got != "[calendar tasks appointments]" {
		t.Errorf("off: %s", got)
	}
	for _, p := range []string{"/tasks", "/pim/events", "/appointments/pages"} {
		if r := c.do("GET", "/api/v1"+p, nil); r.code() != appswitch.Code {
			t.Errorf("%s: %d %s", p, r.status, r.raw)
		}
	}
	books := list(must(t, c.do("GET", "/api/v1/pim/collections", nil), 200), "collections")
	if len(books) == 0 || slices.ContainsFunc(books, func(b any) bool { return obj(b)["kind"] != "addressbook" }) {
		t.Errorf("only address books are left: %v", books)
	}
	if home := must(t, c.do("GET", "/api/v1/home?layout=today", nil), 200); home.body["events"] != nil || home.body["tasks"] != nil {
		t.Errorf("Home still reads them: %s", home.raw)
	}
	tell(notifications.KindTasks, "/tasks")
	tell(notifications.KindMention, "/appointments")
	if n := bell(); n != 1 {
		t.Errorf("%d in the bell with Calendar off", n)
	}

	must(t, admin.do("PUT", "/api/v1/admin/apps/tasks", map[string]any{"on": false}), 200)
	must(t, admin.do("PUT", "/api/v1/admin/apps/calendar", map[string]any{"on": true}), 200)
	me = must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	if !hasApp(me, "calendar") || hasApp(me, "tasks") {
		t.Errorf("Calendar on, Tasks switched off by itself: %v", appIDs(me))
	}
	// A list that holds tasks only is Tasks', in its own right.
	for _, b := range list(must(t, c.do("GET", "/api/v1/pim/collections", nil), 200), "collections") {
		if obj(b)["name"] == "Inbox" {
			t.Errorf("the tasks' Inbox with Tasks off: %v", b)
		}
	}
	must(t, admin.do("PUT", "/api/v1/admin/apps/tasks", map[string]any{"on": true}), 200)
	if l := list(must(t, c.do("GET", "/api/v1/tasks", nil), 200), "tasks"); len(l) != 1 {
		t.Errorf("the task after all that: %v", l)
	}
	if n := bell(); n != 2 {
		t.Errorf("%d in the bell afterwards: what was there is back, what was not told is not", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action IN ('admin.app_turned_off', 'admin.app_turned_on')`); n != 4 {
		t.Errorf("%d entries in the audit log", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM apps_off`); n != 0 {
		t.Errorf("%d rows left with every app on", n)
	}
	for id, code := range map[string]string{"files": "app_always", "nothing": "app_unknown", "passwords": "app_not_set_up"} {
		if r := admin.do("PUT", "/api/v1/admin/apps/"+id, map[string]any{"on": false}); r.code() != code {
			t.Errorf("%s: %d %s", id, r.status, r.raw)
		}
	}
}

// TestCopilotsOwnSwitch: the Copilot had a switch before there were any
// here: Administration, Apps works that one, so its own page and this one
// never differ, and one made on its own page counts at once.
func TestCopilotsOwnSwitch(t *testing.T) {
	e := newCopilotEnv(t)
	e.user("ada", true, "")
	admin := e.client()
	must(t, admin.signin("ada", pw), 200)
	c, _ := e.person("una")
	must(t, c.do("GET", "/api/v1/copilot/chats", nil), 200)
	must(t, admin.do("PUT", "/api/v1/admin/apps/copilot", map[string]any{"on": false}), 200)
	if r := c.do("GET", "/api/v1/copilot/chats", nil); r.code() != appswitch.Code {
		t.Errorf("a chat list with the Copilot off: %d %s", r.status, r.raw)
	}
	if own := must(t, admin.do("GET", "/api/v1/admin/copilot", nil), 200); own.body["enabled"] != false {
		t.Errorf("its own page: %v", own.body["enabled"])
	}
	if n := e.dbCount(`SELECT count(*) FROM apps_off`); n != 0 {
		t.Errorf("a second truth: %d rows", n)
	}
	must(t, admin.do("PUT", "/api/v1/admin/copilot", map[string]any{"enabled": true, "office": false, "model": "standin"}), 200)
	must(t, c.do("GET", "/api/v1/copilot/chats", nil), 200)
	if v := e.offered(t, admin, "copilot"); v["on"] != true {
		t.Errorf("Administration, Apps: %v", v)
	}
}

// TestOpenSigningIsSaid: an admin is told how many signing requests wait
// before PDF and signing go off, and each sender after, in the bell, where
// it shows though Signing's own are hidden. PDF needs no engine for that:
// a switch over the running Signing stands for the app's.
func TestOpenSigningIsSaid(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", true, "")
	una := e.user("una", false, "")
	c := e.client()
	must(t, c.signin("una", pw), 200)
	sw := appswitch.New(appswitch.Deps{Pool: e.app.Pool, Log: slog.Default(), Open: map[string]appswitch.Waiting{"pdf": e.app.Signing}})
	stops := func() []string {
		t.Helper()
		views, err := sw.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return views[slices.IndexFunc(views, func(v appswitch.View) bool { return v.ID == "pdf" })].Stops
	}
	if s := stops(); strings.Contains(s[0], "wait") {
		t.Errorf("nothing waits: %v", s)
	}
	for _, status := range []string{"active", "active", "completed", "draft"} {
		if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO sign_requests (owner_id, file_id, folder, name, status, doc, doc_sha256, original_sha256)
			VALUES ($1, 1, '/', 'Lease', $2, '', '', '')`, una.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	if s := stops(); s[0] != "2 signing requests still wait for signatures; their senders are told" {
		t.Errorf("before: %v", s)
	}
	by := audit.Actor{ID: ada.ID, Name: "ada"}
	for range 2 { // switched off once, asked twice: told once
		if err := sw.Set(t.Context(), by, "pdf", false); err != nil {
			t.Fatal(err)
		}
	}
	bell := list(must(t, c.do("GET", "/api/v1/notifications", nil), 200), "items")
	if len(bell) != 1 || !strings.Contains(fmt.Sprint(obj(bell[0])["subject"]), "nobody can sign 2 signing requests of yours") {
		t.Errorf("the sender's bell: %v", bell)
	}
}

// offered is an app as Administration, Apps has it.
func (e *env) offered(t *testing.T, c *client, id string) map[string]any {
	t.Helper()
	for _, a := range list(must(t, c.do("GET", "/api/v1/admin/apps", nil), 200), "apps") {
		if obj(a)["id"] == id {
			return obj(a)
		}
	}
	t.Fatalf("no app %s", id)
	return nil
}

// plain is a request from outside: nobody signed in, any method.
func (e *env) plain(t *testing.T, method, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.base+path, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}
