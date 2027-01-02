package caldav

// Properties: what PROPFIND and the reports say about each kind of
// resource. Every value is computed from the store; nothing is kept per
// property (unknown ones answer 404).

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/pim"
	"hearth/internal/users"
)

// Well-known property names.
var (
	pResourceType      = name{nsDAV, "resourcetype"}
	pDisplayName       = name{nsDAV, "displayname"}
	pGetETag           = name{nsDAV, "getetag"}
	pContentType       = name{nsDAV, "getcontenttype"}
	pContentLength     = name{nsDAV, "getcontentlength"}
	pLastModified      = name{nsDAV, "getlastmodified"}
	pSyncToken         = name{nsDAV, "sync-token"}
	pCUP               = name{nsDAV, "current-user-principal"}
	pPrivileges        = name{nsDAV, "current-user-privilege-set"}
	pOwner             = name{nsDAV, "owner"}
	pPrincipalURL      = name{nsDAV, "principal-URL"}
	pPrincipalColl     = name{nsDAV, "principal-collection-set"}
	pReportSet         = name{nsDAV, "supported-report-set"}
	pGroupMembership   = name{nsDAV, "group-membership"}
	pGroupMemberSet    = name{nsDAV, "group-member-set"}
	pAlternateURIs     = name{nsDAV, "alternate-URI-set"}
	pCalHome           = name{nsCal, "calendar-home-set"}
	pBookHome          = name{nsCard, "addressbook-home-set"}
	pCalData           = name{nsCal, "calendar-data"}
	pAddrData          = name{nsCard, "address-data"}
	pCalDescription    = name{nsCal, "calendar-description"}
	pBookDescription   = name{nsCard, "addressbook-description"}
	pCalTimezone       = name{nsCal, "calendar-timezone"}
	pCalTimezoneID     = name{nsCal, "calendar-timezone-id"}
	pSupportedComps    = name{nsCal, "supported-calendar-component-set"}
	pSupportedCalData  = name{nsCal, "supported-calendar-data"}
	pSupportedAddrData = name{nsCard, "supported-address-data"}
	pCalMaxSize        = name{nsCal, "max-resource-size"}
	pBookMaxSize       = name{nsCard, "max-resource-size"}
	pCollations        = name{nsCal, "supported-collation-set"}
	pInboxURL          = name{nsCal, "schedule-inbox-URL"}
	pOutboxURL         = name{nsCal, "schedule-outbox-URL"}
	pUserAddresses     = name{nsCal, "calendar-user-address-set"}
	pUserType          = name{nsCal, "calendar-user-type"}
	pDefaultCal        = name{nsCal, "schedule-default-calendar-URL"}
	pTransp            = name{nsCal, "schedule-calendar-transp"}
	pCTag              = name{nsCS, "getctag"}
	pEmails            = name{nsCS, "email-address-set"}
	pSource            = name{nsCS, "source"}
	pPublishURL        = name{nsCS, "publish-url"}
	pSharingModes      = name{nsCS, "allowed-sharing-modes"}
	pCSInvite          = name{nsCS, "invite"}
	pColor             = name{nsApple, "calendar-color"}
	pOrder             = name{nsApple, "calendar-order"}
	pRefreshRate       = name{nsApple, "refreshrate"}
	pOCInvite          = name{nsOC, "invite"}
	pOCOwner           = name{nsOC, "owner-principal"}
	pOCReadOnly        = name{nsOC, "read-only"}
	pNCOwnerName       = name{nsNC, "owner-displayname"}
	pQuotaUsed         = name{nsDAV, "quota-used-bytes"}
	pQuotaAvailable    = name{nsDAV, "quota-available-bytes"}
)

// allprop for each kind of resource: what an empty PROPFIND returns.
func allpropOf(r res) []name {
	switch r.kind {
	case kCalObject, kBookObject, kInboxItem:
		return []name{pResourceType, pGetETag, pContentType, pContentLength, pLastModified}
	case kCal:
		return []name{pResourceType, pDisplayName, pCTag, pSyncToken, pColor, pOrder, pSupportedComps, pOwner}
	case kBook:
		return []name{pResourceType, pDisplayName, pCTag, pSyncToken, pOwner}
	case kPrincipal:
		return []name{pResourceType, pDisplayName, pPrincipalURL, pCalHome, pBookHome, pUserAddresses}
	}
	// current-user-principal too: some HTTP stacks drop a PROPFIND's body
	// when they follow the well-known redirect, and then find no principal.
	return []name{pResourceType, pDisplayName, pCUP}
}

// target is one resource being described: the resolved address plus,
// for an object, the object itself.
type target struct {
	res
	o     *pim.Object
	inbox *pim.InboxItem
}

// propsOf writes a response for one target: found properties under 200,
// unknown under 404.
func (h *Handler) propsOf(req *request, t target, want []name) response {
	var ok, missing []string
	for _, n := range want {
		if v, found := h.value(req, t, n); found {
			ok = append(ok, v)
		} else {
			missing = append(missing, n.empty())
		}
	}
	return response{href: t.href, stats: []propstat{{200, ok}, {404, missing}}}
}

// syncTokenOf is a collection's sync token, in the sabre.io form clients
// already hold.
func syncTokenOf(n int64) string { return "http://sabre.io/ns/sync/" + strconv.FormatInt(n, 10) }

// parseSyncToken reads one back (any prefix; the number is what counts).
func parseSyncToken(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, true
	}
	i := strings.LastIndexByte(s, '/')
	n, err := strconv.ParseInt(s[i+1:], 10, 64)
	return n, err == nil && n >= 0
}

func etag(e string) string { return `"` + e + `"` }

// value is one property's whole element, or false when the resource has
// no such property.
func (h *Handler) value(req *request, t target, n name) (string, bool) {
	wrap := func(inner string) (string, bool) { return el(n, inner), true }
	switch n {
	case pCUP:
		return wrap(hrefEl(principalHref(req.u.Username)))
	case pPrincipalColl:
		return wrap(hrefEl(Base + "/principals/"))
	case pReportSet:
		return wrap(reportSet(t.kind))
	}
	switch t.kind {
	case kRoot, kPrincipals, kPrincipalUsers, kCalendars, kBooks, kBookUsers, kCalHome, kBookHome:
		switch n {
		case pResourceType:
			return wrap("<d:collection/>")
		case pDisplayName:
			return "", false
		case pOwner:
			if t.kind == kCalHome || t.kind == kBookHome {
				return wrap(hrefEl(principalHref(req.u.Username)))
			}
		case pPrivileges:
			if t.kind == kCalHome || t.kind == kBookHome {
				return wrap(privileges(true, true, true))
			}
			return wrap(privileges(true, false, false))
		case pSyncToken, pCTag:
			// A home's token changes when a collection in it does: the
			// highest of them, plus how many there are.
			if t.kind == kCalHome || t.kind == kBookHome {
				return wrap(esc(h.homeToken(req, t.kind)))
			}
		}
		return "", false
	case kPrincipal, kGroupPrincipal:
		return h.principalValue(req, t, n)
	case kInbox, kOutbox:
		switch n {
		case pResourceType:
			if t.kind == kInbox {
				return wrap("<d:collection/><cal:schedule-inbox/>")
			}
			return wrap("<d:collection/><cal:schedule-outbox/>")
		case pOwner:
			return wrap(hrefEl(principalHref(req.u.Username)))
		case pPrivileges:
			return wrap(`<d:privilege><d:read/></d:privilege><d:privilege><d:read-current-user-privilege-set/></d:privilege>` +
				`<d:privilege><d:unbind/></d:privilege><d:privilege><cal:schedule-send/></d:privilege><d:privilege><cal:schedule-deliver/></d:privilege>`)
		case pDefaultCal:
			if t.kind == kInbox {
				if href := h.defaultCalendar(req); href != "" {
					return wrap(hrefEl(href))
				}
			}
		case pSupportedComps:
			return wrap(`<cal:comp name="VEVENT"/><cal:comp name="VTODO"/>`)
		}
		return "", false
	case kCal, kBook:
		return h.collectionValue(req, t, n)
	case kCalObject, kBookObject, kInboxItem:
		return h.objectValue(req, t, n)
	}
	return "", false
}

func reportSet(k kind) string {
	var reps []string
	switch k {
	case kCal:
		reps = []string{"<cal:calendar-query/>", "<cal:calendar-multiget/>", "<cal:free-busy-query/>", "<d:sync-collection/>", "<d:expand-property/>"}
	case kBook:
		reps = []string{"<card:addressbook-query/>", "<card:addressbook-multiget/>", "<d:sync-collection/>", "<d:expand-property/>"}
	case kInbox:
		reps = []string{"<cal:calendar-multiget/>", "<cal:calendar-query/>", "<d:sync-collection/>"}
	default:
		reps = []string{"<d:expand-property/>", "<d:principal-property-search/>", "<d:principal-search-property-set/>"}
	}
	var b strings.Builder
	for _, r := range reps {
		b.WriteString("<d:supported-report><d:report>" + r + "</d:report></d:supported-report>")
	}
	return b.String()
}

// privileges is current-user-privilege-set for read, write-content and
// collection management (bind/unbind of members, properties).
func privileges(read, write, manage bool) string {
	var b strings.Builder
	p := func(x string) { b.WriteString("<d:privilege>" + x + "</d:privilege>") }
	if read {
		p("<d:read/>")
		p("<d:read-current-user-privilege-set/>")
		p("<cal:read-free-busy/>")
	}
	if write {
		p("<d:write/>")
		p("<d:write-content/>")
		p("<d:bind/>")
		p("<d:unbind/>")
	}
	if manage {
		p("<d:write-properties/>")
		p("<d:read-acl/>")
		p("<d:all/>")
	}
	return b.String()
}

// homeToken is a token for a whole home.
func (h *Handler) homeToken(req *request, k kind) string {
	cols, err := h.home(req, k)
	if err != nil {
		return syncTokenOf(0)
	}
	var max int64
	for _, c := range cols {
		max += c.SyncToken
	}
	return syncTokenOf(max*1000 + int64(len(cols)))
}

// home is the collections in a home.
func (h *Handler) home(req *request, k kind) ([]pim.Collection, error) {
	all, err := h.pim.Collections(req.ctx, req.u, "")
	if err != nil {
		return nil, err
	}
	var out []pim.Collection
	for _, c := range all {
		if (k == kBookHome) == (c.Kind == pim.KindAddressBook) && !h.off(req.ctx, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// defaultsFirst puts a calendar home's defaults at the head of its
// listing, and says how many it put there. A client that shows "the
// first" of each kind as the default one (Hearth Mail's ActiveSync bridge
// does: the first calendar with events is the phone's Calendar, the first
// with to-dos its Tasks) then agrees with Hearth: the list new tasks go
// to comes first when it holds tasks only (the Inbox does), then the
// calendar invitations land in; the rest keep their order. A task list
// that also holds events cannot lead (it would become the phone's
// calendar too), so there the first calendar with to-dos is the phone's
// Tasks. The order of a PROPFIND's responses means nothing else to
// clients: they sort by calendar-order or by name.
func (h *Handler) defaultsFirst(req *request, cols []pim.Collection) ([]pim.Collection, int, error) {
	var tasks, events int64
	if c, ok, err := h.pim.TaskListForNew(req.ctx, req.u); err != nil {
		return nil, 0, err
	} else if ok && !c.Has(pim.CompEvent) {
		tasks = c.ID
	}
	for _, c := range cols {
		if !c.Owned || c.Kind != pim.KindCalendar || !c.Has(pim.CompEvent) {
			continue
		}
		if c.URI == pim.DefaultCalendar {
			events = c.ID
			break
		}
		if events == 0 {
			events = c.ID
		}
	}
	rank := func(c pim.Collection) int {
		switch c.ID {
		case tasks:
			return 0
		case events:
			return 1
		}
		return 2
	}
	out := append([]pim.Collection(nil), cols...)
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	lead := 0
	for _, c := range out {
		if rank(c) < 2 {
			lead++
		}
	}
	return out, lead, nil
}

// defaultCalendar is where invitations land: the first own calendar that
// takes events ("personal" when it is there).
func (h *Handler) defaultCalendar(req *request) string {
	cols, err := h.pim.Collections(req.ctx, req.u, pim.KindCalendar)
	if err != nil {
		return ""
	}
	best := ""
	for _, c := range cols {
		if !c.Owned || !c.Has(pim.CompEvent) {
			continue
		}
		if c.URI == pim.DefaultCalendar {
			return collHref(req.u, c)
		}
		if best == "" {
			best = collHref(req.u, c)
		}
	}
	return best
}

func (h *Handler) principalValue(req *request, t target, n name) (string, bool) {
	wrap := func(inner string) (string, bool) { return el(n, inner), true }
	if t.kind == kGroupPrincipal {
		switch n {
		case pResourceType:
			return wrap("<d:collection/><d:principal/>")
		case pDisplayName:
			return wrap(esc(t.groupName))
		case pPrincipalURL:
			return wrap(hrefEl(t.href))
		case pUserType:
			return wrap("GROUP")
		case pGroupMemberSet:
			rows, err := h.q.ListGroupMembers(req.ctx, t.groupID)
			if err != nil {
				return "", false
			}
			var b strings.Builder
			for _, m := range rows {
				b.WriteString(hrefEl(principalHref(m.Username)))
			}
			return wrap(b.String())
		}
		return "", false
	}
	u := t.user
	own := u.ID == req.u.ID
	email := ""
	if u.Email != nil {
		email = *u.Email
	}
	// The directory's addresses are the members' alone: a guest gets their
	// own and nobody else's.
	if !own && req.row.Kind == users.KindGuest {
		switch n {
		case pAlternateURIs, pUserAddresses, pEmails:
			return "", false
		}
	}
	switch n {
	case pResourceType:
		return wrap("<d:collection/><d:principal/>")
	case pDisplayName:
		d := u.DisplayName
		if d == "" {
			d = u.Username
		}
		return wrap(esc(d))
	case pPrincipalURL:
		return wrap(hrefEl(t.href))
	case pAlternateURIs:
		if email == "" {
			return wrap("")
		}
		return wrap(hrefEl("mailto:" + email))
	case pUserType:
		return wrap("INDIVIDUAL")
	case pUserAddresses:
		s := hrefEl(t.href)
		if email != "" {
			s = hrefEl("mailto:"+email) + s
		}
		// The person's own Hearth Mail mailbox first: the events they
		// organize carry it (pim.User.OrganizerAddress), and clients take
		// the first address as the one they schedule as.
		if boxes, err := h.q.NativeMailboxOf(req.ctx, u.ID); err == nil && len(boxes) > 0 && !strings.EqualFold(boxes[0], email) {
			s = hrefEl("mailto:"+boxes[0]) + s
		}
		return wrap(s)
	case pEmails:
		if email == "" {
			return wrap("")
		}
		return wrap("<cs:email-address>" + esc(email) + "</cs:email-address>")
	case pGroupMembership:
		if !own {
			return wrap("")
		}
		gs, err := h.q.GroupsOfUser(req.ctx, u.ID)
		if err != nil {
			return "", false
		}
		var b strings.Builder
		for _, g := range gs {
			b.WriteString(hrefEl(groupHref(g.Name)))
		}
		return wrap(b.String())
	case pPrivileges:
		return wrap(privileges(true, false, false))
	case pOwner:
		return wrap(hrefEl(t.href))
	}
	// The homes and scheduling addresses: only of oneself.
	if !own {
		return "", false
	}
	switch n {
	case pCalHome:
		return wrap(hrefEl(calHomeHref(u.Username)))
	case pBookHome:
		return wrap(hrefEl(bookHomeHref(u.Username)))
	case pInboxURL:
		return wrap(hrefEl(calHomeHref(u.Username) + "inbox/"))
	case pOutboxURL:
		return wrap(hrefEl(calHomeHref(u.Username) + "outbox/"))
	case pDefaultCal:
		if href := h.defaultCalendar(req); href != "" {
			return wrap(hrefEl(href))
		}
	}
	return "", false
}

func (h *Handler) collectionValue(req *request, t target, n name) (string, bool) {
	wrap := func(inner string) (string, bool) { return el(n, inner), true }
	c := t.coll
	cal := c.Kind != pim.KindAddressBook
	switch n {
	case pResourceType:
		switch {
		case c.Kind == pim.KindSubscription && !c.Owned:
			// Without its address (pSource) an app cannot fetch the feed
			// itself: it reads the events here, as a shared calendar's.
			return wrap("<d:collection/><cal:calendar/><cs:shared/><cs:subscribed/>")
		case c.Kind == pim.KindSubscription:
			return wrap("<d:collection/><cs:subscribed/>")
		case cal && !c.Owned:
			return wrap("<d:collection/><cal:calendar/><cs:shared/>")
		case cal:
			return wrap("<d:collection/><cal:calendar/>")
		case !c.Owned:
			return wrap("<d:collection/><card:addressbook/><cs:shared/>")
		}
		return wrap("<d:collection/><card:addressbook/>")
	case pDisplayName:
		return wrap(esc(c.Name))
	case pCTag, pSyncToken:
		return wrap(syncTokenOf(c.SyncToken))
	case pOwner, pOCOwner:
		return wrap(hrefEl(principalHref(c.OwnerName)))
	case pNCOwnerName:
		return wrap(esc(c.OwnerName))
	case pOCReadOnly:
		if c.Writable {
			return wrap("false")
		}
		return wrap("true")
	case pPrivileges:
		return wrap(privileges(true, c.Writable, c.Owned || c.Kind == pim.KindSubscription))
	case pSharingModes:
		if !cal || !c.Owned || c.Kind == pim.KindSubscription {
			return "", false
		}
		return wrap("<cs:can-be-shared/><cs:can-be-published/>")
	case pOCInvite, pCSInvite:
		return h.inviteValue(req, t, n)
	}
	if cal {
		switch n {
		case pCalDescription:
			return wrap(esc(c.Description))
		case pColor:
			if c.Color == "" {
				return "", false
			}
			return wrap(esc(c.Color))
		case pOrder:
			return wrap(strconv.Itoa(int(c.Order)))
		case pCalTimezone:
			if c.TimeZone == "" {
				return "", false
			}
			return wrap(esc(vtimezone(c.TimeZone)))
		case pCalTimezoneID:
			if c.TimeZone == "" {
				return "", false
			}
			return wrap(esc(c.TimeZone))
		case pSupportedComps:
			var b strings.Builder
			for _, x := range c.Components {
				b.WriteString(`<cal:comp name="` + x + `"/>`)
			}
			return wrap(b.String())
		case pSupportedCalData:
			return wrap(`<cal:calendar-data content-type="text/calendar" version="2.0"/>`)
		case pCalMaxSize:
			return wrap(strconv.Itoa(pim.MaxObjectSize))
		case pCollations:
			return wrap("<cal:supported-collation>i;ascii-casemap</cal:supported-collation><cal:supported-collation>i;octet</cal:supported-collation><cal:supported-collation>i;unicode-casemap</cal:supported-collation>")
		case pTransp:
			return wrap("<cal:opaque/>")
		case pSource:
			if c.Kind != pim.KindSubscription || !c.Owned {
				return "", false
			}
			return wrap(hrefEl(c.SourceURL))
		case pRefreshRate:
			if c.Kind != pim.KindSubscription || c.Refresh == 0 {
				return "", false
			}
			return wrap(fmt.Sprintf("PT%dS", c.Refresh))
		case pPublishURL:
			if !c.Published || !c.Owned {
				return "", false
			}
			return wrap(hrefEl(h.cfg.Origin() + "/p/calendar/" + c.PublishTok + ".ics"))
		}
		return "", false
	}
	switch n {
	case pBookDescription:
		return wrap(esc(c.Description))
	case pSupportedAddrData:
		return wrap(`<card:address-data-type content-type="text/vcard" version="3.0"/><card:address-data-type content-type="text/vcard" version="4.0"/>`)
	case pBookMaxSize:
		return wrap(strconv.Itoa(pim.MaxObjectSize))
	}
	return "", false
}

func (h *Handler) objectValue(req *request, t target, n name) (string, bool) {
	wrap := func(inner string) (string, bool) { return el(n, inner), true }
	var tag, data string
	var size int
	var mod time.Time
	ctype := "text/calendar; charset=utf-8"
	switch {
	case t.inbox != nil:
		tag, data, size, mod = t.inbox.ETag, t.inbox.Data, len(t.inbox.Data), t.inbox.Created
	case t.o != nil:
		tag, data, size, mod = t.o.ETag, t.o.Data, int(t.o.Size), t.o.Modified
		if t.kind == kBookObject {
			ctype = "text/vcard; charset=utf-8"
		} else {
			ctype += "; component=" + strings.ToLower(t.o.Component)
		}
	default:
		return "", false
	}
	switch n {
	case pResourceType:
		return wrap("")
	case pGetETag:
		return wrap(esc(etag(tag)))
	case pContentType:
		return wrap(ctype)
	case pContentLength:
		return wrap(strconv.Itoa(size))
	case pLastModified:
		return wrap(mod.UTC().Format(http.TimeFormat))
	case pCalData:
		if t.kind == kBookObject {
			return "", false
		}
		return wrap(esc(data))
	case pAddrData:
		if t.kind != kBookObject {
			return "", false
		}
		return wrap(esc(data))
	case pOwner:
		return wrap(hrefEl(principalHref(t.coll.OwnerName)))
	case pPrivileges:
		return wrap(privileges(true, t.coll.Writable, false))
	}
	return "", false
}

// inviteValue lists who a collection is shared with, in the
// oc:invite or CalendarServer's (cs:invite) form. Owners only.
func (h *Handler) inviteValue(req *request, t target, n name) (string, bool) {
	if !t.coll.Owned {
		return el(n, ""), true
	}
	shares, err := h.pim.Shares(req.ctx, req.u, t.coll.ID)
	if err != nil {
		return "", false
	}
	var b strings.Builder
	for _, s := range shares {
		href := principalHref(s.WithName)
		switch s.Type {
		case "group":
			href = groupHref(s.WithName)
		case "team":
			href = Base + "/principals/circles/" + strconv.FormatInt(s.WithID, 10) + "/"
		}
		common := s.Display
		if common == "" {
			common = s.WithName
		}
		if n == pOCInvite {
			access := "<oc:read/>"
			if s.Writable {
				access = "<oc:read-write/>"
			}
			b.WriteString("<oc:user>" + hrefEl("principal:"+strings.TrimPrefix(strings.TrimSuffix(href, "/"), Base+"/")) +
				"<oc:common-name>" + esc(common) + "</oc:common-name><oc:invite-accepted/><oc:access>" + access + "</oc:access></oc:user>")
		} else {
			access := "<cs:read/>"
			if s.Writable {
				access = "<cs:read-write/>"
			}
			b.WriteString("<cs:user>" + hrefEl(href) + "<cs:common-name>" + esc(common) + "</cs:common-name><cs:invite-accepted/><cs:access>" +
				access + "</cs:access></cs:user>")
		}
	}
	return el(n, b.String()), true
}

// vtimezone writes a VTIMEZONE for an IANA zone: the zone's offsets this
// year, as STANDARD and DAYLIGHT with their yearly rules when it has
// summer time. Clients use calendar-timezone only for floating times.
func vtimezone(tz string) string {
	loc := pim.LoadZone(tz)
	if loc == nil {
		return ""
	}
	off := func(t time.Time) string {
		_, o := t.Zone()
		sign := "+"
		if o < 0 {
			sign, o = "-", -o
		}
		return fmt.Sprintf("%s%02d%02d", sign, o/3600, o%3600/60)
	}
	year := time.Now().Year()
	jan := time.Date(year, 1, 1, 0, 0, 0, 0, loc)
	jul := time.Date(year, 7, 1, 0, 0, 0, 0, loc)
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Hearth//EN\r\nBEGIN:VTIMEZONE\r\nTZID:" + tz + "\r\nX-LIC-LOCATION:" + tz + "\r\n")
	if off(jan) == off(jul) {
		b.WriteString("BEGIN:STANDARD\r\nDTSTART:19700101T000000\r\nTZOFFSETFROM:" + off(jan) + "\r\nTZOFFSETTO:" + off(jan) + "\r\nEND:STANDARD\r\n")
	} else {
		// Find the two changes of the year (to the hour).
		var changes []time.Time
		prev := jan
		for t := jan.Add(time.Hour); t.Year() == year; t = t.Add(time.Hour) {
			if off(t) != off(prev) {
				changes = append(changes, t)
			}
			prev = t
		}
		for _, ch := range changes {
			before := ch.Add(-time.Hour)
			_, o1 := before.Zone()
			_, o2 := ch.Zone()
			kind := "STANDARD"
			if o2 > o1 {
				kind = "DAYLIGHT"
			}
			local := ch.In(time.FixedZone("", o1)) // the clock just before the change
			week := (local.Day()-1)/7 + 1
			if local.AddDate(0, 0, 7).Month() != local.Month() {
				week = -1
			}
			day := strings.ToUpper(local.Weekday().String()[:2])
			b.WriteString("BEGIN:" + kind + "\r\nDTSTART:1970" + local.Format("0102T150405") + "\r\nTZOFFSETFROM:" + off(before) +
				"\r\nTZOFFSETTO:" + off(ch) + fmt.Sprintf("\r\nRRULE:FREQ=YEARLY;BYMONTH=%d;BYDAY=%d%s\r\n", int(local.Month()), week, day) +
				"END:" + kind + "\r\n")
		}
	}
	b.WriteString("END:VTIMEZONE\r\nEND:VCALENDAR\r\n")
	return b.String()
}
