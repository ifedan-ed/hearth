package caldav_test

// The CalDAV and CardDAV server driven over HTTP, as clients drive it:
// every report, method and precondition against a real Hearth (Postgres,
// Valkey), with app passwords.

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/config"
	"hearth/internal/pim"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

const pw = "correct horse battery"

type env struct {
	t    *testing.T
	app  *app.App
	base string
}

type who struct {
	name, secret string
	id           int64
}

// newEnv starts a Hearth; opts change its settings first (the mail
// count test turns mail on).
func newEnv(t *testing.T, opts ...func(*config.Config)) *env {
	t.Helper()
	testenv.Postgres(t)
	testenv.Valkey(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := strings.Cut(srv.Listener.Addr().String(), ":")
	u, _ := url.Parse("http://localhost:" + port)
	cfg := &config.Config{
		PublicURL: u, DatabaseURL: os.Getenv("TEST_DATABASE_URL"), DatabaseMaxConns: 10,
		ValkeyURL: os.Getenv("TEST_VALKEY_URL"), MasterKey: key, LogLevel: "error",
		Storage:  config.Storage{Kind: "local", Dir: t.TempDir()},
		Files:    config.Files{SyncGoneDays: 90, SyncHashRate: 16 << 20, SyncRestoreGuard: config.RestoreGuardFolder, SyncLineageDir: t.TempDir()},
		Sessions: config.Sessions{Idle: time.Hour, Max: 24 * time.Hour, Confirm: 30 * time.Minute, AppIdle: 180 * 24 * time.Hour},
		Signin:   config.Signin{PerNetwork: 1000, Window: 15 * time.Minute, HashesAtOnce: 4},
	}
	for _, o := range opts {
		o(cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a, err := app.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	page := fstest.MapFS{"index.html": {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>`)}}
	h, err := a.Handler(page)
	if err != nil {
		t.Fatal(err)
	}
	go a.Hub.Run(ctx)
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		cancel()
		a.Close()
	})
	return &env{t: t, app: a, base: u.String()}
}

func (e *env) user(name, display string) who {
	e.t.Helper()
	u, err := e.app.Users.Create(context.Background(), audit.Actor{Name: "test"},
		users.NewUser{Username: name, Password: pw, Email: name + "@example.org", DisplayName: display})
	if err != nil {
		e.t.Fatal(err)
	}
	_, secret, err := e.app.Auth.CreateAppPassword(context.Background(), u.ID, "test", auth.ScopeDAV)
	if err != nil {
		e.t.Fatal(err)
	}
	return who{name, secret, u.ID}
}

type resp struct {
	status int
	header http.Header
	body   string
}

func (e *env) do(w who, method, path, body string, headers ...string) resp {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.base+path, rd)
	if w.name != "" {
		req.SetBasicAuth(w.name, w.secret)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, string(b)}
}

func must(t *testing.T, r resp, status int, contains ...string) resp {
	t.Helper()
	if r.status != status {
		t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
	}
	for _, c := range contains {
		if !strings.Contains(r.body, c) {
			t.Fatalf("answer lacks %q:\n%s", c, r.body)
		}
	}
	return r
}

func lacks(t *testing.T, r resp, s ...string) {
	t.Helper()
	for _, x := range s {
		if strings.Contains(r.body, x) {
			t.Fatalf("answer has %q:\n%s", x, r.body)
		}
	}
}

func ics(uid, extra string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20260101T000000Z\r\n" +
		strings.ReplaceAll(strings.TrimSpace(extra), "\n", "\r\n") + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

func vcf(uid, fn, mail string) string {
	return "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + uid + "\r\nFN:" + fn + "\r\nN:" + fn + ";;;;\r\nEMAIL;TYPE=WORK:" + mail + "\r\nEND:VCARD\r\n"
}

const cal = "/remote.php/dav/calendars/ada/personal/"
const book = "/remote.php/dav/addressbooks/users/ada/contacts/"

// Discovery as DAVx5, iOS and Thunderbird do it.
func TestDiscovery(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada Lovelace")
	r := must(t, e.do(ada, "PROPFIND", "/.well-known/caldav", ""), 301)
	if r.header.Get("Location") != "/remote.php/dav/" {
		t.Fatal(r.header)
	}
	must(t, e.do(who{}, "PROPFIND", "/remote.php/dav/", ""), 401)
	r = must(t, e.do(who{}, "OPTIONS", "/remote.php/dav/", ""), 200)
	if !strings.Contains(r.header.Get("DAV"), "calendar-access") || !strings.Contains(r.header.Get("DAV"), "addressbook") {
		t.Fatal(r.header)
	}
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/", `<d:propfind xmlns:d="DAV:"><d:prop><d:current-user-principal/></d:prop></d:propfind>`, "Depth", "0"),
		207, "<d:href>/remote.php/dav/principals/users/ada/</d:href>")
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/principals/users/ada/", `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:a="urn:ietf:params:xml:ns:carddav">
		<d:prop><c:calendar-home-set/><a:addressbook-home-set/><c:calendar-user-address-set/><c:schedule-inbox-URL/><d:displayname/><d:unknown/></d:prop></d:propfind>`, "Depth", "0"),
		207, "/remote.php/dav/calendars/ada/", "/remote.php/dav/addressbooks/users/ada/", "mailto:ada@example.org", "inbox/", "Ada Lovelace",
		"<d:unknown/></d:prop><d:status>HTTP/1.1 404 Not Found")
	r = must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/", `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/">
		<d:prop><d:resourcetype/><d:displayname/><cs:getctag/><c:supported-calendar-component-set/></d:prop></d:propfind>`, "Depth", "1"),
		207, "/remote.php/dav/calendars/ada/personal/", "<cal:calendar/>", "<cal:schedule-inbox/>", "<cal:schedule-outbox/>", `<cal:comp name="VTODO"/>`, "Personal")
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/addressbooks/users/ada/", `<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`, "Depth", "1"),
		207, book, "<card:addressbook/>")
	// Another person's home is not there.
	bob := e.user("bob", "Bob")
	must(t, e.do(bob, "PROPFIND", "/remote.php/dav/calendars/ada/", "", "Depth", "0"), 404)
	// But their principal is (for sharing and attendees), without homes.
	r = must(t, e.do(bob, "PROPFIND", "/remote.php/dav/principals/users/ada/", `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:displayname/><c:calendar-home-set/></d:prop></d:propfind>`, "Depth", "0"), 207, "Ada Lovelace")
	if strings.Contains(r.body, "/calendars/ada/") {
		t.Fatal("another's home is told")
	}
}

// Writing objects and the preconditions a client meets.
func TestPutAndPreconditions(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	body := ics("e1", "DTSTART:20261201T090000Z\nDTEND:20261201T100000Z\nSUMMARY:Planning")
	r := must(t, e.do(ada, "PUT", cal+"e1.ics", body, "Content-Type", "text/calendar", "If-None-Match", "*"), 201)
	tag := r.header.Get("ETag")
	if tag == "" {
		t.Fatal("no ETag for an unchanged store")
	}
	must(t, e.do(ada, "PUT", cal+"e1.ics", body, "If-None-Match", "*"), 412)
	must(t, e.do(ada, "PUT", cal+"e1.ics", body, "If-Match", `"nope"`), 412)
	r = must(t, e.do(ada, "GET", cal+"e1.ics", ""), 200, "SUMMARY:Planning")
	if r.header.Get("ETag") != tag || !strings.HasPrefix(r.header.Get("Content-Type"), "text/calendar") {
		t.Fatal(r.header)
	}
	must(t, e.do(ada, "GET", cal+"e1.ics", "", "If-None-Match", tag), 304)
	must(t, e.do(ada, "PUT", cal+"e1.ics", strings.Replace(body, "Planning", "Planning 2", 1), "If-Match", tag), 204)
	must(t, e.do(ada, "PUT", cal+"bad.ics", "BEGIN:VCALENDAR\r\nnonsense", "Content-Type", "text/calendar"), 403, "<cal:valid-calendar-data/>")
	must(t, e.do(ada, "PUT", cal+"dup.ics", body), 403, "<cal:no-uid-conflict><d:href>"+cal+"e1.ics</d:href>")
	must(t, e.do(ada, "PUT", cal+"m.ics", "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nMETHOD:REQUEST\r\n"+strings.SplitN(ics("m", "DTSTART:20261201T090000Z"), "PRODID:-//test//EN\r\n", 2)[1]),
		403, "<cal:valid-calendar-object-resource/>")
	must(t, e.do(ada, "PUT", cal+"x.ics", body, "Content-Type", "image/png"), 403, "supported-calendar-data")
	// A calendar that holds tasks only refuses an event.
	must(t, e.do(ada, "MKCALENDAR", "/remote.php/dav/calendars/ada/todo/", `<c:mkcalendar xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:set><d:prop>
		<d:displayname>Todo</d:displayname><c:supported-calendar-component-set><c:comp name="VTODO"/></c:supported-calendar-component-set></d:prop></d:set></c:mkcalendar>`), 201)
	must(t, e.do(ada, "PUT", "/remote.php/dav/calendars/ada/todo/e2.ics", ics("e2", "DTSTART:20261201T090000Z")), 403, "<cal:supported-calendar-component/>")
	must(t, e.do(ada, "MKCALENDAR", "/remote.php/dav/calendars/ada/todo/", ""), 403, "resource-must-be-null")
	// Deleting with a stale etag fails; with none it works.
	must(t, e.do(ada, "DELETE", cal+"e1.ics", "", "If-Match", `"stale"`), 412)
	must(t, e.do(ada, "DELETE", cal+"e1.ics", ""), 204)
	must(t, e.do(ada, "GET", cal+"e1.ics", ""), 404)
}

// calendar-query: time ranges over recurrences, expansion, text matches,
// alarms and tasks; calendar-multiget.
func TestCalendarQuery(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	must(t, e.do(ada, "PUT", cal+"w.ics", ics("weekly", "DTSTART:20261102T090000Z\nDTEND:20261102T100000Z\nRRULE:FREQ=WEEKLY;COUNT=10\nSUMMARY:Weekly sync\nBEGIN:VALARM\nACTION:DISPLAY\nTRIGGER:-PT15M\nEND:VALARM")), 201)
	must(t, e.do(ada, "PUT", cal+"o.ics", ics("once", "DTSTART:20261201T120000Z\nDTEND:20261201T130000Z\nSUMMARY:Lunch with Grace")), 201)
	must(t, e.do(ada, "PUT", cal+"t.ics", "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nBEGIN:VTODO\r\nUID:task\r\nDTSTAMP:20260101T000000Z\r\nSUMMARY:File taxes\r\nDUE:20261215T170000Z\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"), 201)
	q := func(filter string, extraProp string) resp {
		return e.do(ada, "REPORT", cal, `<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/>`+extraProp+`</d:prop>
			<c:filter><c:comp-filter name="VCALENDAR">`+filter+`</c:comp-filter></c:filter></c:calendar-query>`, "Depth", "1")
	}
	// The weekly event's 5th instance (Nov 30) is in this range; the one-off is not.
	r := must(t, q(`<c:comp-filter name="VEVENT"><c:time-range start="20261130T000000Z" end="20261201T000000Z"/></c:comp-filter>`, ""), 207, "w.ics")
	lacks(t, r, "o.ics", "t.ics")
	// After its last instance (Jan 4), only the weekly is gone.
	r = must(t, q(`<c:comp-filter name="VEVENT"><c:time-range start="20270201T000000Z" end="20270301T000000Z"/></c:comp-filter>`, ""), 207)
	lacks(t, r, "w.ics", "o.ics")
	// Expanded: each instance with its RECURRENCE-ID, no rule.
	r = must(t, q(`<c:comp-filter name="VEVENT"><c:time-range start="20261101T000000Z" end="20261117T000000Z"/></c:comp-filter>`,
		`<c:calendar-data><c:expand start="20261101T000000Z" end="20261117T000000Z"/></c:calendar-data>`), 207, "RECURRENCE-ID:20261102T090000Z", "RECURRENCE-ID:20261109T090000Z", "RECURRENCE-ID:20261116T090000Z")
	lacks(t, r, "RRULE")
	// Text: case-insensitive by default, negation, is-not-defined.
	must(t, q(`<c:comp-filter name="VEVENT"><c:prop-filter name="SUMMARY"><c:text-match>GRACE</c:text-match></c:prop-filter></c:comp-filter>`, ""), 207, "o.ics")
	r = must(t, q(`<c:comp-filter name="VEVENT"><c:prop-filter name="SUMMARY"><c:text-match negate-condition="yes">grace</c:text-match></c:prop-filter></c:comp-filter>`, ""), 207, "w.ics")
	lacks(t, r, "o.ics")
	r = must(t, q(`<c:comp-filter name="VEVENT"><c:prop-filter name="RRULE"><c:is-not-defined/></c:prop-filter></c:comp-filter>`, ""), 207, "o.ics")
	lacks(t, r, "w.ics")
	must(t, q(`<c:comp-filter name="VEVENT"><c:prop-filter name="SUMMARY"><c:text-match collation="i;bogus">x</c:text-match></c:prop-filter></c:comp-filter>`, ""), 403, "supported-collation")
	// An alarm firing at 08:45 on Nov 9.
	r = must(t, q(`<c:comp-filter name="VEVENT"><c:comp-filter name="VALARM"><c:time-range start="20261109T084000Z" end="20261109T085000Z"/></c:comp-filter></c:comp-filter>`, ""), 207, "w.ics")
	lacks(t, r, "o.ics")
	// Tasks.
	r = must(t, q(`<c:comp-filter name="VTODO"/>`, "<c:calendar-data/>"), 207, "t.ics", "File taxes")
	lacks(t, r, "w.ics")
	// Only some properties of the data.
	r = must(t, q(`<c:comp-filter name="VEVENT"><c:prop-filter name="UID"><c:text-match collation="i;octet">once</c:text-match></c:prop-filter></c:comp-filter>`,
		`<c:calendar-data><c:comp name="VCALENDAR"><c:prop name="VERSION"/><c:comp name="VEVENT"><c:prop name="SUMMARY"/><c:prop name="UID"/></c:comp></c:comp></c:calendar-data>`), 207, "SUMMARY:Lunch with Grace")
	lacks(t, r, "DTSTART")
	// Multiget: found and missing.
	must(t, e.do(ada, "REPORT", cal, `<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/><c:calendar-data/></d:prop>
		<d:href>`+cal+`o.ics</d:href><d:href>`+cal+`gone.ics</d:href></c:calendar-multiget>`, "Depth", "1"),
		207, "Lunch with Grace", cal+"gone.ics</d:href><d:status>HTTP/1.1 404")
	// Free/busy of the calendar.
	must(t, e.do(ada, "REPORT", cal, `<c:free-busy-query xmlns:c="urn:ietf:params:xml:ns:caldav"><c:time-range start="20261201T000000Z" end="20261202T000000Z"/></c:free-busy-query>`),
		200, "BEGIN:VFREEBUSY", "FREEBUSY:20261201T120000Z/20261201T130000Z")
	// A report the server does not know.
	must(t, e.do(ada, "REPORT", cal, `<x:nope xmlns:x="urn:x"/>`), 403, "supported-report")
}

var tokenRe = regexp.MustCompile(`<d:sync-token>([^<]+)</d:sync-token>`)

func token(t *testing.T, r resp) string {
	t.Helper()
	m := tokenRe.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatalf("no sync-token: %s", r.body)
	}
	return m[1]
}

// sync-collection as DAVx5 and Thunderbird use it.
func TestSync(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	sync := func(tok, limit string) resp {
		l := ""
		if limit != "" {
			l = "<d:limit><d:nresults>" + limit + "</d:nresults></d:limit>"
		}
		return e.do(ada, "REPORT", cal, `<d:sync-collection xmlns:d="DAV:"><d:sync-token>`+tok+`</d:sync-token><d:sync-level>1</d:sync-level>`+l+`<d:prop><d:getetag/></d:prop></d:sync-collection>`)
	}
	for _, u := range []string{"a", "b", "c"} {
		must(t, e.do(ada, "PUT", cal+u+".ics", ics(u, "DTSTART:20261201T090000Z")), 201)
	}
	r := must(t, sync("", ""), 207, cal+"a.ics", cal+"b.ics", cal+"c.ics")
	t0 := token(t, r)
	must(t, e.do(ada, "PUT", cal+"a.ics", ics("a", "DTSTART:20261202T090000Z")), 204)
	must(t, e.do(ada, "DELETE", cal+"b.ics", ""), 204)
	r = must(t, sync(t0, ""), 207, cal+"a.ics", cal+"b.ics</d:href><d:status>HTTP/1.1 404")
	lacks(t, r, cal+"c.ics")
	t1 := token(t, r)
	r = must(t, sync(t1, ""), 207)
	lacks(t, r, ".ics")
	// A limit: the first change and a 507 for the rest.
	must(t, e.do(ada, "PUT", cal+"d.ics", ics("d", "DTSTART:20261201T090000Z")), 201)
	must(t, e.do(ada, "PUT", cal+"e.ics", ics("e", "DTSTART:20261201T090000Z")), 201)
	r = must(t, sync(t1, "1"), 207, cal+"d.ics", "HTTP/1.1 507")
	lacks(t, r, cal+"e.ics")
	r = must(t, sync(token(t, r), ""), 207, cal+"e.ics")
	lacks(t, r, cal+"d.ics")
	must(t, sync("http://sabre.io/ns/sync/99999", ""), 403, "valid-sync-token")
	must(t, sync("garbage", ""), 403, "valid-sync-token")
	// The ctag moves with each change.
	c1 := e.do(ada, "PROPFIND", cal, `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><cs:getctag/></d:prop></d:propfind>`, "Depth", "0").body
	must(t, e.do(ada, "DELETE", cal+"e.ics", ""), 204)
	c2 := e.do(ada, "PROPFIND", cal, `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><cs:getctag/></d:prop></d:propfind>`, "Depth", "0").body
	if c1 == c2 {
		t.Fatal("ctag did not change")
	}
}

// Making, changing and deleting collections; MOVE between calendars.
func TestCollections(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	must(t, e.do(ada, "MKCALENDAR", "/remote.php/dav/calendars/ada/work/", `<c:mkcalendar xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:a="http://apple.com/ns/ical/"><d:set><d:prop>
		<d:displayname>Work</d:displayname><a:calendar-color>#FF8800FF</a:calendar-color><c:calendar-timezone>BEGIN:VCALENDAR
BEGIN:VTIMEZONE
TZID:Europe/Berlin
END:VTIMEZONE
END:VCALENDAR</c:calendar-timezone></d:prop></d:set></c:mkcalendar>`), 201)
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/work/", `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:a="http://apple.com/ns/ical/">
		<d:prop><d:displayname/><a:calendar-color/><c:calendar-timezone-id/><c:calendar-timezone/><d:current-user-privilege-set/></d:prop></d:propfind>`, "Depth", "0"),
		207, "Work", "#FF8800", "Europe/Berlin", "TZOFFSETTO:+0200", "<d:write-content/>")
	r := must(t, e.do(ada, "PROPPATCH", "/remote.php/dav/calendars/ada/work/", `<d:propertyupdate xmlns:d="DAV:" xmlns:a="http://apple.com/ns/ical/" xmlns:x="urn:x">
		<d:set><d:prop><d:displayname>Office</d:displayname><a:calendar-order>3</a:calendar-order><x:other>1</x:other></d:prop></d:set></d:propertyupdate>`), 207)
	if !strings.Contains(r.body, "<d:displayname/>") || !strings.Contains(r.body, "HTTP/1.1 403") {
		t.Fatal(r.body)
	}
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/work/", `<d:propfind xmlns:d="DAV:"><d:prop><d:displayname/></d:prop></d:propfind>`, "Depth", "0"), 207, "Office")
	// Extended MKCOL for an address book; a plain MKCOL is refused.
	must(t, e.do(ada, "MKCOL", "/remote.php/dav/addressbooks/users/ada/team/", `<d:mkcol xmlns:d="DAV:" xmlns:a="urn:ietf:params:xml:ns:carddav"><d:set><d:prop>
		<d:resourcetype><d:collection/><a:addressbook/></d:resourcetype><d:displayname>Team</d:displayname></d:prop></d:set></d:mkcol>`), 201)
	must(t, e.do(ada, "MKCOL", "/remote.php/dav/calendars/ada/plain/", ""), 403, "valid-resourcetype")
	// MOVE an event to the other calendar.
	must(t, e.do(ada, "PUT", cal+"m.ics", ics("mv", "DTSTART:20261201T090000Z")), 201)
	must(t, e.do(ada, "MOVE", cal+"m.ics", "", "Destination", e.base+"/remote.php/dav/calendars/ada/work/m.ics"), 201)
	must(t, e.do(ada, "GET", cal+"m.ics", ""), 404)
	must(t, e.do(ada, "GET", "/remote.php/dav/calendars/ada/work/m.ics", ""), 200, "UID:mv")
	// Export the calendar as one file.
	must(t, e.do(ada, "GET", "/remote.php/dav/calendars/ada/work/", ""), 200, "X-WR-CALNAME:Office", "UID:mv")
	must(t, e.do(ada, "DELETE", "/remote.php/dav/calendars/ada/work/", ""), 204)
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/work/", "", "Depth", "0"), 404)
	// The last calendar stays.
	must(t, e.do(ada, "DELETE", cal, ""), 409)
	// A subscription shows as subscribed, with its source.
	if _, err := e.app.PIM.CreateCollection(context.Background(), pim.User{ID: e.userID("ada"), Username: "ada"},
		pim.NewCollection{Kind: pim.KindSubscription, Name: "Holidays", URI: "holidays", SourceURL: "https://example.org/h.ics"}); err != nil {
		t.Fatal(err)
	}
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/", `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><d:resourcetype/><cs:source/></d:prop></d:propfind>`, "Depth", "1"),
		207, "/remote.php/dav/calendars/ada/holidays/", "<cs:subscribed/>", "https://example.org/h.ics")
	must(t, e.do(ada, "PUT", "/remote.php/dav/calendars/ada/holidays/x.ics", ics("x", "DTSTART:20261201T090000Z")), 403, "need-privileges")
}

func (e *env) userID(name string) int64 {
	u, _, err := e.app.Users.List(context.Background(), name, 0, 1)
	if err != nil || len(u) == 0 {
		e.t.Fatal(err)
	}
	return u[0].ID
}

// CardDAV: storing, queries with limits, multiget.
func TestCardDAV(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	must(t, e.do(ada, "PUT", book+"g.vcf", vcf("g", "Grace Hopper", "grace@navy.mil"), "Content-Type", "text/vcard", "If-None-Match", "*"), 201)
	must(t, e.do(ada, "PUT", book+"a.vcf", vcf("a", "Alan Turing", "alan@example.org"), "Content-Type", "text/vcard"), 201)
	must(t, e.do(ada, "PUT", book+"bad.vcf", "BEGIN:VCARD\r\nVERSION:4.0\r\nFN:No UID\r\nEND:VCARD\r\n", "Content-Type", "text/vcard"), 403, "<card:valid-address-data/>")
	must(t, e.do(ada, "PUT", book+"dup.vcf", vcf("g", "Again", "x@y"), "Content-Type", "text/vcard"), 403, "<card:no-uid-conflict><d:href>"+book+"g.vcf")
	q := func(filter, limit string) resp {
		return e.do(ada, "REPORT", book, `<a:addressbook-query xmlns:d="DAV:" xmlns:a="urn:ietf:params:xml:ns:carddav"><d:prop><d:getetag/><a:address-data/></d:prop>`+
			filter+limit+`</a:addressbook-query>`, "Depth", "1")
	}
	r := must(t, q(`<a:filter><a:prop-filter name="EMAIL"><a:text-match match-type="ends-with">navy.mil</a:text-match></a:prop-filter></a:filter>`, ""), 207, "g.vcf", "Grace Hopper")
	lacks(t, r, "a.vcf")
	r = must(t, q(`<a:filter test="allof"><a:prop-filter name="FN"><a:text-match match-type="starts-with">alan</a:text-match></a:prop-filter><a:prop-filter name="EMAIL"><a:param-filter name="TYPE"><a:text-match>work</a:text-match></a:param-filter></a:prop-filter></a:filter>`, ""), 207, "a.vcf")
	lacks(t, r, "g.vcf")
	r = must(t, q(`<a:filter><a:prop-filter name="FN"/></a:filter>`, `<a:limit><a:nresults>1</a:nresults></a:limit>`), 207, "HTTP/1.1 507")
	must(t, e.do(ada, "REPORT", book, `<a:addressbook-multiget xmlns:d="DAV:" xmlns:a="urn:ietf:params:xml:ns:carddav"><d:prop><a:address-data/></d:prop><d:href>`+book+`a.vcf</d:href></a:addressbook-multiget>`),
		207, "Alan Turing")
	must(t, e.do(ada, "GET", book, ""), 200, "Grace Hopper", "Alan Turing")
}

// Sharing as the oc:share and Apple's cs:share requests ask for it, and what a sharee may do.
func TestSharing(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	bob := e.user("bob", "Bob Builder")
	must(t, e.do(ada, "PUT", cal+"s.ics", ics("s", "DTSTART:20261201T090000Z\nSUMMARY:Shared")), 201)
	must(t, e.do(ada, "POST", cal, `<o:share xmlns:d="DAV:" xmlns:o="http://owncloud.org/ns"><o:set><d:href>principal:principals/users/bob</d:href></o:set></o:share>`,
		"Content-Type", "application/xml"), 200)
	must(t, e.do(ada, "PROPFIND", cal, `<d:propfind xmlns:d="DAV:" xmlns:o="http://owncloud.org/ns"><d:prop><o:invite/></d:prop></d:propfind>`, "Depth", "0"),
		207, "principal:principals/users/bob", "Bob Builder", "<oc:read/>")
	shared := "/remote.php/dav/calendars/bob/personal_shared_by_ada/"
	must(t, e.do(bob, "PROPFIND", "/remote.php/dav/calendars/bob/", `<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:current-user-privilege-set/></d:prop></d:propfind>`, "Depth", "1"),
		207, shared, "<cs:shared/>")
	must(t, e.do(bob, "GET", shared+"s.ics", ""), 200, "SUMMARY:Shared")
	must(t, e.do(bob, "PUT", shared+"new.ics", ics("new", "DTSTART:20261201T090000Z")), 403, "need-privileges", "write-content")
	// CalendarServer's form, read-write, by email address.
	must(t, e.do(ada, "POST", cal, `<cs:share xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><cs:set><d:href>mailto:bob@example.org</d:href><cs:read-write/></cs:set></cs:share>`), 200)
	must(t, e.do(bob, "PUT", shared+"new.ics", ics("new", "DTSTART:20261201T090000Z")), 201)
	must(t, e.do(ada, "GET", cal+"new.ics", ""), 200)
	// Removing it takes it out of bob's home.
	must(t, e.do(ada, "POST", cal, `<o:share xmlns:d="DAV:" xmlns:o="http://owncloud.org/ns"><o:remove><d:href>principal:principals/users/bob</d:href></o:remove></o:share>`), 200)
	must(t, e.do(bob, "GET", shared+"s.ics", ""), 404)
	must(t, e.do(ada, "POST", cal, `<o:share xmlns:d="DAV:" xmlns:o="http://owncloud.org/ns"><o:set><d:href>principal:principals/users/nobody</d:href></o:set></o:share>`), 403)
	// bob cannot share ada's calendar.
	must(t, e.do(ada, "POST", cal, `<o:share xmlns:d="DAV:" xmlns:o="http://owncloud.org/ns"><o:set><d:href>principal:principals/users/bob</d:href></o:set></o:share>`), 200)
	must(t, e.do(bob, "POST", shared, `<o:share xmlns:d="DAV:" xmlns:o="http://owncloud.org/ns"><o:set><d:href>principal:principals/users/ada</d:href></o:set></o:share>`), 403)
	// Publishing.
	must(t, e.do(ada, "POST", cal, `<cs:publish-calendar xmlns:cs="http://calendarserver.org/ns/"/>`), 202)
	must(t, e.do(ada, "PROPFIND", cal, `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><cs:publish-url/></d:prop></d:propfind>`, "Depth", "0"), 207, "/p/calendar/")
}

// Scheduling's outbox for free/busy, and finding people.
func TestOutboxAndPrincipals(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	bob := e.user("bob", "Bob Builder")
	must(t, e.do(bob, "PUT", "/remote.php/dav/calendars/bob/personal/b.ics", ics("b", "DTSTART:20261201T090000Z\nDTEND:20261201T110000Z")), 201)
	fb := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nMETHOD:REQUEST\r\nBEGIN:VFREEBUSY\r\nUID:fb1\r\nDTSTAMP:20261101T000000Z\r\nDTSTART:20261201T000000Z\r\nDTEND:20261202T000000Z\r\n" +
		"ORGANIZER:mailto:ada@example.org\r\nATTENDEE:mailto:bob@example.org\r\nATTENDEE:mailto:stranger@example.net\r\nEND:VFREEBUSY\r\nEND:VCALENDAR\r\n"
	must(t, e.do(ada, "POST", "/remote.php/dav/calendars/ada/outbox/", fb, "Content-Type", "text/calendar"),
		200, "2.0;Success", "FREEBUSY:20261201T090000Z/20261201T110000Z", "3.7;Invalid calendar user")
	// Only for oneself as organizer.
	must(t, e.do(bob, "POST", "/remote.php/dav/calendars/bob/outbox/", fb, "Content-Type", "text/calendar"), 403, "organizer-allowed")
	// Finding bob by name, as clients do for attendees.
	must(t, e.do(ada, "REPORT", "/remote.php/dav/principals/", `<d:principal-property-search xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
		<d:property-search><d:prop><d:displayname/></d:prop><d:match>builder</d:match></d:property-search>
		<d:prop><d:displayname/><c:calendar-user-address-set/></d:prop></d:principal-property-search>`, "Depth", "0"),
		207, "/remote.php/dav/principals/users/bob/", "mailto:bob@example.org")
	must(t, e.do(ada, "REPORT", "/remote.php/dav/principals/", `<d:principal-search-property-set xmlns:d="DAV:"/>`), 200, "calendar-user-address-set")
	// expand-property: the principal's homes, expanded.
	must(t, e.do(ada, "REPORT", "/remote.php/dav/principals/users/ada/", `<d:expand-property xmlns:d="DAV:"><d:property name="calendar-home-set" namespace="urn:ietf:params:xml:ns:caldav">
		<d:property name="resourcetype"/></d:property></d:expand-property>`), 207, "/remote.php/dav/calendars/ada/</d:href>", "<d:collection/>")
	// The inbox lists what scheduling delivered; a client deletes them.
	if _, err := e.app.PIM.Deliver(context.Background(), e.userID("ada"), "inv1.ics", "REQUEST", "u1", []byte(ics("u1", "DTSTART:20261201T090000Z"))); err != nil {
		t.Fatal(err)
	}
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/inbox/", `<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/><c:schedule-default-calendar-URL/></d:prop></d:propfind>`, "Depth", "1"),
		207, "inbox/inv1.ics", cal)
	must(t, e.do(ada, "DELETE", "/remote.php/dav/calendars/ada/inbox/inv1.ics", ""), 204)
	must(t, e.do(ada, "GET", "/remote.php/dav/calendars/ada/inbox/inv1.ics", ""), 404)
}
