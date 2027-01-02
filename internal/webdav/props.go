package webdav

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/davns"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Namespaces of the properties Hearth knows.
const (
	nsDAV = "DAV:"
	nsOC  = davns.OC
	nsNC  = davns.NC
	nsOCS = "http://open-collaboration-services.org/ns"
)

// prefixes for the namespaces in responses.
var prefixes = map[string]string{nsDAV: "d", nsOC: "oc", nsNC: "nc", nsOCS: "x1"}

// rootNS declares them on every multistatus.
const rootNS = `xmlns:d="DAV:" xmlns:oc="` + nsOC + `" xmlns:nc="` + nsNC + `" xmlns:s="http://sabredav.org/ns" xmlns:x1="http://open-collaboration-services.org/ns"`

// pname is a property's name.
type pname struct{ ns, local string }

func (p pname) key() string { return p.ns + " " + p.local }

// open and close tags for a property in responses.
func (p pname) tag(extra string) (string, string) {
	if pre, ok := prefixes[p.ns]; ok {
		return "<" + pre + ":" + p.local + extra + ">", "</" + pre + ":" + p.local + ">"
	}
	return "<" + p.local + ` xmlns="` + xmlEscape(p.ns) + `"` + extra + ">", "</" + p.local + ">"
}

// allprop is what an allprop PROPFIND (or an empty body) returns: the DAV
// properties.
var allprop = []pname{
	{nsDAV, "getlastmodified"}, {nsDAV, "getcontentlength"}, {nsDAV, "getcontenttype"}, {nsDAV, "resourcetype"},
	{nsDAV, "getetag"}, {nsDAV, "quota-used-bytes"}, {nsDAV, "quota-available-bytes"}, {nsDAV, "supportedlock"},
	{nsDAV, "lockdiscovery"},
}

// favourite is the person's star: set by PROPPATCH, kept by Files.
var favourite = pname{nsOC, "favorite"}

// protected properties cannot be set or removed.
var protected = map[string]bool{}

func init() {
	for _, p := range []pname{
		{nsDAV, "getlastmodified"}, {nsDAV, "getcontentlength"}, {nsDAV, "getcontenttype"}, {nsDAV, "resourcetype"},
		{nsDAV, "getetag"}, {nsDAV, "quota-used-bytes"}, {nsDAV, "quota-available-bytes"}, {nsDAV, "supportedlock"},
		{nsDAV, "lockdiscovery"}, {nsDAV, "creationdate"}, {nsOC, "id"}, {nsOC, "fileid"}, {nsOC, "permissions"},
		{nsOC, "size"}, {nsOC, "owner-id"}, {nsOC, "owner-display-name"}, {nsOC, "share-types"}, {nsOC, "checksums"},
		{nsOC, "data-fingerprint"}, {nsNC, "has-preview"}, {nsNC, "mount-type"}, {nsNC, "is-encrypted"},
		{nsDAV, "displayname"}, {nsNC, "system-tags"},
	} {
		protected[p.key()] = true
	}
}

// propfindBody is a PROPFIND request: allprop, propname or a list.
type propfindBody struct {
	all   bool
	names bool
	props []pname
	// asked and nameBytes are what ask has taken so far.
	asked     map[pname]bool
	nameBytes int
}

// What one request may name. Every property asked for is answered for
// every entry of the folder, by its name when there is none, so a list
// without an end would make an answer without one. Clients ask for some
// tens, in well under 2 KB.
const (
	maxProps     = 200
	maxPropNames = 16 << 10 // bytes of names and namespaces
)

var errManyProps = fault.New(400, "too_many_properties", "Too many properties in one request")

// ask adds a property to those asked for; one named again counts once.
func (b *propfindBody) ask(p pname) error {
	if b.asked[p] {
		return nil
	}
	if b.asked == nil {
		b.asked = map[pname]bool{}
	}
	b.asked[p] = true
	b.nameBytes += len(p.ns) + len(p.local)
	if len(b.asked) > maxProps || b.nameBytes > maxPropNames {
		return errManyProps
	}
	b.props = append(b.props, p)
	return nil
}

// wantsStored says whether the answer needs the properties clients stored
// (dav_props): not when every one asked for is Hearth's own.
func (b propfindBody) wantsStored() bool {
	if b.all || b.names {
		return true
	}
	for _, p := range b.props {
		if !protected[p.key()] && p != favourite {
			return true
		}
	}
	return false
}

// readPropfind parses a PROPFIND body; empty means allprop.
func readPropfind(r io.Reader) (propfindBody, error) {
	var out propfindBody
	data, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return out, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		out.all = true
		return out, nil
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	inProp := false
	sawRoot, sawChild := false, false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, errBadXML
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if badNamespace(t.Attr) {
				return out, errBadXML
			}
			switch {
			case depth == 1:
				if t.Name.Space != nsDAV || t.Name.Local != "propfind" {
					return out, errBadXML
				}
				sawRoot = true
			// Without a namespace too: OpenCloud and ownCloud Infinite Scale
			// write it so (gowebdav).
			case depth == 2 && (t.Name.Space == nsDAV || t.Name.Space == "") && t.Name.Local == "allprop":
				out.all, sawChild = true, true
			case depth == 2 && t.Name.Space == nsDAV && t.Name.Local == "propname":
				out.names, sawChild = true, true
			case depth == 2 && t.Name.Space == nsDAV && t.Name.Local == "prop":
				inProp, sawChild = true, true
			case depth == 3 && inProp:
				if err := out.ask(pname{t.Name.Space, t.Name.Local}); err != nil {
					return out, err
				}
			}
		case xml.EndElement:
			if depth == 2 {
				inProp = false
			}
			depth--
		}
	}
	if !sawRoot || !sawChild {
		return out, errBadXML
	}
	return out, nil
}

var errBadXML = fault.New(400, "bad_request", "The XML body could not be read")

// nodeInfo is everything the properties of a list of nodes need, read in a
// few queries for the whole list; the properties clients stored (dead)
// for one group of nodes at a time (writeNodes).
type nodeInfo struct {
	extras files.Extras
	dead   map[int64][]store.DavProp
	shares map[int64][]int
	quota  files.Quota
	lock   map[string][]files.Lock
}

// shareTypeNumbers are the share kinds' numbers in oc:share-types, as
// the sync apps read them.
var shareTypeNumbers = map[string]int{"user": 0, "group": 1, "link": 3, "email": 4, "remote": 6, "team": 7}

func (h *Handler) loadInfo(req *request, nodes []files.Node, wantLocks bool) (nodeInfo, error) {
	info := nodeInfo{shares: map[int64][]int{}, lock: map[string][]files.Lock{}}
	ids := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	var err error
	// A link's visitor acts with the owner's id, and is not the owner:
	// the owner's stars, tags, comment counts and the kinds of shares on
	// each item are not shown to them, nor the owner's storage in use.
	visitor := req.u.Scoped()
	if visitor {
		info.extras = files.Extras{Favourite: map[int64]bool{}, Tags: map[int64][]files.Tag{}, Comments: map[int64]int64{}, ShareTypes: map[int64][]string{}}
		info.quota = files.Quota{Limit: -1}
	} else if info.extras, err = h.files.ExtrasOf(req.ctx, req.u, ids); err != nil {
		return info, err
	}
	// The share kinds came with the extras (files.ExtrasOf, one statement
	// with the favourites).
	for id, kinds := range info.extras.ShareTypes {
		for _, k := range kinds {
			info.shares[id] = append(info.shares[id], shareTypeNumbers[k])
		}
	}
	if !visitor {
		if info.quota, err = h.files.QuotaOf(req.ctx, req.u); err != nil {
			return info, err
		}
	}
	if wantLocks {
		for _, n := range nodes {
			locks, err := h.files.LocksOf(req.ctx, req.u, n.Path)
			if err != nil {
				return info, err
			}
			info.lock[n.Path] = locks
		}
	}
	return info, nil
}

// permString is oc:permissions in the letters the sync apps read.
func permString(n files.Node) string {
	var b strings.Builder
	if n.MountKind == files.MountShare {
		b.WriteString("S")
	}
	if n.MountKind == files.MountLibrary || n.MountKind == files.MountExternal {
		b.WriteString("M")
	}
	if n.Perm.Has(files.PermShare) {
		b.WriteString("R")
	}
	if n.Perm.Has(files.PermDelete) && n.Mount == "" {
		b.WriteString("D")
	}
	if n.Perm.Has(files.PermUpdate) || n.Mount == files.MountShare {
		b.WriteString("NV")
	}
	if !n.IsDir && n.Perm.Has(files.PermUpdate) {
		b.WriteString("W")
	}
	if n.IsDir && n.Perm.Has(files.PermCreate) {
		b.WriteString("CK")
	}
	if n.Perm.Has(files.PermRead) {
		b.WriteString("G")
	}
	return b.String()
}

// hasPreview: the kinds Hearth makes thumbnails of.
func hasPreview(n files.Node) bool {
	if n.IsDir {
		return false
	}
	return strings.HasPrefix(n.Mime, "image/") || strings.HasPrefix(n.Mime, "video/") || n.Mime == "application/pdf"
}

// value writes one property of a node into b, or reports it has none.
func (h *Handler) value(req *request, b *bytes.Buffer, n files.Node, info nodeInfo, p pname) bool {
	open, close := p.tag("")
	put := func(v string) bool {
		b.WriteString(open)
		b.WriteString(v)
		b.WriteString(close)
		return true
	}
	switch p.ns {
	case nsDAV:
		switch p.local {
		case "getlastmodified":
			return put(n.MTime.UTC().Format(http.TimeFormat))
		case "getcontentlength":
			if n.IsDir {
				return false
			}
			return put(strconv.FormatInt(n.Size, 10))
		case "getcontenttype":
			if n.IsDir {
				return false
			}
			return put(xmlEscape(n.Mime))
		case "resourcetype":
			if n.IsDir {
				return put("<d:collection/>")
			}
			return put("")
		case "getetag":
			return put(`"` + xmlEscape(n.ETag) + `"`)
		case "displayname":
			// The item's own name, as Nextcloud serves it; the top of a
			// person's tree is named after them. Clients that read names
			// from here no longer have to decode them out of the href.
			if n.Path == "/" || n.Name == "" {
				if req.visit != nil {
					// A link's: after what it shares, not who made it.
					return put(xmlEscape(req.visit.link.Root.Name))
				}
				return put(xmlEscape(req.u.Username))
			}
			return put(xmlEscape(n.Name))
		case "quota-used-bytes":
			if !n.IsDir {
				return false
			}
			return put(strconv.FormatInt(n.Size, 10))
		case "quota-available-bytes":
			if !n.IsDir {
				return false
			}
			avail := int64(-3) // "no limit", as the sync apps read it
			if info.quota.Limit >= 0 && n.MountKind == "" {
				avail = max(info.quota.Limit-info.quota.Used, 0)
			}
			return put(strconv.FormatInt(avail, 10))
		case "supportedlock":
			return put("<d:lockentry><d:lockscope><d:exclusive/></d:lockscope><d:locktype><d:write/></d:locktype></d:lockentry>" +
				"<d:lockentry><d:lockscope><d:shared/></d:lockscope><d:locktype><d:write/></d:locktype></d:lockentry>")
		case "lockdiscovery":
			var s strings.Builder
			for i := range info.lock[n.Path] {
				lk := info.lock[n.Path][i]
				s.WriteString(activeLock(&lk, req.href(n.Path, n.IsDir)))
			}
			return put(s.String())
		}
	case nsOC:
		switch p.local {
		case "id":
			return put(fmt.Sprintf("%08d%s", n.ID, h.instanceID))
		case "fileid":
			return put(strconv.FormatInt(n.ID, 10))
		case "permissions":
			return put(permString(n))
		case "size":
			return put(strconv.FormatInt(n.Size, 10))
		case "favorite":
			if info.extras.Favourite[n.ID] {
				return put("1")
			}
			return put("0")
		case "owner-id":
			if n.MountKind != "" {
				return false
			}
			return put(xmlEscape(req.u.Username))
		case "owner-display-name":
			if n.Owner != "" {
				return put(xmlEscape(n.Owner))
			}
			if n.MountKind != "" {
				return false
			}
			return put(xmlEscape(req.u.Username))
		case "share-types":
			var s strings.Builder
			for _, t := range info.shares[n.ID] {
				s.WriteString("<oc:share-type>" + strconv.Itoa(t) + "</oc:share-type>")
			}
			return put(s.String())
		case "data-fingerprint":
			return put("")
		case "tags":
			var s strings.Builder
			for _, t := range info.extras.Tags[n.ID] {
				s.WriteString("<oc:tag>" + xmlEscape(t.Name) + "</oc:tag>")
			}
			return put(s.String())
		case "comments-count":
			return put(strconv.FormatInt(info.extras.Comments[n.ID], 10))
		case "comments-unread":
			return put("0")
		}
	case nsNC:
		switch p.local {
		case "has-preview":
			return put(strconv.FormatBool(hasPreview(n)))
		case "mount-type":
			switch n.MountKind {
			case files.MountShare:
				return put("shared")
			case files.MountLibrary:
				return put("group")
			case files.MountExternal:
				return put("external")
			}
			return put("")
		case "is-encrypted":
			return put("0")
		case "system-tags":
			// A tag is one for the whole server, as Nextcloud's
			// collaborative ("system") tags are, so a file's are served
			// here with the tag ids clients pass back to systemtag filters.
			// An untagged item answers an empty list, never a 404, so a
			// client can tell "no tags" from "property not supported".
			var s strings.Builder
			for _, t := range info.extras.Tags[n.ID] {
				s.WriteString(`<nc:system-tag oc:id="` + strconv.FormatInt(t.ID, 10) + `" oc:user-visible="true" oc:user-assignable="true">` + xmlEscape(t.Name) + "</nc:system-tag>")
			}
			return put(s.String())
		case "creation_time", "upload_time":
			return put("0")
		}
	}
	for _, d := range info.dead[n.ID] {
		if d.Ns == p.ns && d.Name == p.local {
			open, close := p.tag(d.Xmlns)
			b.WriteString(open + d.Value + close)
			return true
		}
	}
	return false
}

// activeLock is lockdiscovery's content for a lock (empty for none).
func activeLock(lk *files.Lock, root string) string {
	if lk == nil {
		return ""
	}
	depth := "0"
	if lk.Deep {
		depth = "infinity"
	}
	secs := int64(time.Until(lk.Expires).Seconds())
	if secs < 1 {
		secs = 1
	}
	scope := "<d:exclusive/>"
	if lk.Shared {
		scope = "<d:shared/>"
	}
	return "<d:activelock><d:locktype><d:write/></d:locktype><d:lockscope>" + scope + "</d:lockscope><d:depth>" + depth +
		"</d:depth>" + ownerXML(lk.Owner) + "<d:timeout>Second-" + strconv.FormatInt(secs, 10) + "</d:timeout><d:locktoken><d:href>" +
		xmlEscape(lk.Token) + "</d:href></d:locktoken><d:lockroot><d:href>" + xmlEscape(root) + "</d:href></d:lockroot></d:activelock>"
}

// ownerXML is the lock's owner element as stored (with the namespace
// declarations its content needs).
func ownerXML(owner string) string { return owner }

// writeResponse writes one <d:response> for a node.
func (h *Handler) writeResponse(req *request, b *bufio.Writer, n files.Node, info nodeInfo, body propfindBody) {
	b.WriteString("<d:response><d:href>" + xmlEscape(req.href(n.Path, n.IsDir)) + "</d:href>")
	if body.names {
		b.WriteString("<d:propstat><d:prop>")
		for _, p := range allprop {
			open, close := p.tag("")
			b.WriteString(open + close)
		}
		for _, p := range []pname{{nsOC, "id"}, {nsOC, "fileid"}, {nsOC, "permissions"}, {nsOC, "size"}, {nsOC, "favorite"}} {
			open, close := p.tag("")
			b.WriteString(open + close)
		}
		for _, d := range info.dead[n.ID] {
			open, close := pname{d.Ns, d.Name}.tag("")
			b.WriteString(open + close)
		}
		b.WriteString("</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>")
		return
	}
	props := body.props
	if body.all {
		props = append([]pname{}, allprop...)
		for _, d := range info.dead[n.ID] {
			props = append(props, pname{d.Ns, d.Name})
		}
	}
	var found, missing bytes.Buffer
	for _, p := range props {
		if !h.value(req, &found, n, info, p) {
			if body.all {
				continue
			}
			open, close := p.tag("")
			missing.WriteString(open + close)
		}
	}
	if found.Len() > 0 || missing.Len() == 0 {
		b.WriteString("<d:propstat><d:prop>")
		b.Write(found.Bytes())
		b.WriteString("</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>")
	}
	if missing.Len() > 0 {
		b.WriteString("<d:propstat><d:prop>")
		b.Write(missing.Bytes())
		b.WriteString("</d:prop><d:status>HTTP/1.1 404 Not Found</d:status></d:propstat>")
	}
	b.WriteString("</d:response>")
}

// propfind answers PROPFIND with depth 0 or 1. Depth infinity is refused,
// as servers commonly do: a whole tree in one answer is a cost no client
// needs.
func (h *Handler) propfind(req *request) error {
	depth := req.r.Header.Get("Depth")
	if depth == "" {
		depth = "infinity"
	}
	if depth != "0" && depth != "1" {
		return fault.New(403, "forbidden", "Depth infinity is not supported")
	}
	body, err := readPropfind(req.r.Body)
	if err != nil {
		return err
	}
	var nodes []files.Node
	if depth == "0" {
		n, err := h.files.Stat(req.ctx, req.u, req.path)
		if err != nil {
			return err
		}
		nodes = []files.Node{n}
	} else {
		dir, err := h.files.Stat(req.ctx, req.u, req.path)
		if err != nil {
			return err
		}
		nodes = []files.Node{dir}
		if dir.IsDir {
			_, children, err := h.files.List(req.ctx, req.u, req.path)
			if err != nil {
				return err
			}
			nodes = append(nodes, children...)
		}
	}
	wantLocks := body.all
	for _, p := range body.props {
		if p.ns == nsDAV && p.local == "lockdiscovery" {
			wantLocks = true
		}
	}
	info, err := h.loadInfo(req, nodes, wantLocks)
	if err != nil {
		return err
	}
	return h.writeNodes(req, nodes, info, body)
}

// storedGroup is for how many nodes the properties clients stored are in
// memory at once: one may have maxPropsKept of them.
const storedGroup = 256

// writeNodes answers with a response for each node.
func (h *Handler) writeNodes(req *request, nodes []files.Node, info nodeInfo, body propfindBody) error {
	return h.multistatus(req, func(b *bufio.Writer) {
		for group := range slices.Chunk(nodes, storedGroup) {
			if body.wantsStored() {
				ids := make([]int64, len(group))
				for i, n := range group {
					ids[i] = n.ID
				}
				rows, err := store.New(h.pool).DavProps(req.ctx, ids)
				if err != nil {
					// Half an answer must not pass for a whole one.
					h.log.ErrorContext(req.ctx, "webdav: stored properties not read", "err", err)
					panic(http.ErrAbortHandler)
				}
				info.dead = map[int64][]store.DavProp{}
				for _, r := range rows {
					info.dead[r.FileID] = append(info.dead[r.FileID], r)
				}
			}
			for _, n := range group {
				h.writeResponse(req, b, n, info, body)
			}
		}
	})
}

// multistatus writes a 207 answer as fill makes it, never whole in memory:
// a large folder's, with long names asked for, is hundreds of megabytes.
func (h *Handler) multistatus(req *request, fill func(*bufio.Writer)) error {
	req.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	req.w.WriteHeader(http.StatusMultiStatus)
	b := bufio.NewWriterSize(req.w, 32<<10)
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n<d:multistatus " + rootNS + ">")
	fill(b)
	b.WriteString("</d:multistatus>")
	// A client that went away: there is nobody to answer any more.
	_ = b.Flush()
	return nil
}

// patchOp is one property set or removed by PROPPATCH.
type patchOp struct {
	name   pname
	remove bool
	xmlns  string
	value  string
}

// readPropPatch parses a propertyupdate body, keeping each value's XML as
// sent and the namespace declarations it relies on.
func readPropPatch(r io.Reader) ([]patchOp, error) {
	d := xml.NewDecoder(io.LimitReader(r, 1<<20))
	var ops []patchOp
	var stack [][]xml.Attr // namespace declarations in scope, per depth
	mode := ""
	sawRoot := false
	size := 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errBadXML
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth := len(stack) + 1
			if badNamespace(t.Attr) {
				return nil, errBadXML
			}
			decls := nsDecls(t.Attr)
			switch {
			case depth == 1:
				if t.Name.Space != nsDAV || t.Name.Local != "propertyupdate" {
					return nil, errBadXML
				}
				sawRoot = true
			case depth == 2 && t.Name.Space == nsDAV && (t.Name.Local == "set" || t.Name.Local == "remove"):
				mode = t.Name.Local
			case depth == 4 && mode != "":
				var inner struct {
					Inner string `xml:",innerxml"`
				}
				if err := d.DecodeElement(&inner, &t); err != nil || badInside(inner.Inner) {
					return nil, errBadXML
				}
				var scope strings.Builder
				seen := map[string]bool{}
				all := append(flatten(stack), decls...)
				for i := len(all) - 1; i >= 0; i-- {
					a := all[i]
					if a.Name.Space == "xmlns" && !seen[a.Name.Local] {
						seen[a.Name.Local] = true
						scope.WriteString(" xmlns:" + a.Name.Local + `="` + xmlEscape(a.Value) + `"`)
					}
				}
				ops = append(ops, patchOp{name: pname{t.Name.Space, t.Name.Local}, remove: mode == "remove",
					xmlns: scope.String(), value: inner.Inner})
				// Each keeps the declarations of all around it: counted, or
				// many small ones under a long one would add up.
				size += scope.Len() + len(t.Name.Space)
				if len(ops) > maxProps || size > 1<<20 {
					return nil, errManyProps
				}
				continue // DecodeElement consumed its end
			}
			stack = append(stack, decls)
		case xml.EndElement:
			if len(stack) == 2 {
				mode = ""
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if !sawRoot {
		return nil, errBadXML
	}
	return ops, nil
}

// badNamespace finds what Go's decoder lets through but XML Namespaces
// forbid: a prefix bound to the empty name (xmlns:p="").
func badNamespace(attrs []xml.Attr) bool {
	for _, a := range attrs {
		if a.Name.Space == "xmlns" && a.Value == "" {
			return true
		}
	}
	return false
}

// badInside is badNamespace for everything in an element's content, which
// is kept as it was sent and given back to every client.
func badInside(content string) bool {
	d := xml.NewDecoder(strings.NewReader(content))
	for {
		tok, err := d.Token()
		if err != nil {
			return err != io.EOF
		}
		if t, ok := tok.(xml.StartElement); ok && badNamespace(t.Attr) {
			return true
		}
	}
}

func nsDecls(attrs []xml.Attr) []xml.Attr {
	var out []xml.Attr
	for _, a := range attrs {
		if a.Name.Space == "xmlns" {
			out = append(out, a)
		}
	}
	return out
}

func flatten(stack [][]xml.Attr) []xml.Attr {
	var out []xml.Attr
	for _, s := range stack {
		out = append(out, s...)
	}
	return out
}

// proppatch sets and removes properties, all or none: one refused change
// leaves everything as it was (the others answered 424).
func (h *Handler) proppatch(req *request, tokens []string) error {
	n, err := h.files.Stat(req.ctx, req.u, req.path)
	if err != nil {
		return err
	}
	if err := h.checkLocks(req, tokens); err != nil {
		return err
	}
	ops, err := readPropPatch(req.r.Body)
	if err != nil {
		return err
	}
	status := make([]int, len(ops))
	failed := false
	// {DAV:}lastmodified sets the time (decoded first, so
	// a bad value refuses the whole request before anything changes).
	times := make([]time.Time, len(ops))
	for i, op := range ops {
		switch {
		case op.name.ns == nsOC && op.name.local == "favorite" && req.u.Scoped():
			// The owner's star, not a visitor's to set.
			status[i], failed = 403, true
		case op.name.ns == nsOC && op.name.local == "favorite":
			status[i] = 200
		case op.name == lastModified:
			t, ok := unixTime(op.value)
			switch {
			case op.remove || !ok:
				status[i], failed = 409, true
			case !n.Perm.Has(files.PermUpdate):
				status[i], failed = 403, true
			default:
				status[i], times[i] = 200, t
			}
		case protected[op.name.key()]:
			status[i], failed = 403, true
		case !n.Perm.Has(files.PermUpdate) && n.MountKind != "":
			status[i], failed = 403, true
		default:
			status[i] = 200
		}
	}
	if !failed {
		q := store.New(h.pool)
		if err := roomForProps(req.ctx, q, n.ID, ops); err != nil {
			return err
		}
		// The time first: it alone may still be refused. Then the star, and
		// the stored properties all in one transaction.
		for i, op := range ops {
			if op.name == lastModified {
				if err := h.setTime(req, n, times[i], tokens); err != nil {
					return err
				}
			}
		}
		for _, op := range ops {
			if op.name == favourite {
				on := strings.TrimSpace(op.value) == "1" && !op.remove
				if _, err := h.files.SetFavourite(req.ctx, req.u, req.path, on); err != nil {
					return err
				}
			}
		}
		if err := db.InTx(req.ctx, h.pool, func(q *store.Queries) error {
			for _, op := range ops {
				var err error
				switch {
				case op.name == lastModified || op.name == favourite:
				case op.remove:
					err = q.RemoveDavProp(req.ctx, store.RemoveDavPropParams{FileID: n.ID, Ns: op.name.ns, Name: op.name.local})
				default:
					err = q.SetDavProp(req.ctx, store.SetDavPropParams{FileID: n.ID, Ns: op.name.ns, Name: op.name.local, Xmlns: op.xmlns, Value: op.value})
				}
				if err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	} else {
		for i := range status {
			if status[i] == 200 {
				status[i] = 424
			}
		}
	}
	return h.multistatus(req, func(b *bufio.Writer) {
		b.WriteString("<d:response><d:href>" + xmlEscape(req.href(n.Path, n.IsDir)) + "</d:href>")
		byStatus := map[int][]pname{}
		for i, op := range ops {
			byStatus[status[i]] = append(byStatus[status[i]], op.name)
		}
		codes := make([]int, 0, len(byStatus))
		for c := range byStatus {
			codes = append(codes, c)
		}
		sort.Ints(codes)
		for _, c := range codes {
			b.WriteString("<d:propstat><d:prop>")
			for _, p := range byStatus[c] {
				open, close := p.tag("")
				b.WriteString(open + close)
			}
			b.WriteString("</d:prop><d:status>HTTP/1.1 " + strconv.Itoa(c) + " " + http.StatusText(c) + "</d:status></d:propstat>")
		}
		b.WriteString("</d:response>")
	})
}

// What is kept of the properties clients store on one item: every allprop
// PROPFIND of its folder reads them all.
const (
	maxPropValue = 64 << 10
	maxPropsKept = 256 << 10
)

// roomForProps refuses ops when what they set is too large, or when they
// make an item's stored properties more than maxPropsKept in all. An item
// that holds more already keeps it, and may be given less.
func roomForProps(ctx context.Context, q *store.Queries, id int64, ops []patchOp) error {
	set := map[pname]int{}
	for _, op := range ops {
		if op.name == lastModified || op.name == favourite {
			continue
		}
		if op.remove {
			set[op.name] = 0
			continue
		}
		if len(op.value) > maxPropValue {
			return fault.New(507, "too_large", "Property too large")
		}
		set[op.name] = len(op.xmlns) + len(op.value)
	}
	if len(set) == 0 {
		return nil
	}
	stored, err := q.DavProps(ctx, []int64{id})
	if err != nil {
		return err
	}
	before, after := 0, 0
	for _, d := range stored {
		before += len(d.Xmlns) + len(d.Value)
		if _, changed := set[pname{d.Ns, d.Name}]; !changed {
			after += len(d.Xmlns) + len(d.Value)
		}
	}
	for _, n := range set {
		after += n
	}
	if after > maxPropsKept && after > before {
		return fault.New(507, "too_large", "Too many properties on one item")
	}
	return nil
}

// lastModified is the property a client sets a file's or a folder's time
// with: the sync apps', Unix seconds (docs/protocols.md, "WebDAV": file and folder
// times). getlastmodified stays protected.
var lastModified = pname{nsDAV, "lastmodified"}

// maxUnixTime is the first second of the year 10000: a time from then
// on has no HTTP date (getlastmodified's four-digit year) and is refused.
const maxUnixTime = 253402300800

// unixTime reads a lastmodified value: Unix seconds, maybe with a
// fraction, after 1970 and before the year 10000.
func unixTime(v string) (time.Time, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || f <= 0 || f >= maxUnixTime || math.IsNaN(f) {
		return time.Time{}, false
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9)).UTC(), true
}

// setTime gives the item at the request's path the time t: a file's on
// its storage and in its row (SetMeta), a folder's in its row, where a
// folder's time lives (files.SetFolderTime). A storage that keeps its own
// file times (S3), or not this one (a disk whose times end in 2038),
// cannot take it, and says so (409) rather than answer as if it had; the
// file keeps the time it had, never the one the storage made of t.
func (h *Handler) setTime(req *request, n files.Node, t time.Time, tokens []string) error {
	if n.IsDir {
		return h.files.SetFolderTime(req.ctx, req.u, req.path, t)
	}
	d, err := h.files.SetMeta(req.ctx, req.u, req.path, files.MetaOptions{MTime: &t, LockTokens: tokens})
	if err != nil {
		return err
	}
	if !d.Node.MTime.Equal(t.Truncate(time.Microsecond)) {
		if !d.Node.MTime.Equal(n.MTime) {
			was := n.MTime
			if _, err := h.files.SetMeta(req.ctx, req.u, req.path, files.MetaOptions{MTime: &was, LockTokens: tokens}); err != nil {
				return err
			}
		}
		return fault.New(409, "time_not_kept", "This storage cannot keep that file time")
	}
	return nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// xmlEscape escapes text for XML content and attributes.
func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
