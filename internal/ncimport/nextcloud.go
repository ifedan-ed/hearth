package ncimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hearth/internal/importkit"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// nextcloud is a Nextcloud account read through its public protocols as
// a client with an app password: WebDAV for files and versions, CalDAV
// and CardDAV, the Notes app's API. It only ever reads (Client refuses
// anything else).
type nextcloud struct {
	c    *Client
	user string
	// homes is where the account's calendars and address books are:
	// Nextcloud's own tree, or the mail server's (mailserver.go).
	homes davHomes
}

// davHomes names a DAV server's calendar and address book homes for an
// escaped user name.
type davHomes struct {
	calendars, addressBooks func(user string) string
}

// nextcloudHomes is Nextcloud's DAV tree (/remote.php/dav/...).
var nextcloudHomes = davHomes{
	calendars:    func(u string) string { return "/remote.php/dav/calendars/" + u + "/" },
	addressBooks: func(u string) string { return "/remote.php/dav/addressbooks/users/" + u + "/" },
}

// NewNextcloud is the Source for one Nextcloud account.
func NewNextcloud(c *Client) Source { return &nextcloud{c: c, user: c.user, homes: nextcloudHomes} }

func (n *nextcloud) ID() string { return n.c.base + " " + n.user }

func (n *nextcloud) Calendars() CollectionReader { return davCollections{n: n, kind: kindCalendar} }
func (n *nextcloud) AddressBooks() CollectionReader {
	return davCollections{n: n, kind: kindAddressBook}
}
func (n *nextcloud) Notes() NoteReader { return ncNotes{n} }
func (n *nextcloud) Files() FileReader { return n }

// home is the escaped address of one of the account's DAV homes.
func (n *nextcloud) home(kind string) string {
	u := url.PathEscape(n.user)
	switch kind {
	case kindCalendar:
		return n.homes.calendars(u)
	case kindAddressBook:
		return n.homes.addressBooks(u)
	}
	return "/remote.php/dav/files/" + u
}

// ------------------------------------------------- calendars, contacts --

// davCollections reads the calendar home or the address book home.
type davCollections struct {
	n    *nextcloud
	kind string
}

const collectionProps = `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:" xmlns:cal="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/"
 xmlns:x="http://apple.com/ns/ical/" xmlns:oc="http://owncloud.org/ns" xmlns:nc="http://nextcloud.org/ns">
<d:prop><d:resourcetype/><d:displayname/><x:calendar-color/><x:calendar-order/><cal:calendar-timezone/>
<cal:supported-calendar-component-set/><cs:source/><x:refreshrate/><oc:owner-principal/><nc:deleted-at/></d:prop>
</d:propfind>`

// Collections the generated ones Nextcloud makes itself: the birthdays
// calendar (made from the contacts, which are copied), the system address
// book of every account, and what apps publish as calendars or address
// books (Deck's boards, Talk's rooms).
func generated(uri string) string {
	switch {
	case uri == "contact_birthdays":
		return "the birthdays calendar Nextcloud makes from the contacts"
	case strings.HasPrefix(uri, "z-server-generated--"):
		return "the address book of the server's accounts"
	case strings.HasPrefix(uri, "app-generated--"), strings.HasPrefix(uri, "z-app-generated--"):
		return "made by another app"
	}
	return ""
}

func (d davCollections) Collections(ctx context.Context) ([]Collection, []Left, error) {
	home := d.n.home(d.kind)
	rs, err := d.n.c.propfind(ctx, home, 1, collectionProps)
	if err != nil {
		return nil, nil, err
	}
	me := "principals/users/" + d.n.user
	var out []Collection
	var left []Left
	for _, r := range rs {
		uri := path.Base(strings.TrimSuffix(r.Path, "/"))
		if strings.TrimSuffix(r.Path, "/")+"/" == mustUnescape(home) {
			continue
		}
		sub := r.isA(nsCS, "subscribed")
		if d.kind == kindCalendar && !r.isA(nsCalDAV, "calendar") && !sub {
			continue // inbox, outbox, the trash
		}
		if d.kind == kindAddressBook && !r.isA(nsCardDAV, "addressbook") {
			continue
		}
		name := r.text(nsDAV, "displayname")
		if name == "" {
			name = uri
		}
		if why := generated(uri); why != "" {
			left = append(left, Left{Name: name, Reason: why})
			continue
		}
		if r.text(nsNC, "deleted-at") != "" {
			left = append(left, Left{Name: name, Reason: "in Nextcloud's trash"})
			continue
		}
		if owner := strings.Trim(r.text(nsOC, "owner-principal"), "/"); owner != "" && !strings.HasSuffix(owner, me) {
			left = append(left, Left{Name: name, Reason: "shared with the account by " + path.Base(owner)})
			continue
		}
		c := Collection{URI: uri, Name: name, Color: color(r.text(nsApple, "calendar-color"))}
		if o, err := strconv.Atoi(r.text(nsApple, "calendar-order")); err == nil {
			c.Order = int32(o)
		}
		if d.kind == kindCalendar {
			c.TimeZone = zoneOf(r.text(nsCalDAV, "calendar-timezone"))
			if set, ok := r.prop(nsCalDAV, "supported-calendar-component-set"); ok {
				for _, k := range set.Kids {
					for _, a := range k.Attrs {
						if a.Name.Local == "name" {
							c.Components = append(c.Components, strings.ToUpper(a.Value))
						}
					}
				}
			}
			if sub {
				src, _ := r.prop(nsCS, "source")
				for _, k := range src.Kids {
					if k.XMLName.Local == "href" {
						c.SourceURL = strings.TrimSpace(k.Text)
					}
				}
				c.Refresh = refreshSeconds(r.text(nsApple, "refreshrate"))
				if c.SourceURL == "" {
					left = append(left, Left{Name: name, Reason: "a subscription without an address"})
					continue
				}
			} else if len(c.Components) == 0 {
				c.Components = []string{"VEVENT", "VTODO"}
			}
		}
		out = append(out, c)
	}
	return out, left, nil
}

func mustUnescape(p string) string {
	if u, err := url.PathUnescape(p); err == nil {
		return u
	}
	return p
}

// color is #rrggbb from Nextcloud's #rrggbb or #rrggbbaa ("" if neither).
func color(c string) string {
	c = strings.TrimSpace(c)
	if len(c) == 9 && c[0] == '#' {
		c = c[:7]
	}
	if len(c) == 7 && c[0] == '#' {
		if _, err := strconv.ParseUint(c[1:], 16, 32); err == nil {
			return strings.ToLower(c)
		}
	}
	return ""
}

var tzidRe = regexp.MustCompile(`(?m)^TZID[^:]*:(.+?)\r?$`)

// zoneOf is the zone a calendar-timezone (a VTIMEZONE) names.
func zoneOf(vtimezone string) string {
	if m := tzidRe.FindStringSubmatch(vtimezone); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

var durRe = regexp.MustCompile(`^P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

// refreshSeconds reads an ISO 8601 duration (PT4H, P1D); 0 when absent or
// unreadable, which Hearth turns into its own hour.
func refreshSeconds(d string) int32 {
	m := durRe.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(d)))
	if m == nil {
		return 0
	}
	mult := []int{7 * 86400, 86400, 3600, 60, 1}
	total := 0
	for i, s := range m[1:] {
		if v, err := strconv.Atoi(s); err == nil {
			total += v * mult[i]
		}
	}
	return int32(total)
}

func (d davCollections) collPath(c Collection) string {
	return d.n.home(d.kind) + url.PathEscape(c.URI) + "/"
}

func (d davCollections) Objects(ctx context.Context, c Collection) ([]ObjectRef, error) {
	if c.Subscription() {
		return nil, nil
	}
	rs, err := d.n.c.propfind(ctx, d.collPath(c), 1,
		`<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getetag/><d:getcontentlength/></d:prop></d:propfind>`)
	if err != nil {
		return nil, err
	}
	var out []ObjectRef
	for _, r := range rs {
		if strings.HasSuffix(r.Path, "/") || r.isA(nsDAV, "collection") {
			continue
		}
		size, _ := strconv.ParseInt(r.text(nsDAV, "getcontentlength"), 10, 64)
		out = append(out, ObjectRef{Name: path.Base(r.Path), ETag: strings.Trim(r.text(nsDAV, "getetag"), `"`), Size: size})
	}
	return out, nil
}

// fetchBatch is how many resources one multiget asks for.
const fetchBatch = 50

func (d davCollections) Fetch(ctx context.Context, c Collection, names []string) ([]Object, error) {
	report, dataNS, dataEl, ns := "calendar-multiget", nsCalDAV, "calendar-data", "urn:ietf:params:xml:ns:caldav"
	if d.kind == kindAddressBook {
		report, dataNS, dataEl, ns = "addressbook-multiget", nsCardDAV, "address-data", "urn:ietf:params:xml:ns:carddav"
	}
	base := d.collPath(c)
	var out []Object
	for i := 0; i < len(names); i += fetchBatch {
		var b strings.Builder
		fmt.Fprintf(&b, `<?xml version="1.0"?><c:%s xmlns:d="DAV:" xmlns:c="%s"><d:prop><d:getetag/><c:%s/></d:prop>`, report, ns, dataEl)
		for _, name := range names[i:min(i+fetchBatch, len(names))] {
			b.WriteString("<d:href>" + xmlText(base+url.PathEscape(name)) + "</d:href>")
		}
		fmt.Fprintf(&b, "</c:%s>", report)
		rs, err := d.n.c.report(ctx, base, b.String())
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			data, ok := r.prop(dataNS, dataEl)
			if !ok {
				continue
			}
			out = append(out, Object{ObjectRef: ObjectRef{Name: path.Base(r.Path), ETag: strings.Trim(r.text(nsDAV, "getetag"), `"`)},
				Data: []byte(data.Text)})
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- notes --

// ncNote is a note as the Notes app's API (v1) gives it.
type ncNote struct {
	ID       int64  `json:"id"`
	ETag     string `json:"etag"`
	ReadOnly bool   `json:"readonly"`
	Modified int64  `json:"modified"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Content  string `json:"content"`
	Favorite bool   `json:"favorite"`
}

// ncNotes reads the Notes app's API.
type ncNotes struct{ n *nextcloud }

// ErrNoNotesApp is a Nextcloud without the Notes app.
var ErrNoNotesApp = errors.New("the Notes app is not installed on this Nextcloud")

func (n *nextcloud) getJSON(ctx context.Context, p string, v any) error {
	res, err := n.c.Do(ctx, importkit.Request{Method: http.MethodGet, Path: p, Header: map[string]string{"Accept": "application/json"}}, http.StatusOK)
	if err != nil {
		if importkit.IsStatus(err, http.StatusNotFound) {
			return ErrNoNotesApp
		}
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, maxListing)).Decode(v)
}

func (nn ncNotes) Notes(ctx context.Context) ([]Note, error) {
	var raw []ncNote
	if err := nn.n.getJSON(ctx, "/index.php/apps/notes/api/v1/notes", &raw); err != nil {
		return nil, err
	}
	out := make([]Note, len(raw))
	for i, r := range raw {
		out[i] = Note{ID: r.ID, ETag: r.ETag, Title: r.Title, Category: r.Category, Content: r.Content, Favorite: r.Favorite,
			Modified: time.Unix(r.Modified, 0).UTC(), ReadOnly: r.ReadOnly}
	}
	return out, nil
}

// notesPath is where the Notes app keeps the account's notes ("Notes").
func (n *nextcloud) notesPath(ctx context.Context) (string, error) {
	var s struct {
		NotesPath string `json:"notesPath"`
	}
	if err := n.getJSON(ctx, "/index.php/apps/notes/api/v1/settings", &s); err != nil {
		return "", err
	}
	return strings.Trim(s.NotesPath, "/"), nil
}

// maxAttachment bounds one file a note shows (as Notes' own importer).
const maxAttachment = 200 << 20

func (nn ncNotes) Attachment(ctx context.Context, note Note, rel string) ([]byte, error) {
	n := nn.n
	root, err := n.notesPath(ctx)
	if err != nil {
		return nil, err
	}
	p := path.Clean("/" + path.Join(root, note.Category, rel))
	if !strings.HasPrefix(p, "/"+root+"/") {
		return nil, fmt.Errorf("%s is outside the notes folder", rel)
	}
	res, err := n.c.Do(ctx, importkit.Request{Method: http.MethodGet, Path: n.home("") + escapePath(p)}, http.StatusOK)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAttachment+1))
	if err == nil && len(b) > maxAttachment {
		err = fmt.Errorf("%s is too large", rel)
	}
	return b, err
}

// ---------------------------------------------------------------- files --

const fileProps = `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="http://nextcloud.org/ns">
<d:prop><d:resourcetype/><d:getetag/><d:getcontentlength/><d:getlastmodified/><oc:size/><oc:fileid/><oc:favorite/>
<oc:owner-id/><nc:mount-type/><nc:is-encrypted/><oc:checksums/><nc:system-tags/></d:prop>
</d:propfind>`

// entry turns a listed file or folder into an Entry; path is relative to
// the files home.
func (n *nextcloud) entry(r davResponse) Entry {
	home := mustUnescape(n.home(""))
	e := Entry{Path: "/" + strings.Trim(strings.TrimPrefix(r.Path, home), "/"), IsDir: r.isA(nsDAV, "collection"),
		ETag: strings.Trim(r.text(nsDAV, "getetag"), `"`), FileID: r.text(nsOC, "fileid"), Favorite: r.text(nsOC, "favorite") == "1"}
	if e.IsDir {
		e.Size, _ = strconv.ParseInt(r.text(nsOC, "size"), 10, 64)
	} else {
		e.Size, _ = strconv.ParseInt(r.text(nsDAV, "getcontentlength"), 10, 64)
	}
	if t, err := http.ParseTime(r.text(nsDAV, "getlastmodified")); err == nil {
		e.MTime = t.UTC()
	}
	if tags, ok := r.prop(nsNC, "system-tags"); ok {
		for _, k := range tags.Kids {
			if t := strings.TrimSpace(k.Text); t != "" {
				e.Tags = append(e.Tags, t)
			}
		}
	}
	if cs, ok := r.prop(nsOC, "checksums"); ok {
		for _, k := range cs.Kids {
			e.Checksums = append(e.Checksums, strings.Fields(k.Text)...)
		}
	}
	switch {
	case r.text(nsNC, "is-encrypted") == "1":
		e.Left = "end-to-end encrypted"
	case r.text(nsNC, "mount-type") == "shared":
		e.Left = "shared with the account"
	case r.text(nsNC, "mount-type") == "group":
		e.Left = "a team folder"
	case r.text(nsNC, "mount-type") == "external", r.text(nsNC, "mount-type") == "external-session":
		e.Left = "external storage"
	case r.text(nsNC, "mount-type") == "federated" || r.text(nsNC, "mount-type") == "shared-federated":
		e.Left = "shared with the account from another server"
	case r.text(nsOC, "owner-id") != "" && r.text(nsOC, "owner-id") != n.user:
		e.Left = "shared with the account by " + r.text(nsOC, "owner-id")
	}
	return e
}

// ErrNotFound is a path the source does not have.
var ErrNotFound = errors.New("not found")

func (n *nextcloud) List(ctx context.Context, dir string) ([]Entry, error) {
	dir = cleanPath(dir)
	rs, err := n.c.propfind(ctx, n.home("")+escapePath(strings.TrimSuffix(dir, "/")+"/"), 1, fileProps)
	if importkit.IsStatus(err, http.StatusNotFound) {
		return nil, fmt.Errorf("%s: %w", dir, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(rs))
	for _, r := range rs {
		e := n.entry(r)
		if e.Path == dir {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// cleanPath is "/"-rooted, without a trailing slash ("/" for the root).
func cleanPath(p string) string { return path.Clean("/" + p) }

func (n *nextcloud) Open(ctx context.Context, e Entry) (io.ReadCloser, error) {
	return n.c.Ranged(ctx, n.home("")+escapePath(e.Path), e.ETag, e.Size), nil
}

// Versions are read from the files_versions DAV tree; the current
// content (which Nextcloud 28 and later list too) is left out.
func (n *nextcloud) Versions(ctx context.Context, e Entry) ([]Version, error) {
	if e.FileID == "" {
		return nil, nil
	}
	p := "/remote.php/dav/versions/" + url.PathEscape(n.user) + "/versions/" + url.PathEscape(e.FileID) + "/"
	rs, err := n.c.propfind(ctx, p, 1, `<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:getcontentlength/><d:getlastmodified/><d:resourcetype/></d:prop></d:propfind>`)
	if importkit.IsStatus(err, http.StatusNotFound) {
		return nil, nil // versions are off
	}
	if err != nil {
		return nil, err
	}
	var out []Version
	for _, r := range rs {
		if r.isA(nsDAV, "collection") || strings.HasSuffix(r.Path, "/") {
			continue
		}
		v := Version{ID: path.Base(r.Path)}
		v.Size, _ = strconv.ParseInt(r.text(nsDAV, "getcontentlength"), 10, 64)
		if t, err := http.ParseTime(r.text(nsDAV, "getlastmodified")); err == nil {
			v.MTime = t.UTC()
		} else if ts, err := strconv.ParseInt(v.ID, 10, 64); err == nil {
			v.MTime = time.Unix(ts, 0).UTC()
		}
		if v.MTime.Equal(e.MTime) && v.Size == e.Size {
			continue // the current content
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MTime.Before(out[j].MTime) })
	return out, nil
}

func (n *nextcloud) OpenVersion(ctx context.Context, e Entry, v Version) (io.ReadCloser, error) {
	p := "/remote.php/dav/versions/" + url.PathEscape(n.user) + "/versions/" + url.PathEscape(e.FileID) + "/" + url.PathEscape(v.ID)
	return n.c.Ranged(ctx, p, "", v.Size), nil
}
