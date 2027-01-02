package caldav

// PROPFIND: a resource and, at Depth 1, what is in it.

import (
	"net/http"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/pim"
)

// propRequest is what a PROPFIND (or a report's d:prop) asks for.
type propRequest struct {
	all   bool
	names bool
	props []name
	// calData and addrData are the calendar-data / address-data elements
	// asked for, with any expand or property selection inside.
	calData  *node
	addrData *node
}

// What one request may name. Every property asked for is answered for
// every resource, by its name when there is none, so a list without an
// end would make an answer without one. Clients ask for some tens, in
// well under 2 KB. The same bound as internal/webdav's.
const (
	maxProps     = 200
	maxPropNames = 16 << 10 // bytes of names and namespaces
)

var errManyProps = fault.New(400, "too_many_properties", "Too many properties in one request")

// boundProps refuses more property names than one request may hold.
func boundProps(names []name) error {
	size := 0
	for _, n := range names {
		size += len(n.ns) + len(n.local)
	}
	if len(names) > maxProps || size > maxPropNames {
		return errManyProps
	}
	return nil
}

// maxTests bounds what one search may test: the elements of its filter, or
// its words. Each is tried on every stored item (every person), and address
// books and calendars ask with some tens.
const maxTests = 200

var errManyTests = fault.New(400, "too_many_tests", "Too many conditions in one search")

// boundTests refuses more tests than one search may hold.
func boundTests(n int) error {
	if n > maxTests {
		return errManyTests
	}
	return nil
}

// readProps reads what is asked for; a property named again counts once.
func readProps(n *node) (propRequest, error) {
	var pr propRequest
	if n == nil {
		pr.all = true
		return pr, nil
	}
	if n.child(nsDAV, "allprop") != nil {
		pr.all = true
	}
	if n.child(nsDAV, "propname") != nil {
		pr.names = true
	}
	if p := n.child(nsDAV, "prop"); p != nil {
		asked := map[name]bool{}
		for _, c := range p.children {
			if asked[c.name] {
				continue
			}
			asked[c.name] = true
			pr.props = append(pr.props, c.name)
			switch c.name {
			case pCalData:
				pr.calData = c
			case pAddrData:
				pr.addrData = c
			}
		}
	}
	if !pr.all && !pr.names && len(pr.props) == 0 {
		pr.all = true
	}
	return pr, boundProps(pr.props)
}

// wanted is the list of names for one target.
func (pr propRequest) wanted(r res) []name {
	if pr.all {
		return allpropOf(r)
	}
	return pr.props
}

func (h *Handler) propfind(req *request) error {
	r, err := h.resolve(req, req.r.URL.Path)
	if err != nil {
		return err
	}
	body, err := parse(req.r.Body)
	if err != nil {
		return err
	}
	if body != nil && body.name != (name{nsDAV, "propfind"}) {
		return errBadXML
	}
	pr, err := readProps(body)
	if err != nil {
		return err
	}
	depth := req.r.Header.Get("Depth")
	if depth == "" {
		depth = "infinity"
	}
	self, err := h.target(req, r)
	if err != nil {
		return err
	}
	ms := newMultistatus()
	ms.add(h.describe(req, self, pr))
	if depth != "0" && r.isCollection() {
		kids, err := h.children(req, r, pr.calData != nil || pr.addrData != nil)
		if err != nil {
			return err
		}
		for _, k := range kids {
			ms.add(h.describe(req, k, pr))
		}
	}
	return writeMulti(req.w, ms)
}

// describe is one target's response for a property request (propname
// lists names only).
func (h *Handler) describe(req *request, t target, pr propRequest) response {
	if pr.names {
		var ns []string
		for _, n := range allpropOf(t.res) {
			ns = append(ns, n.empty())
		}
		return response{href: t.href, stats: []propstat{{200, ns}}}
	}
	resp := h.propsOf(req, t, pr.wanted(t.res))
	// calendar-data with a selection or expand is shaped per request.
	if t.o != nil && (pr.calData != nil && len(pr.calData.children) > 0) {
		for i, p := range resp.stats[0].props {
			if strings.HasPrefix(p, "<cal:calendar-data>") {
				if data, err := shapeCalendarData(t.o.Data, pr.calData, t.coll.Zone(req.u.Zone)); err == nil {
					resp.stats[0].props[i] = el(pCalData, esc(data))
				}
			}
		}
	}
	return resp
}

func writeMulti(w http.ResponseWriter, ms *multistatus) error {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, err := w.Write(ms.bytes())
	return err
}

// target loads what a resolved address needs to be described (the object
// itself for an object address).
func (h *Handler) target(req *request, r res) (target, error) {
	t := target{res: r}
	switch r.kind {
	case kCalObject, kBookObject:
		o, err := h.pim.Object(req.ctx, req.u, r.coll, r.obj)
		if err != nil {
			if err == pim.ErrNotFound {
				return t, errNotHere
			}
			return t, err
		}
		o = pim.Shown(r.coll, o)
		t.o = &o
	case kInboxItem:
		it, err := h.pim.InboxItemAt(req.ctx, req.u, r.obj)
		if err != nil {
			if err == pim.ErrNotFound {
				return t, errNotHere
			}
			return t, err
		}
		t.inbox = &it
	}
	return t, nil
}

// children are a collection's members as targets. withData loads object
// text (only when calendar-data or address-data is asked for).
func (h *Handler) children(req *request, r res, withData bool) ([]target, error) {
	sub := func(k kind, href string) target { return target{res: res{kind: k, href: href, user: req.row}} }
	switch r.kind {
	case kRoot:
		return []target{sub(kPrincipals, Base+"/principals/"), sub(kCalendars, Base+"/calendars/"), sub(kBooks, Base+"/addressbooks/")}, nil
	case kPrincipals:
		return []target{sub(kPrincipalUsers, Base+"/principals/users/")}, nil
	case kPrincipalUsers:
		// Only oneself: the directory is not listed (search finds people).
		return []target{{res: res{kind: kPrincipal, href: principalHref(req.u.Username), user: req.row}}}, nil
	case kCalendars:
		return []target{sub(kCalHome, calHomeHref(req.u.Username))}, nil
	case kBooks:
		return []target{sub(kBookUsers, Base+"/addressbooks/users/")}, nil
	case kBookUsers:
		return []target{sub(kBookHome, bookHomeHref(req.u.Username))}, nil
	case kCalHome, kBookHome:
		cols, err := h.home(req, r.kind)
		if err != nil {
			return nil, err
		}
		if r.kind == kCalHome && mailSignin(req) {
			if cols, _, err = h.defaultsFirst(req, cols); err != nil {
				return nil, err
			}
		}
		var out []target
		for _, c := range cols {
			k := kCal
			if c.Kind == pim.KindAddressBook {
				k = kBook
			}
			out = append(out, target{res: res{kind: k, href: collHref(req.u, c), coll: c, seg: segOf(req.u, c), user: req.row}})
		}
		if r.kind == kCalHome {
			out = append(out, sub(kInbox, calHomeHref(req.u.Username)+"inbox/"), sub(kOutbox, calHomeHref(req.u.Username)+"outbox/"))
		}
		return out, nil
	case kCal, kBook:
		var objs []pim.Object
		var err error
		if withData {
			objs, err = h.pim.Objects(req.ctx, req.u, r.coll)
		} else {
			objs, err = h.pim.ObjectHeads(req.ctx, req.u, r.coll)
		}
		if err != nil {
			return nil, err
		}
		k := kCalObject
		if r.kind == kBook {
			k = kBookObject
		}
		pim.ShownAll(r.coll, objs)
		out := make([]target, len(objs))
		for i := range objs {
			o := objs[i]
			out[i] = target{res: res{kind: k, href: r.href + esc1(o.URI), coll: r.coll, seg: r.seg, obj: o.URI}, o: &o}
		}
		return out, nil
	case kInbox:
		items, err := h.pim.Inbox(req.ctx, req.u)
		if err != nil {
			return nil, err
		}
		out := make([]target, len(items))
		for i := range items {
			it := items[i]
			out[i] = target{res: res{kind: kInboxItem, href: r.href + esc1(it.URI), obj: it.URI}, inbox: &it}
		}
		return out, nil
	}
	return nil, nil
}
