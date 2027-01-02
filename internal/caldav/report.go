package caldav

// REPORTs: calendar and address book queries and multigets, free/busy,
// sync-collection, and the principal reports clients use to find people.

import (
	"bytes"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/pim"
)

func (h *Handler) report(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	body, err := parse(req.r.Body)
	if err != nil {
		return err
	}
	if body == nil {
		return errBadXML
	}
	switch body.name {
	case name{nsCal, "calendar-multiget"}, name{nsCard, "addressbook-multiget"}:
		return h.multiget(req, r, body)
	case name{nsCal, "calendar-query"}:
		return h.calendarQuery(req, r, body)
	case name{nsCard, "addressbook-query"}:
		return h.addressbookQuery(req, r, body)
	case name{nsCal, "free-busy-query"}:
		return h.freeBusyQuery(req, r, body)
	case name{nsDAV, "sync-collection"}:
		return h.syncCollection(req, r, body)
	case name{nsDAV, "expand-property"}:
		return h.expandProperty(req, r, body)
	case name{nsDAV, "principal-property-search"}:
		return h.principalSearch(req, body)
	case name{nsCS, "calendarserver-principal-search"}:
		return h.csPrincipalSearch(req, body)
	case name{nsDAV, "principal-search-property-set"}:
		return h.principalSearchSet(req)
	}
	return pre(403, "<d:supported-report/>")
}

// hrefPath reads an href as a path on this server.
func (h *Handler) hrefPath(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, h.cfg.PublicURL.Host) {
		return "", false
	}
	return u.Path, true
}

// multiget answers calendar-multiget and addressbook-multiget: the
// resources named, each with the properties asked for (404 for missing).
func (h *Handler) multiget(req *request, r res, body *node) error {
	if r.kind != kCal && r.kind != kBook && r.kind != kInbox {
		return pre(403, "<d:supported-report/>")
	}
	pr, err := readProps(body)
	if err != nil {
		return err
	}
	ms := newMultistatus()
	var uris []string
	hrefs := map[string]string{}
	for _, hn := range body.all(nsDAV, "href") {
		p, ok := h.hrefPath(hn.text)
		raw := strings.TrimSpace(hn.text)
		if !ok {
			ms.add(response{href: raw, status: 404})
			continue
		}
		dir, seg := p[:strings.LastIndexByte(p, '/')+1], p[strings.LastIndexByte(p, '/')+1:]
		if !strings.EqualFold(strings.TrimSuffix(dir, "/"), strings.TrimSuffix(r.href, "/")) && !strings.EqualFold(dir, unescapePath(r.href)) {
			ms.add(response{href: raw, status: 404})
			continue
		}
		if _, again := hrefs[seg]; again {
			continue // named twice, answered once
		}
		uris = append(uris, seg)
		hrefs[seg] = raw
	}
	if r.kind == kInbox {
		for _, u := range uris {
			it, err := h.pim.InboxItemAt(req.ctx, req.u, u)
			if err != nil {
				ms.add(response{href: hrefs[u], status: 404})
				continue
			}
			t := target{res: res{kind: kInboxItem, href: hrefs[u], obj: u}, inbox: &it}
			ms.add(h.describe(req, t, pr))
		}
		return writeMulti(req.w, ms)
	}
	objs, err := h.pim.ObjectsAt(req.ctx, req.u, r.coll, uris)
	if err != nil {
		return err
	}
	pim.ShownAll(r.coll, objs)
	found := map[string]*pim.Object{}
	for i := range objs {
		found[objs[i].URI] = &objs[i]
	}
	k := kCalObject
	if r.kind == kBook {
		k = kBookObject
	}
	for _, u := range uris {
		o, ok := found[u]
		if !ok {
			ms.add(response{href: hrefs[u], status: 404})
			continue
		}
		t := target{res: res{kind: k, href: r.href + esc1(u), coll: r.coll, seg: r.seg, obj: u}, o: o}
		ms.add(h.describe(req, t, pr))
	}
	return writeMulti(req.w, ms)
}

func unescapePath(p string) string {
	v, err := url.PathUnescape(p)
	if err != nil {
		return p
	}
	return v
}

// calendarQuery answers calendar-query on a calendar (or one object).
func (h *Handler) calendarQuery(req *request, r res, body *node) error {
	if r.kind != kCal && r.kind != kCalObject {
		return pre(403, "<d:supported-report/>")
	}
	q, err := readCalFilter(body.child(nsCal, "filter"), r.coll.Zone(req.u.Zone))
	if err != nil {
		return err
	}
	pr, err := readProps(body)
	if err != nil {
		return err
	}
	var cands []pim.Object
	switch {
	case r.kind == kCalObject:
		o, err := h.pim.Object(req.ctx, req.u, r.coll, r.obj)
		if err != nil {
			return errNotHere
		}
		cands = []pim.Object{o}
	default:
		if comp, from, to, ok := q.topRange(); ok {
			found, err := h.pim.InRange(req.ctx, req.u, r.coll, comp, from, to)
			if err != nil {
				return err
			}
			for _, f := range found {
				cands = append(cands, f.Object)
			}
		} else {
			cands, err = h.pim.Objects(req.ctx, req.u, r.coll)
			if err != nil {
				return err
			}
		}
	}
	// Before the filter: a search must not find what is not shown.
	pim.ShownAll(r.coll, cands)
	ms := newMultistatus()
	base := r.href
	if r.kind == kCalObject {
		base = strings.TrimSuffix(r.href, esc1(r.obj))
	}
	for i := range cands {
		o := cands[i]
		if err := req.ctx.Err(); err != nil {
			return err // nobody waits for the answer any more
		}
		if !q.match(o.Data) {
			continue
		}
		t := target{res: res{kind: kCalObject, href: base + esc1(o.URI), coll: r.coll, seg: r.seg, obj: o.URI}, o: &o}
		ms.add(h.describe(req, t, pr))
	}
	return writeMulti(req.w, ms)
}

// addressbookQuery answers addressbook-query, with its result limit.
func (h *Handler) addressbookQuery(req *request, r res, body *node) error {
	if r.kind != kBook {
		return pre(403, "<d:supported-report/>")
	}
	q, err := readCardFilter(body.child(nsCard, "filter"))
	if err != nil {
		return err
	}
	limit := 0
	if l := body.child(nsCard, "limit"); l != nil {
		limit, _ = strconv.Atoi(strings.TrimSpace(l.child(nsCard, "nresults").textOr()))
	}
	pr, err := readProps(body)
	if err != nil {
		return err
	}
	objs, err := h.pim.Objects(req.ctx, req.u, r.coll)
	if err != nil {
		return err
	}
	ms := newMultistatus()
	n := 0
	for i := range objs {
		o := objs[i]
		if err := req.ctx.Err(); err != nil {
			return err // nobody waits for the answer any more
		}
		if !q.match(o.Data) {
			continue
		}
		if limit > 0 && n >= limit {
			// RFC 6352 8.6.1: more matched than the limit.
			ms.add(response{href: r.href, status: 507})
			break
		}
		n++
		t := target{res: res{kind: kBookObject, href: r.href + esc1(o.URI), coll: r.coll, seg: r.seg, obj: o.URI}, o: &o}
		ms.add(h.describe(req, t, pr))
	}
	return writeMulti(req.w, ms)
}

func (n *node) textOr() string {
	if n == nil {
		return ""
	}
	return n.text
}

// freeBusyQuery answers free-busy-query on a calendar: a VFREEBUSY of its
// busy time in the range (RFC 4791 7.10).
func (h *Handler) freeBusyQuery(req *request, r res, body *node) error {
	if r.kind != kCal {
		return pre(403, "<d:supported-report/>")
	}
	tr := body.child(nsCal, "time-range")
	from, to, ok := rangeOf(tr)
	if tr == nil || !ok {
		return errBadXML
	}
	busy, err := h.pim.CollectionBusy(req.ctx, req.u, r.coll, from, to)
	if err != nil {
		return err
	}
	req.w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	req.w.WriteHeader(http.StatusOK)
	_, err = req.w.Write([]byte(vfreebusy(busy, from, to, "", "", "")))
	return err
}

// vfreebusy writes a VFREEBUSY (METHOD:REPLY when for scheduling).
func vfreebusy(busy []pim.Busy, from, to time.Time, method, organizer, attendee string) string {
	f := func(t time.Time) string { return t.UTC().Format("20060102T150405Z") }
	var b strings.Builder
	line(&b, "BEGIN:VCALENDAR")
	line(&b, "VERSION:2.0")
	line(&b, "PRODID:-//Hearth//CalDAV//EN")
	if method != "" {
		line(&b, "METHOD:"+method)
	}
	line(&b, "BEGIN:VFREEBUSY")
	line(&b, "DTSTAMP:"+f(time.Now()))
	line(&b, "DTSTART:"+f(from))
	line(&b, "DTEND:"+f(to))
	if organizer != "" {
		line(&b, "ORGANIZER:"+organizer)
	}
	if attendee != "" {
		line(&b, "ATTENDEE:"+attendee)
	}
	for _, x := range busy {
		p := "FREEBUSY"
		if x.Type != "BUSY" {
			p += ";FBTYPE=" + x.Type
		}
		line(&b, p+":"+f(x.Start)+"/"+f(x.End))
	}
	line(&b, "END:VFREEBUSY")
	line(&b, "END:VCALENDAR")
	return b.String()
}

// syncCollection answers sync-collection (RFC 6578): what changed since a
// token, deletions as 404, and the new token.
func (h *Handler) syncCollection(req *request, r res, body *node) error {
	if r.kind != kCal && r.kind != kBook {
		return pre(403, "<d:supported-report/>")
	}
	since, ok := parseSyncToken(body.child(nsDAV, "sync-token").textOr())
	if !ok {
		return pre(403, "<d:valid-sync-token/>")
	}
	if lv := strings.TrimSpace(body.child(nsDAV, "sync-level").textOr()); lv != "" && lv != "1" && lv != "infinite" {
		return errBadXML
	}
	limit := 0
	if l := body.child(nsDAV, "limit"); l != nil {
		limit, _ = strconv.Atoi(strings.TrimSpace(l.child(nsDAV, "nresults").textOr()))
	}
	changes, token, err := h.pim.Changes(req.ctx, req.u, r.coll, since)
	if err == pim.ErrSyncTokenGone {
		return pre(403, "<d:valid-sync-token/>")
	}
	if err != nil {
		return err
	}
	truncated := false
	if limit > 0 && since > 0 && len(changes) > limit {
		sort.Slice(changes, func(i, j int) bool { return changes[i].Token < changes[j].Token })
		changes, token, truncated = changes[:limit], changes[limit-1].Token, true
	}
	pr, err := readProps(body)
	if err != nil {
		return err
	}
	var live []string
	for _, c := range changes {
		if !c.Deleted {
			live = append(live, c.URI)
		}
	}
	withData := pr.calData != nil || pr.addrData != nil
	byURI := map[string]*pim.Object{}
	if len(live) > 0 {
		var objs []pim.Object
		if withData {
			objs, err = h.pim.ObjectsAt(req.ctx, req.u, r.coll, live)
		} else {
			objs, err = h.headsOf(req, r.coll, live)
		}
		if err != nil {
			return err
		}
		pim.ShownAll(r.coll, objs)
		for i := range objs {
			byURI[objs[i].URI] = &objs[i]
		}
	}
	k := kCalObject
	if r.kind == kBook {
		k = kBookObject
	}
	ms := newMultistatus()
	for _, c := range changes {
		href := r.href + esc1(c.URI)
		o, ok := byURI[c.URI]
		if c.Deleted || !ok {
			ms.add(response{href: href, status: 404})
			continue
		}
		t := target{res: res{kind: k, href: href, coll: r.coll, seg: r.seg, obj: c.URI}, o: o}
		ms.add(h.describe(req, t, pr))
	}
	if truncated {
		ms.add(response{href: r.href, status: 507})
	}
	ms.raw("<d:sync-token>" + esc(syncTokenOf(token)) + "</d:sync-token>")
	return writeMulti(req.w, ms)
}

// headsOf lists some resources without their text.
func (h *Handler) headsOf(req *request, c pim.Collection, uris []string) ([]pim.Object, error) {
	all, err := h.pim.ObjectHeads(req.ctx, req.u, c)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, u := range uris {
		want[u] = true
	}
	var out []pim.Object
	for _, o := range all {
		if want[o.URI] {
			out = append(out, o)
		}
	}
	return out, nil
}

var hrefRe = regexp.MustCompile(`<d:href>([^<]*)</d:href>`)

// expandProperty answers expand-property (RFC 3253 3.8): each property
// asked for, and for those whose values are hrefs, the properties of what
// they point at, nested.
func (h *Handler) expandProperty(req *request, r res, body *node) error {
	if err := boundProps(propertiesIn(body)); err != nil {
		return err
	}
	t, err := h.target(req, r)
	if err != nil {
		return err
	}
	ms := newMultistatus()
	ms.add(h.expandOne(req, t, body, 0))
	return writeMulti(req.w, ms)
}

// propertyName is the property an expand-property element names.
func propertyName(p *node) name {
	ns := p.attr("namespace")
	if ns == "" {
		ns = nsDAV
	}
	return name{ns, p.attr("name")}
}

// propertiesIn are all the properties an expand-property names, nested
// ones too.
func propertiesIn(spec *node) []name {
	var out []name
	for _, p := range spec.all(nsDAV, "property") {
		out = append(append(out, propertyName(p)), propertiesIn(p)...)
	}
	return out
}

func (h *Handler) expandOne(req *request, t target, spec *node, depth int) response {
	var ok, missing []string
	asked := map[name]bool{}
	for _, p := range spec.all(nsDAV, "property") {
		n := propertyName(p)
		if asked[n] {
			continue
		}
		asked[n] = true
		v, found := h.value(req, t, n)
		if !found {
			missing = append(missing, n.empty())
			continue
		}
		if len(p.children) == 0 || depth > 2 {
			ok = append(ok, v)
			continue
		}
		var inner strings.Builder
		for _, m := range hrefRe.FindAllStringSubmatch(v, -1) {
			raw := unescapeXML(m[1])
			path, good := h.hrefPath(raw)
			if !good {
				continue
			}
			sub, err := h.resolve(req, path)
			if err != nil {
				continue
			}
			st, err := h.target(req, sub)
			if err != nil {
				continue
			}
			var b bytes.Buffer
			h.expandOne(req, st, p, depth+1).write(&b)
			inner.WriteString(b.String())
		}
		ok = append(ok, el(n, inner.String()))
	}
	return response{href: t.href, stats: []propstat{{200, ok}, {404, missing}}}
}

func unescapeXML(s string) string {
	r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&#34;", `"`, "&#39;", "'", "&quot;", `"`, "&apos;", "'")
	return r.Replace(s)
}
