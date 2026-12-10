package caldav_test

// Hearth Mail's ActiveSync DAV bridge against Hearth's own CalDAV and
// CardDAV (docs/mail-integration.md, step 5).
//
// The bridge is Rust, in the hearth-mail repository; it was built and
// proven against Nextcloud. This file is that client again in Go: the
// same requests, byte for byte where they are fixed bodies, read the same
// way, driven through the same steps. Each piece says where it comes
// from:
//
//	crates/dav-client/src/xml/request.rs   the request bodies
//	crates/dav-client/src/discovery.rs     discover, list_collections, change_markers
//	crates/dav-client/src/sync.rs          sync_collection (pages, 404s, the invalid token)
//	crates/dav-client/src/fetch.rs         multiget, get
//	crates/dav-client/src/write.rs         put, delete, mkcalendar
//	crates/dav-client/src/href.rs          the canonical form of an href
//	crates/dav-client/src/xml/multistatus.rs  which properties are read, and only from 2xx propstats
//	crates/activesync/src/dav.rs           list (folders, defaults, the calendars it makes), changes, apply
//
// What the real bridge does against a running Hearth is the Rust side's
// replay; what is proven here is that Hearth answers every request the
// bridge sends in the way the bridge's code reads it.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The fixed bodies of crates/dav-client/src/xml/request.rs, verbatim.
const (
	propfindPrincipal = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cr="urn:ietf:params:xml:ns:carddav">
<d:prop><d:current-user-principal/><c:calendar-home-set/><cr:addressbook-home-set/></d:prop>
</d:propfind>`
	propfindHomes = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cr="urn:ietf:params:xml:ns:carddav">
<d:prop><c:calendar-home-set/><cr:addressbook-home-set/></d:prop>
</d:propfind>`
	propfindCollections = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/" xmlns:ic="http://apple.com/ns/ical/">
<d:prop><d:resourcetype/><d:displayname/><c:supported-calendar-component-set/><cs:getctag/><d:sync-token/><ic:calendar-color/><d:current-user-privilege-set/></d:prop>
</d:propfind>`
	propfindETag = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/></d:prop></d:propfind>`
	propfindTokens = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/">
<d:prop><d:sync-token/><cs:getctag/></d:prop></d:propfind>`
)

// xmlEsc is quick_xml's escape, as request.rs applies it to tokens,
// hrefs and names.
func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}

// syncBody is request.rs sync_collection.
func syncBody(token string) string {
	b := `<?xml version="1.0" encoding="utf-8"?><d:sync-collection xmlns:d="DAV:">`
	if token == "" {
		b += "<d:sync-token/>"
	} else {
		b += "<d:sync-token>" + xmlEsc(token) + "</d:sync-token>"
	}
	return b + "<d:sync-level>1</d:sync-level><d:prop><d:getetag/></d:prop></d:sync-collection>"
}

// multigetBody is request.rs multiget: hrefs are paths.
func multigetBody(book bool, hrefs []string) string {
	root, ns, data := "c:calendar-multiget", "urn:ietf:params:xml:ns:caldav", "c:calendar-data"
	if book {
		root, ns, data = "c:addressbook-multiget", "urn:ietf:params:xml:ns:carddav", "c:address-data"
	}
	b := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><%s xmlns:d="DAV:" xmlns:c="%s"><d:prop><d:getetag/><%s/></d:prop>`, root, ns, data)
	for _, h := range hrefs {
		b += "<d:href>" + xmlEsc(h) + "</d:href>"
	}
	return b + "</" + root + ">"
}

// mkcalendarBody is request.rs mkcalendar.
func mkcalendarBody(name string, comps ...string) string {
	b := `<?xml version="1.0" encoding="utf-8"?><c:mkcalendar xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:set><d:prop><d:displayname>` +
		xmlEsc(name) + `</d:displayname><c:supported-calendar-component-set>`
	for _, c := range comps {
		b += `<c:comp name="` + c + `"/>`
	}
	return b + "</c:supported-calendar-component-set></d:prop></d:set></c:mkcalendar>"
}

// canon is href.rs canonical_path: each segment decoded and encoded
// again with everything but RFC 3986's unreserved characters escaped.
// The bridge keys the items a device holds by hrefs in this form, and
// sends them back in multigets, so Hearth must take them.
func canon(p string) string {
	if u, err := url.Parse(strings.TrimSpace(p)); err == nil && u.Host != "" {
		p = u.EscapedPath()
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		d, err := url.PathUnescape(s)
		if err != nil {
			d = s
		}
		var b strings.Builder
		for _, c := range []byte(d) {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, "%%%02X", c)
			}
		}
		segs[i] = b.String()
	}
	return strings.Join(segs, "/")
}

// The multistatus as multistatus.rs reads it.
type msXML struct {
	Responses []struct {
		Hrefs     []string `xml:"DAV: href"`
		Status    string   `xml:"DAV: status"`
		Propstats []struct {
			Status string  `xml:"DAV: status"`
			Prop   propXML `xml:"DAV: prop"`
		} `xml:"DAV: propstat"`
		Error *struct {
			Inner []struct{ XMLName xml.Name } `xml:",any"`
		} `xml:"DAV: error"`
	} `xml:"DAV: response"`
	SyncToken *string `xml:"DAV: sync-token"`
}

type hrefXML struct {
	Href string `xml:"DAV: href"`
}

type propXML struct {
	DisplayName  *string `xml:"DAV: displayname"`
	ResourceType *struct {
		Calendar    *struct{} `xml:"urn:ietf:params:xml:ns:caldav calendar"`
		Addressbook *struct{} `xml:"urn:ietf:params:xml:ns:carddav addressbook"`
	} `xml:"DAV: resourcetype"`
	Comps *struct {
		Comp []struct {
			Name string `xml:"name,attr"`
		} `xml:"urn:ietf:params:xml:ns:caldav comp"`
	} `xml:"urn:ietf:params:xml:ns:caldav supported-calendar-component-set"`
	CTag      *string  `xml:"http://calendarserver.org/ns/ getctag"`
	SyncToken *string  `xml:"DAV: sync-token"`
	Color     *string  `xml:"http://apple.com/ns/ical/ calendar-color"`
	ETag      *string  `xml:"DAV: getetag"`
	CalData   *string  `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
	AddrData  *string  `xml:"urn:ietf:params:xml:ns:carddav address-data"`
	CUP       *hrefXML `xml:"DAV: current-user-principal"`
	CalHome   *hrefXML `xml:"urn:ietf:params:xml:ns:caldav calendar-home-set"`
	BookHome  *hrefXML `xml:"urn:ietf:params:xml:ns:carddav addressbook-home-set"`
	Privs     *struct {
		Privilege []struct {
			Write        *struct{} `xml:"DAV: write"`
			WriteContent *struct{} `xml:"DAV: write-content"`
			All          *struct{} `xml:"DAV: all"`
		} `xml:"DAV: privilege"`
	} `xml:"DAV: current-user-privilege-set"`
}

// davResp is one response as the client's code uses it: the first href,
// the response's own status, the properties of its 2xx propstats.
type davResp struct {
	href   string
	status int
	trunc  bool
	// props read
	name, ctag, token, etag, data, cup, calHome, bookHome string
	hasType, calendar, book, hasComps                     bool
	event, todo, journal                                  bool
	// writable is current-user-privilege-set read as multistatus.rs
	// writable(): nil when the server did not say.
	writable *bool
	hasETag  bool
	hasData  bool
}

func statusCode(line string) int {
	f := strings.Fields(line)
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

func parseMS(t *testing.T, body string) ([]davResp, *string) {
	t.Helper()
	var ms msXML
	if err := xml.Unmarshal([]byte(body), &ms); err != nil {
		t.Fatalf("multistatus unreadable: %v\n%s", err, body)
	}
	var out []davResp
	for _, r := range ms.Responses {
		if len(r.Hrefs) == 0 {
			t.Fatalf("a response without an href:\n%s", body)
		}
		d := davResp{href: canon(r.Hrefs[0]), status: statusCode(r.Status)}
		if r.Error != nil {
			for _, c := range r.Error.Inner {
				if c.XMLName.Local == "number-of-matches-within-limits" {
					d.trunc = true
				}
			}
		}
		for _, ps := range r.Propstats {
			if ps.Status == "" {
				t.Fatalf("a propstat without a status:\n%s", body)
			}
			if c := statusCode(ps.Status); c < 200 || c >= 300 {
				continue
			}
			p := ps.Prop
			if p.DisplayName != nil {
				d.name = strings.TrimSpace(*p.DisplayName)
			}
			if p.ResourceType != nil {
				d.hasType, d.calendar, d.book = true, p.ResourceType.Calendar != nil, p.ResourceType.Addressbook != nil
			}
			if p.Comps != nil {
				d.hasComps = true
				for _, c := range p.Comps.Comp {
					switch strings.ToUpper(c.Name) {
					case "VEVENT":
						d.event = true
					case "VTODO":
						d.todo = true
					case "VJOURNAL":
						d.journal = true
					}
				}
			}
			if p.CTag != nil {
				d.ctag = strings.TrimSpace(*p.CTag)
			}
			if p.SyncToken != nil {
				d.token = strings.TrimSpace(*p.SyncToken)
			}
			if p.ETag != nil {
				d.etag, d.hasETag = strings.TrimSpace(*p.ETag), true
			}
			if p.CalData != nil {
				d.data, d.hasData = strings.TrimLeft(*p.CalData, " \t\r\n"), true
			}
			if p.AddrData != nil {
				d.data, d.hasData = strings.TrimLeft(*p.AddrData, " \t\r\n"), true
			}
			if p.CUP != nil {
				d.cup = strings.TrimSpace(p.CUP.Href)
			}
			if p.CalHome != nil {
				d.calHome = strings.TrimSpace(p.CalHome.Href)
			}
			if p.BookHome != nil {
				d.bookHome = strings.TrimSpace(p.BookHome.Href)
			}
			if p.Privs != nil {
				w := false
				for _, pr := range p.Privs.Privilege {
					if pr.Write != nil || pr.WriteContent != nil || pr.All != nil {
						w = true
					}
				}
				d.writable = &w
			}
		}
		out = append(out, d)
	}
	return out, ms.SyncToken
}

// bridge is the client: one signed-in person at the DAV root the bridge
// is configured with (HEARTH_MAIL_DAV_URL, its trailing slash trimmed:
// crates/activesync/src/bridge.rs parse).
type bridge struct {
	t *testing.T
	e *env
	w who
	// sent counts requests by method (how many MKCALENDARs a listing
	// made, how many requests a sync cost).
	sent map[string]int
}

const davRoot = "/remote.php/dav"

func newBridge(t *testing.T, e *env, w who) *bridge {
	return &bridge{t: t, e: e, w: w, sent: map[string]int{}}
}

func (b *bridge) do(method, path, body string, headers ...string) resp {
	b.sent[method]++
	return b.e.do(b.w, method, path, body, headers...)
}

// xmlReq is client.rs xml_request: Depth and the XML content type.
func (b *bridge) xmlReq(method, path, depth, body string) resp {
	return b.do(method, path, body, "Depth", depth, "Content-Type", "application/xml; charset=utf-8")
}

// multistatus is client.rs multistatus: any 2xx with a multistatus body.
func (b *bridge) multistatus(method, path, depth, body string) []davResp {
	b.t.Helper()
	r := b.xmlReq(method, path, depth, body)
	if r.status < 200 || r.status > 299 {
		b.t.Fatalf("%s %s: status %d\n%s", method, path, r.status, r.body)
	}
	out, _ := parseMS(b.t, r.body)
	return out
}

// propfindOne is discovery.rs propfind_one.
func (b *bridge) propfindOne(path, body string) davResp {
	b.t.Helper()
	rs := b.multistatus("PROPFIND", path, "0", body)
	if len(rs) == 0 {
		b.t.Fatalf("an empty multistatus for a depth 0 PROPFIND of %s", path)
	}
	return rs[0]
}

type homes struct{ principal, calendar, book string }

// discover is discovery.rs discover: one PROPFIND when the root answers
// the home sets, two when they are only on the principal.
func (b *bridge) discover() homes {
	b.t.Helper()
	root := b.propfindOne(davRoot, propfindPrincipal)
	if root.cup == "" {
		b.t.Fatal("the DAV root names no current-user-principal")
	}
	h := homes{principal: canon(root.cup)}
	if root.calHome != "" || root.bookHome != "" {
		h.calendar, h.book = canon(root.calHome), canon(root.bookHome)
		return h
	}
	p := b.propfindOne(h.principal, propfindHomes)
	if p.calHome != "" {
		h.calendar = canon(p.calHome)
	}
	if p.bookHome != "" {
		h.book = canon(p.bookHome)
	}
	return h
}

// collection is discovery.rs Collection.
type collection struct {
	href, name, ctag, token string
	book                    bool
	event, todo, journal    bool
	writable                *bool
}

// listCollections is discovery.rs list_collections and collection():
// members that are neither calendar nor address book are left out; a
// calendar without the component property holds everything.
func (b *bridge) listCollections(home string) []collection {
	b.t.Helper()
	var out []collection
	for _, r := range b.multistatus("PROPFIND", home, "1", propfindCollections) {
		if !r.hasType || (!r.calendar && !r.book) {
			continue
		}
		c := collection{href: r.href, name: r.name, ctag: r.ctag, token: r.token, book: !r.calendar && r.book, writable: r.writable}
		if !c.book {
			if r.hasComps {
				c.event, c.todo, c.journal = r.event, r.todo, r.journal
			} else {
				c.event, c.todo, c.journal = true, true, true
			}
		}
		out = append(out, c)
	}
	return out
}

func (c collection) canWrite() bool { return c.writable == nil || *c.writable }

// folder is a cloud collection as an ActiveSync folder (dav.rs list).
type folder struct {
	class string // Calendar, Tasks, Notes, Contacts
	def   bool   // the default folder of its class (the first listed)
	name  string
	href  string
}

// list is dav.rs list(): the writable collections as folders, defaults
// first seen; a "Tasks" or "Notes" calendar is made when no writable
// calendar holds to-dos or journals.
func (b *bridge) list() []folder {
	b.t.Helper()
	h := b.discover()
	var cols []collection
	if h.calendar != "" {
		cols = append(cols, b.listCollections(h.calendar)...)
		made := false
		for _, want := range []struct {
			todo, journal bool
			path, name    string
			comp          string
		}{{true, false, "tasks-activesync/", "Tasks", "VTODO"}, {false, true, "notes-activesync/", "Notes", "VJOURNAL"}} {
			present := false
			for _, c := range cols {
				if !c.book && c.canWrite() && ((want.todo && c.todo) || (want.journal && c.journal)) {
					present = true
				}
			}
			if !present {
				r := b.do("MKCALENDAR", h.calendar+want.path, mkcalendarBody(want.name, want.comp), "Content-Type", "application/xml; charset=utf-8")
				if r.status < 200 || r.status > 299 {
					b.t.Fatalf("MKCALENDAR %s: %d %s", want.path, r.status, r.body)
				}
				made = true
			}
		}
		if made {
			cols = b.listCollections(h.calendar)
		}
	}
	if h.book != "" {
		cols = append(cols, b.listCollections(h.book)...)
	}
	var out []folder
	seen := map[string]bool{}
	add := func(class string, c collection) {
		name := c.name
		if name == "" {
			p := strings.Split(strings.TrimRight(c.href, "/"), "/")
			name = p[len(p)-1]
		}
		out = append(out, folder{class: class, def: !seen[class], name: name, href: c.href})
		seen[class] = true
	}
	for _, c := range cols {
		if !c.canWrite() {
			continue
		}
		if c.book {
			add("Contacts", c)
			continue
		}
		if c.event {
			add("Calendar", c)
		}
		if c.todo {
			add("Tasks", c)
		}
		if c.journal {
			add("Notes", c)
		}
	}
	return out
}

// defaultOf is the default folder of a class in a listing.
func defaultOf(t *testing.T, fs []folder, class string) folder {
	t.Helper()
	for _, f := range fs {
		if f.class == class && f.def {
			return f
		}
	}
	t.Fatalf("no default %s folder in %+v", class, fs)
	return folder{}
}

// errInvalidToken is DavError::InvalidSyncToken.
var errInvalidToken = fmt.Errorf("the sync token is no longer valid")

type member struct{ href, etag string }

// syncCollection is sync.rs sync_collection: pages followed while the
// answer is truncated (a 507 response for the collection), the later
// page winning; 403 or 409 with DAV:valid-sync-token is the invalid
// token; a 404 response is a removed member; the collection itself is
// not a member; the answer must carry a sync-token.
func (b *bridge) syncCollection(coll, token string) (changed []member, removed []string, next string, err error) {
	b.t.Helper()
	state := map[string]*member{}
	gone := map[string]bool{}
	for page := 0; page < 100; page++ {
		r := b.xmlReq("REPORT", coll, "0", syncBody(token))
		if (r.status == 403 || r.status == 409) && strings.Contains(r.body, "valid-sync-token") {
			var e struct {
				XMLName xml.Name
				Inner   []struct{ XMLName xml.Name } `xml:",any"`
			}
			if xml.Unmarshal([]byte(r.body), &e) == nil && e.XMLName.Space == "DAV:" && e.XMLName.Local == "error" {
				for _, c := range e.Inner {
					if c.XMLName.Space == "DAV:" && c.XMLName.Local == "valid-sync-token" {
						return nil, nil, "", errInvalidToken
					}
				}
			}
		}
		if r.status < 200 || r.status > 299 {
			b.t.Fatalf("sync-collection of %s from %q: %d\n%s", coll, token, r.status, r.body)
		}
		rs, tok := parseMS(b.t, r.body)
		if tok == nil {
			b.t.Fatalf("a sync-collection answer without a sync-token:\n%s", r.body)
		}
		truncated := false
		for _, m := range rs {
			switch {
			case m.status == 507 || m.trunc:
				truncated = true
			case m.status == 404:
				gone[m.href] = true
				delete(state, m.href)
			case m.status != 0 && (m.status < 200 || m.status > 299):
				b.t.Fatalf("sync-collection member with status %d", m.status)
			default:
				if strings.TrimRight(m.href, "/") == strings.TrimRight(canon(coll), "/") {
					continue
				}
				delete(gone, m.href)
				state[m.href] = &member{m.href, m.etag}
			}
		}
		token = strings.TrimSpace(*tok)
		if !truncated {
			for _, m := range state {
				changed = append(changed, *m)
			}
			for h := range gone {
				removed = append(removed, h)
			}
			sort.Slice(changed, func(i, j int) bool { return changed[i].href < changed[j].href })
			sort.Strings(removed)
			return changed, removed, token, nil
		}
	}
	b.t.Fatal("sync-collection still truncated after 100 pages")
	return nil, nil, "", nil
}

type resource struct{ href, etag, data string }

// multiget is fetch.rs multiget and read_multiget: batches of 100 hrefs
// (Limits::default multiget_batch), found when the response has the
// data in a 2xx propstat, otherwise missing.
func (b *bridge) multiget(coll string, book bool, hrefs []string) (found []resource, missing []string) {
	b.t.Helper()
	for len(hrefs) > 0 {
		n := min(100, len(hrefs))
		batch := hrefs[:n]
		hrefs = hrefs[n:]
		answered := map[string]bool{}
		for _, r := range b.multistatus("REPORT", coll, "1", multigetBody(book, batch)) {
			answered[r.href] = true
			if (r.status == 0 || r.status >= 200 && r.status <= 299) && r.hasData {
				found = append(found, resource{r.href, r.etag, r.data})
			} else {
				missing = append(missing, r.href)
			}
		}
		for _, h := range batch {
			if !answered[h] {
				missing = append(missing, h)
			}
		}
	}
	return found, missing
}

// get is fetch.rs get: the body and the ETag header.
func (b *bridge) get(href string) (resource, int) {
	r := b.do("GET", href, "")
	return resource{href: href, etag: r.header.Get("ETag"), data: r.body}, r.status
}

// put is write.rs put: conditional, the new ETag from the header or,
// when the server sends none, from a PROPFIND. It answers the status
// for a refusal (412: the precondition failed).
func (b *bridge) put(href string, book bool, body, ifMatch string) (string, int) {
	b.t.Helper()
	ct := "text/calendar; charset=utf-8"
	if book {
		ct = "text/vcard; charset=utf-8"
	}
	var r resp
	if ifMatch == "" {
		r = b.do("PUT", href, body, "Content-Type", ct, "If-None-Match", "*")
	} else {
		r = b.do("PUT", href, body, "Content-Type", ct, "If-Match", ifMatch)
	}
	if r.status < 200 || r.status > 299 {
		return "", r.status
	}
	if tag := r.header.Get("ETag"); tag != "" {
		return tag, r.status
	}
	p := b.propfindOne(href, propfindETag)
	if !p.hasETag {
		b.t.Fatalf("no ETag for a resource just written: %s", href)
	}
	return p.etag, r.status
}

// del is write.rs delete.
func (b *bridge) del(href, ifMatch string) int {
	if ifMatch == "" {
		return b.do("DELETE", href, "").status
	}
	return b.do("DELETE", href, "", "If-Match", ifMatch).status
}

// markers is discovery.rs change_markers: what a waiting Ping repeats.
func (b *bridge) markers(coll string) (token, ctag string) {
	p := b.propfindOne(coll, propfindTokens)
	return p.token, p.ctag
}

// davFolder is dav.rs DavFolder: a folder's state on one device.
type davFolder struct {
	token   string
	primed  bool
	have    map[string][2]string // server id -> href, etag
	pending []string
	nextID  int
}

func newFolder() *davFolder { return &davFolder{have: map[string][2]string{}} }

func (f *davFolder) idOf(href string) string {
	for id, v := range f.have {
		if v[0] == href {
			return id
		}
	}
	return ""
}

func (f *davFolder) newID() string {
	f.nextID++
	return strconv.Itoa(f.nextID)
}

// changes is dav.rs changes(): the cloud's changes since the folder's
// token; an invalid token starts again from an empty one, and what a
// full listing no longer lists is gone.
func (b *bridge) changes(coll string, f *davFolder) (deleted, changed []string) {
	b.t.Helper()
	token := ""
	if f.primed {
		token = f.token
	}
	full := token == ""
	ch, rm, next, err := b.syncCollection(coll, token)
	if err == errInvalidToken {
		ch, rm, next, err = b.syncCollection(coll, "")
		full = true
	}
	if err != nil {
		b.t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, m := range ch {
		listed[m.href] = true
		if id := f.idOf(m.href); id != "" {
			if f.have[id][1] != m.etag {
				changed = append(changed, id)
			}
		} else if !contains(f.pending, m.href) {
			f.pending = append(f.pending, m.href)
		}
	}
	var removed []string
	if full {
		for _, v := range f.have {
			if !listed[v[0]] {
				removed = append(removed, v[0])
			}
		}
	} else {
		removed = rm
	}
	for _, href := range removed {
		if id := f.idOf(href); id != "" {
			delete(f.have, id)
			deleted = append(deleted, id)
		}
		f.pending = without(f.pending, href)
	}
	f.token, f.primed = next, true
	sort.Strings(deleted)
	sort.Strings(changed)
	return deleted, changed
}

// hasChanges is dav.rs has_changes: the collection's sync-token property
// differs from the folder's token (Ping, GetItemEstimate).
func (b *bridge) hasChanges(coll string, f *davFolder) bool {
	if len(f.pending) > 0 {
		return true
	}
	tok, _ := b.markers(coll)
	return tok != "" && tok != f.token
}

// pull is the second half of dav.rs sync_folder: the changed and pending
// items read with one multiget per window, kept with their ETags. It
// answers each item's text by server id.
func (b *bridge) pull(coll string, book bool, f *davFolder, changed []string, window int) map[string]string {
	b.t.Helper()
	var hrefs []string
	for _, id := range changed {
		hrefs = append(hrefs, f.have[id][0])
	}
	take := min(window-len(hrefs), len(f.pending))
	if take < 0 {
		take = 0
	}
	hrefs = append(hrefs, f.pending[:take]...)
	f.pending = f.pending[take:]
	out := map[string]string{}
	if len(hrefs) == 0 {
		return out
	}
	found, _ := b.multiget(coll, book, hrefs)
	for _, r := range found {
		id := f.idOf(r.href)
		if id == "" {
			id = f.newID()
		}
		f.have[id] = [2]string{r.href, r.etag}
		out[id] = r.data
	}
	return out
}

// add is dav.rs apply() for an Add: a random 32-digit hex name, created
// only if absent.
func (b *bridge) add(coll string, book bool, f *davFolder, body string) (id string, status int) {
	b.t.Helper()
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	ext := ".ics"
	if book {
		ext = ".vcf"
	}
	href := canon(coll) + hex.EncodeToString(raw) + ext
	tag, status := b.put(href, book, body, "")
	if status < 200 || status > 299 {
		return "", status
	}
	id = f.newID()
	f.have[id] = [2]string{href, tag}
	return id, status
}

// change is dav.rs apply() for a Change: the stored text is read, the
// cloud wins when its ETag is not the one the device has, and the PUT is
// conditional on the ETag the device has. edit rewrites the text. It
// answers "ok", "conflict" or "notfound".
func (b *bridge) change(book bool, f *davFolder, id string, edit func(string) string) string {
	b.t.Helper()
	v, ok := f.have[id]
	if !ok {
		return "notfound"
	}
	cur, status := b.get(v[0])
	if status == 404 || status == 410 {
		return "notfound"
	}
	if status != 200 {
		b.t.Fatalf("GET %s: %d", v[0], status)
	}
	if cur.etag != "" && cur.etag != v[1] {
		return "conflict"
	}
	tag, status := b.put(v[0], book, edit(cur.data), v[1])
	switch {
	case status == 412:
		return "conflict"
	case status < 200 || status > 299:
		b.t.Fatalf("PUT %s: %d", v[0], status)
	}
	f.have[id] = [2]string{v[0], tag}
	return "ok"
}

// remove is dav.rs apply() for a Delete: conditional on the ETag the
// device has; a 412 brings the item back down.
func (b *bridge) remove(f *davFolder, id string) int {
	v := f.have[id]
	delete(f.have, id)
	status := b.del(v[0], v[1])
	if status == 412 {
		f.pending = append(f.pending, v[0])
	}
	return status
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func without(xs []string, x string) []string {
	var out []string
	for _, y := range xs {
		if y != x {
			out = append(out, y)
		}
	}
	return out
}
