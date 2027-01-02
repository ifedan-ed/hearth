package caldav

// Reading and writing: GET, PUT, DELETE, MKCALENDAR and MKCOL, PROPPATCH,
// MOVE, and POST (sharing, publishing, the scheduling outbox).

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/emersion/go-ical"

	"hearth/internal/fault"
	"hearth/internal/pim"
)

func (h *Handler) get(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	switch r.kind {
	case kCalObject, kBookObject, kInboxItem:
		t, err := h.target(req, r)
		if err != nil {
			return err
		}
		var data, tag, ctype string
		if t.inbox != nil {
			data, tag, ctype = t.inbox.Data, t.inbox.ETag, "text/calendar; charset=utf-8"
		} else {
			data, tag = t.o.Data, t.o.ETag
			ctype = "text/calendar; charset=utf-8"
			if r.kind == kBookObject {
				ctype = "text/vcard; charset=utf-8"
			}
			req.w.Header().Set("Last-Modified", t.o.Modified.UTC().Format(http.TimeFormat))
		}
		req.w.Header().Set("ETag", etag(tag))
		if m := req.r.Header.Get("If-None-Match"); m != "" && (m == "*" || strings.Contains(m, etag(tag))) {
			req.w.WriteHeader(http.StatusNotModified)
			return nil
		}
		req.w.Header().Set("Content-Type", ctype)
		req.w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		req.w.WriteHeader(http.StatusOK)
		if req.r.Method != http.MethodHead {
			_, _ = io.WriteString(req.w, data)
		}
		return nil
	case kCal, kBook:
		return h.export(req, r)
	}
	req.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	req.w.WriteHeader(http.StatusOK)
	if req.r.Method != http.MethodHead {
		_, _ = io.WriteString(req.w, "This is the CalDAV and CardDAV server of Hearth. Point a calendar or contacts app here.\n")
	}
	return nil
}

// export answers GET on a calendar (one .ics of everything) or an address
// book (one .vcf), for ?export.
func (h *Handler) export(req *request, r res) error {
	objs, err := h.pim.Objects(req.ctx, req.u, r.coll)
	if err != nil {
		return err
	}
	var b strings.Builder
	name := r.coll.Name
	if r.kind == kBook {
		for _, o := range objs {
			b.WriteString(o.Data)
			if !strings.HasSuffix(o.Data, "\n") {
				b.WriteString("\r\n")
			}
		}
		req.w.Header().Set("Content-Type", "text/vcard; charset=utf-8")
		req.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".vcf"}))
	} else {
		cal := &ical.Component{Name: ical.CompCalendar, Props: ical.Props{}}
		v := ical.NewProp(ical.PropVersion)
		v.Value = "2.0"
		p := ical.NewProp(ical.PropProductID)
		p.Value = "-//Hearth//CalDAV//EN"
		cal.Props.Set(v)
		cal.Props.Set(p)
		x := ical.NewProp("X-WR-CALNAME")
		x.Value = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`).Replace(name)
		cal.Props.Set(x)
		zones := map[string]bool{}
		for _, o := range pim.ShownAll(r.coll, objs) {
			c, err := pim.ParseICS([]byte(o.Data))
			if err != nil {
				continue
			}
			for _, ch := range c.Children {
				if ch.Name == ical.CompTimezone {
					id := ""
					if t := ch.Props.Get(ical.PropTimezoneID); t != nil {
						id = t.Value
					}
					if zones[id] {
						continue
					}
					zones[id] = true
				}
				cal.Children = append(cal.Children, ch)
			}
		}
		b.WriteString(encode(cal))
		req.w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		req.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".ics"}))
	}
	req.w.WriteHeader(http.StatusOK)
	if req.r.Method != http.MethodHead {
		_, _ = io.WriteString(req.w, b.String())
	}
	return nil
}

// writeErr maps a store refusal to the RFC's precondition for a write to
// an object at href in collection c.
func (h *Handler) writeErr(req *request, c pim.Collection, href string, err error) error {
	cal := c.Kind != pim.KindAddressBook
	if inv, ok := pim.AsInvalid(err); ok {
		switch {
		case !cal:
			return pre(403, "<card:valid-address-data/>")
		case strings.Contains(inv.Reason, "does not hold"):
			return pre(403, "<cal:supported-calendar-component/>")
		case strings.Contains(inv.Reason, "UID") || strings.Contains(inv.Reason, "METHOD") || strings.Contains(inv.Reason, "one kind"):
			return pre(403, "<cal:valid-calendar-object-resource/>")
		}
		return pre(403, "<cal:valid-calendar-data/>")
	}
	if f, ok := fault.As(err); ok && f.Code == "attendee_change" {
		// The scheduler refused an attendee changing more than their own
		// answer (RFC 6638 3.2.2.1).
		return pre(403, "<cal:allowed-attendee-scheduling-object-change/>")
	}
	switch {
	case errors.Is(err, pim.ErrUIDConflict):
		return pre(403, h.uidConflict(req, c))
	case errors.Is(err, pim.ErrTooLarge):
		if cal {
			return pre(403, "<cal:max-resource-size/>")
		}
		return pre(403, "<card:max-resource-size/>")
	case errors.Is(err, pim.ErrForbidden):
		return needPrivileges(href, "write-content")
	case errors.Is(err, pim.ErrPrecondition):
		return err
	}
	return err
}

// uidConflict names the resource that already holds the UID being put.
func (h *Handler) uidConflict(req *request, c pim.Collection) string {
	el := "<cal:no-uid-conflict>"
	end := "</cal:no-uid-conflict>"
	if c.Kind == pim.KindAddressBook {
		el, end = "<card:no-uid-conflict>", "</card:no-uid-conflict>"
	}
	if req.uid != "" {
		if o, err := h.pim.ObjectByUID(req.ctx, req.u, c, req.uid); err == nil {
			return el + hrefEl(collHref(req.u, c)+esc1(o.URI)) + end
		}
	}
	return el + end
}

func (h *Handler) put(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	if r.kind != kCalObject && r.kind != kBookObject {
		return errNotAllowed
	}
	ct, _, _ := mime.ParseMediaType(req.r.Header.Get("Content-Type"))
	if ct != "" {
		want := "text/calendar"
		if r.kind == kBookObject {
			want = "text/vcard"
		}
		if ct != want && !(r.kind == kBookObject && ct == "text/x-vcard") && ct != "application/octet-stream" && ct != "text/plain" {
			if r.kind == kBookObject {
				return pre(403, "<card:supported-address-data/>")
			}
			return pre(403, "<cal:supported-calendar-data/>")
		}
	}
	data, err := io.ReadAll(io.LimitReader(req.r.Body, pim.MaxObjectSize+1))
	if err != nil {
		return err
	}
	put := pim.Put{Origin: origin(req.r), IfMatch: strings.TrimSpace(req.r.Header.Get("If-Match"))}
	switch inm := strings.TrimSpace(req.r.Header.Get("If-None-Match")); {
	case inm == "*":
		put.IfNoneMatch = true
	case inm != "":
		// A specific etag: fail if it is the current one.
		if cur, err := h.pim.Object(req.ctx, req.u, r.coll, r.obj); err == nil && strings.Contains(inm, etag(cur.ETag)) {
			return pim.ErrPrecondition
		}
	}
	// Schedule-Reply: F (RFC 6638 8.1) goes to the store's scheduler.
	put.NoScheduleReply = strings.EqualFold(strings.TrimSpace(req.r.Header.Get("Schedule-Reply")), "F")
	put.MailProgram = mailSignin(req)
	req.uid = quickUID(data)
	if h.keptFrom(req, r) {
		return needPrivileges(r.href, "write-content")
	}
	o, created, err := h.pim.PutObject(req.ctx, req.u, r.coll, r.obj, data, put)
	if err != nil {
		return h.writeErr(req, r.coll, r.href, err)
	}
	// The ETag only when the stored text is what was sent (RFC 4791
	// 5.3.4): a changed one makes the client fetch it again.
	if o.Data == string(data) {
		req.w.Header().Set("ETag", etag(o.ETag))
	}
	if created {
		req.w.WriteHeader(http.StatusCreated)
	} else {
		req.w.WriteHeader(http.StatusNoContent)
	}
	return nil
}

// ImportHeader marks a write that brings in a record of the past (a copy
// from another server, a backup restored by a client): "X-Hearth-Import:
// true" on a PUT or DELETE of a calendar item or card. The text is stored
// exactly as sent and nothing is scheduled: no invitation, update, answer
// or cancellation, as for a .ics import (pim.OriginImport); reminders
// still follow, from now on only. It changes nothing the account could
// not do with SCHEDULE-AGENT=CLIENT in the text itself, without
// rewriting the text. docs/protocols.md, "Calendars and contacts in apps (CalDAV, CardDAV)".
const ImportHeader = "X-Hearth-Import"

// origin is the pim origin of a write: an import when the request says
// so (ImportHeader), else the DAV client's own.
func origin(r *http.Request) string {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get(ImportHeader)), "true") {
		return pim.OriginImport
	}
	return "dav"
}

// quickUID finds the UID line of a text without parsing it (for the
// no-uid-conflict answer only).
func quickUID(data []byte) string {
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.HasPrefix(strings.ToUpper(l), "UID:") {
			return strings.TrimSpace(l[4:])
		}
	}
	return ""
}

// keptFrom says whether r is a private event of someone else's, shown as
// busy only: written back or deleted from there, its owner would lose what
// the other person never saw.
func (h *Handler) keptFrom(req *request, r res) bool {
	if r.coll.Owned || r.kind != kCalObject {
		return false
	}
	cur, err := h.pim.Object(req.ctx, req.u, r.coll, r.obj)
	return err == nil && pim.Hidden(r.coll, cur)
}

func (h *Handler) delete(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	switch r.kind {
	case kCalObject, kBookObject:
		if h.keptFrom(req, r) {
			return needPrivileges(r.href, "unbind")
		}
		err := h.pim.DeleteObject(req.ctx, req.u, r.coll, r.obj, pim.Put{Origin: origin(req.r), IfMatch: strings.TrimSpace(req.r.Header.Get("If-Match")),
			NoScheduleReply: strings.EqualFold(strings.TrimSpace(req.r.Header.Get("Schedule-Reply")), "F"), MailProgram: mailSignin(req)})
		if errors.Is(err, pim.ErrNotFound) {
			return errNotHere
		}
		if errors.Is(err, pim.ErrForbidden) {
			return needPrivileges(r.href, "unbind")
		}
		if err != nil {
			return err
		}
	case kInboxItem:
		if err := h.pim.RemoveInboxItem(req.ctx, req.u, r.obj); err != nil {
			if errors.Is(err, pim.ErrNotFound) {
				return errNotHere
			}
			return err
		}
	case kCal, kBook:
		if err := h.pim.DeleteCollection(req.ctx, req.u, r.coll.ID); err != nil {
			return err
		}
	default:
		return errForbidden
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

// collectionProps reads the properties MKCALENDAR, MKCOL and PROPPATCH
// may set on a collection into a change; unknown ones are returned.
func applyProp(n *pim.NewCollection, p *node, remove bool) bool {
	val := strings.TrimSpace(p.text)
	if remove {
		val = ""
	}
	switch p.name {
	case pDisplayName:
		if val != "" {
			n.Name = val
		}
	case pCalDescription, pBookDescription:
		n.Description = p.text
		if remove {
			n.Description = ""
		}
	case pColor:
		n.Color = normalColor(val)
	case pOrder:
		o, _ := strconv.Atoi(val)
		n.Order = int32(o)
	case pCalTimezone:
		n.TimeZone = tzidOf(p.text)
	case pCalTimezoneID:
		n.TimeZone = val
	case pSupportedComps:
		var comps []string
		for _, c := range p.all(nsCal, "comp") {
			comps = append(comps, strings.ToUpper(c.attr("name")))
		}
		n.Components = comps
	case pResourceType, pTransp:
		// Set by the method itself; schedule-calendar-transp is always opaque.
	default:
		return false
	}
	return true
}

// normalColor turns Apple's #RRGGBBAA and plain names into #rrggbb.
func normalColor(c string) string {
	c = strings.TrimSpace(c)
	if len(c) == 9 && strings.HasPrefix(c, "#") {
		return c[:7]
	}
	if len(c) == 7 && strings.HasPrefix(c, "#") {
		return c
	}
	return ""
}

// tzidOf reads the TZID of a calendar-timezone value (a VCALENDAR with
// one VTIMEZONE).
func tzidOf(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(strings.ToUpper(l), "TZID:") {
			id := strings.TrimSpace(l[5:])
			if z := pim.LoadZone(id); z != nil {
				return z.String()
			}
			return ""
		}
	}
	return ""
}

// mkcol makes a calendar (MKCALENDAR, or extended MKCOL with the calendar
// resourcetype) or an address book (extended MKCOL), in one's own home.
func (h *Handler) mkcol(req *request, calendar bool) error {
	parts, ok := segments(req.r.URL.Path)
	if !ok {
		return errNotHere
	}
	var homeKind kind
	var seg string
	switch {
	case len(parts) == 3 && parts[0] == "calendars" && strings.EqualFold(parts[1], req.u.Username):
		homeKind, seg = kCalHome, parts[2]
	case len(parts) == 4 && parts[0] == "addressbooks" && parts[1] == "users" && strings.EqualFold(parts[2], req.u.Username):
		homeKind, seg = kBookHome, parts[3]
	default:
		if calendar {
			return errForbidden
		}
		return errNotAllowed
	}
	if _, err := h.resolve(req, req.r.URL.Path); err == nil || seg == "inbox" || seg == "outbox" {
		if calendar {
			return pre(403, "<d:resource-must-be-null/>")
		}
		return errNotAllowed
	}
	body, err := parse(req.r.Body)
	if err != nil {
		return err
	}
	n := pim.NewCollection{URI: seg, Name: seg}
	isCal, isBook := calendar, false
	if body != nil {
		for _, set := range body.all(nsDAV, "set") {
			for _, p := range set.child(nsDAV, "prop").childrenOr() {
				if p.name == pResourceType {
					isCal = isCal || p.child(nsCal, "calendar") != nil
					isBook = p.child(nsCard, "addressbook") != nil
				}
				applyProp(&n, p, false)
			}
		}
	}
	switch {
	case isCal && homeKind == kCalHome:
		n.Kind = pim.KindCalendar
	case isBook && homeKind == kBookHome:
		n.Kind = pim.KindAddressBook
	default:
		// A plain collection, or the wrong kind for this home.
		return pre(403, "<d:valid-resourcetype/>")
	}
	if _, err := h.pim.CreateCollection(req.ctx, req.u, n); err != nil {
		if errors.Is(err, pim.ErrExists) {
			return errNotAllowed
		}
		return err
	}
	req.w.Header().Set("Cache-Control", "no-cache")
	req.w.WriteHeader(http.StatusCreated)
	return nil
}

// proppatch changes a calendar's or address book's name, description,
// colour, order and time zone (the owner for everyone; a sharee for
// themselves). Other properties are refused one by one (403), the known
// ones still applied: clients set both together and expect theirs kept.
func (h *Handler) proppatch(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	body, err := parse(req.r.Body)
	if err != nil {
		return err
	}
	if body == nil || body.name != (name{nsDAV, "propertyupdate"}) {
		return errBadXML
	}
	// Each is answered by its name, whether it was changed or not.
	var named []name
	for _, op := range body.children {
		for _, p := range op.child(nsDAV, "prop").childrenOr() {
			named = append(named, p.name)
		}
	}
	if err := boundProps(named); err != nil {
		return err
	}
	var ok, refused []string
	if r.kind != kCal && r.kind != kBook {
		for _, op := range body.children {
			for _, p := range op.child(nsDAV, "prop").childrenOr() {
				refused = append(refused, p.name.empty())
			}
		}
		ms := newMultistatus()
		ms.add(response{href: r.href, stats: []propstat{{403, refused}}})
		return writeMulti(req.w, ms)
	}
	c := r.coll
	n := pim.NewCollection{Name: c.Name, Description: c.Description, Color: c.Color, Order: c.Order, TimeZone: c.TimeZone,
		Components: c.Components, SourceURL: c.SourceURL, Refresh: c.Refresh}
	for _, op := range body.children {
		remove := op.name == name{nsDAV, "remove"}
		for _, p := range op.child(nsDAV, "prop").childrenOr() {
			if p.name == pSupportedComps || p.name == pResourceType {
				refused = append(refused, p.name.empty())
				continue
			}
			if applyProp(&n, p, remove) {
				ok = append(ok, p.name.empty())
			} else {
				refused = append(refused, p.name.empty())
			}
		}
	}
	if len(ok) > 0 {
		if _, err := h.pim.UpdateCollection(req.ctx, req.u, c.ID, n, c.Hidden); err != nil {
			return err
		}
	}
	ms := newMultistatus()
	ms.add(response{href: r.href, stats: []propstat{{200, ok}, {403, refused}}})
	return writeMulti(req.w, ms)
}

func (n *node) childrenOr() []*node {
	if n == nil {
		return nil
	}
	return n.children
}

// move moves an object to another calendar or address book of one's own
// (or renames it within one).
func (h *Handler) move(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	if r.kind != kCalObject && r.kind != kBookObject {
		return errForbidden
	}
	raw := req.r.Header.Get("Destination")
	u, err := url.Parse(raw)
	if raw == "" || err != nil {
		return errBadXML
	}
	if u.Host != "" && !strings.EqualFold(u.Host, req.r.Host) && !strings.EqualFold(u.Host, h.cfg.PublicURL.Host) {
		return errForbidden
	}
	d, err := h.resolve(req, u.Path)
	if err != nil || d.kind != r.kind {
		return errForbidden
	}
	overwrite := strings.TrimSpace(req.r.Header.Get("Overwrite"))
	if overwrite != "" && overwrite != "T" && overwrite != "F" {
		return errBadXML
	}
	_, exists, err := h.pim.MoveObjectWith(req.ctx, req.u, r.coll, r.obj, d.coll, d.obj, pim.Move{
		IfMatch: strings.TrimSpace(req.r.Header.Get("If-Match")), Overwrite: overwrite != "F",
	})
	if err != nil {
		if errors.Is(err, pim.ErrNotFound) {
			return errNotHere
		}
		if errors.Is(err, pim.ErrExists) && overwrite == "F" {
			return pim.ErrPrecondition
		}
		return h.writeErr(req, d.coll, d.href, err)
	}
	if exists {
		req.w.WriteHeader(http.StatusNoContent)
	} else {
		req.w.WriteHeader(http.StatusCreated)
	}
	return nil
}
