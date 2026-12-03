package ncimport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/pim"
)

// fakeMailServer answers as the mail server's DAV for one account: two
// cards in one address book, an event in one calendar, and empty books and
// calendars beside them (as the server made for every account). Resources
// are named without an extension, as it names them.
func fakeMailServer(t *testing.T, user, password string) *httptest.Server {
	t.Helper()
	home := map[string]string{"card": "/dav/card/" + user + "/", "cal": "/dav/cal/" + user + "/"}
	items := map[string]map[string]string{ // collection path -> name -> data
		home["card"] + "book1/": {
			"c1": "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:c1\r\nFN:Person One\r\nEND:VCARD\r\n",
			"c2": "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:c2\r\nFN:Person Two\r\nEND:VCARD\r\n",
		},
		home["card"] + "default/": {},
		home["cal"] + "cal1/": {
			"e1": "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:e1\r\nDTSTAMP:20261201T090000Z\r\n" +
				"DTSTART:20261210T090000Z\r\nDTEND:20261210T100000Z\r\nSUMMARY:Moved event\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
		},
		home["cal"] + "default/": {},
	}
	resp := func(href, props string) string {
		return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop>` + props +
			`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
	}
	ms := func(body string) string {
		return `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav" ` +
			`xmlns:cal="urn:ietf:params:xml:ns:caldav">` + body + `</d:multistatus>`
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != user || p != password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		path := r.URL.Path
		var body strings.Builder
		switch r.Method {
		case "PROPFIND":
			if kind := map[string]string{home["card"]: "card", home["cal"]: "cal"}[path]; kind != "" {
				body.WriteString(resp(path, "<d:resourcetype><d:collection/></d:resourcetype>"))
				for coll := range items {
					if strings.HasPrefix(coll, path) {
						rt := map[string]string{"card": "<card:addressbook/>", "cal": "<cal:calendar/>"}[kind]
						body.WriteString(resp(coll, "<d:resourcetype><d:collection/>"+rt+"</d:resourcetype><d:displayname>"+
							strings.TrimSuffix(strings.TrimPrefix(coll, path), "/")+"</d:displayname>"))
					}
				}
			} else if objs, ok := items[path]; ok {
				body.WriteString(resp(path, "<d:resourcetype><d:collection/></d:resourcetype>"))
				for name, data := range objs {
					body.WriteString(resp(path+name, fmt.Sprintf("<d:resourcetype/><d:getetag>\"%s\"</d:getetag><d:getcontentlength>%d</d:getcontentlength>",
						name, len(data))))
				}
			} else {
				w.WriteHeader(http.StatusNotFound)
				return
			}
		case "REPORT":
			objs := items[path]
			el := "cal:calendar-data"
			if strings.HasPrefix(path, home["card"]) {
				el = "card:address-data"
			}
			for name, data := range objs {
				body.WriteString(resp(path+name, `<d:getetag>"`+name+`"</d:getetag><`+el+`>`+xmlText(data)+`</`+el+`>`))
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		fmt.Fprint(w, ms(body.String()))
	}))
}

// TestMailServerCopy: the account's cards and event land in Hearth, the
// empty collections do not, and a second run copies nothing again.
func TestMailServerCopy(t *testing.T) {
	w := newWorld(t)
	const user, password = "nora@example.org", "mail password"
	srv := fakeMailServer(t, user, password)
	defer srv.Close()
	client, err := NewClient(srv.URL, user, password, Parallel, nil)
	if err != nil {
		t.Fatal(err)
	}
	src := NewMailServer(client)
	opt := Options{Calendars: true, Contacts: true}
	// A dry run first: it lists what it would copy and writes nothing
	// (the source has no files, which the dry run's folder list skips).
	if _, err := w.im.Run(w.ctx, src, w.acct, Options{Calendars: true, Contacts: true, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	// Hearth makes each account's default address book itself; the dry
	// run must not have put anything in any.
	books, err := w.pim.Collections(w.ctx, w.acct.pim(), pim.KindAddressBook)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range books {
		if objs, err := w.pim.Objects(w.ctx, w.acct.pim(), b); err != nil || len(objs) != 0 {
			t.Fatalf("the dry run wrote %d cards into %s (%v)", len(objs), b.Name, err)
		}
	}
	r1, err := w.im.Run(w.ctx, src, w.acct, opt)
	if err != nil {
		t.Fatal(err)
	}
	if k := kindOf(r1, "contacts"); k == nil || k.Created != 2 {
		t.Fatalf("contacts: %+v", k)
	}
	if k := kindOf(r1, "events"); k == nil || k.Created != 1 {
		t.Fatalf("events: %+v", k)
	}
	u := w.acct.pim()
	books, err = w.pim.Collections(w.ctx, u, pim.KindAddressBook)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range books {
		names = append(names, b.Name)
	}
	if strings.Contains(strings.Join(names, ","), "default") {
		t.Fatalf("an empty address book was copied: %v", names)
	}
	r2, err := w.im.Run(w.ctx, src, w.acct, opt)
	if err != nil {
		t.Fatal(err)
	}
	if k := kindOf(r2, "contacts"); k.Created != 0 || k.Unchanged != 2 {
		t.Fatalf("second run's contacts: %+v", k)
	}
	if k := kindOf(r2, "events"); k.Created != 0 || k.Unchanged != 1 {
		t.Fatalf("second run's events: %+v", k)
	}
}
