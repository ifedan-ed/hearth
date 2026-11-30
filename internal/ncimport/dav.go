package ncimport

import (
	"context"
	"encoding/xml"
	"fmt"
	"hearth/internal/importkit"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// XML namespaces Nextcloud's DAV answers use.
const (
	nsDAV     = "DAV:"
	nsCalDAV  = "urn:ietf:params:xml:ns:caldav"
	nsCardDAV = "urn:ietf:params:xml:ns:carddav"
	nsCS      = "http://calendarserver.org/ns/"
	nsApple   = "http://apple.com/ns/ical/"
	nsOC      = "http://owncloud.org/ns"
	nsNC      = "http://nextcloud.org/ns"
)

// xnode is one XML element with everything inside it, so any property
// can be read without a struct per answer.
type xnode struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Text    string     `xml:",chardata"`
	Kids    []xnode    `xml:",any"`
}

// has says whether n has a child element ns:local.
func (n xnode) has(ns, local string) bool {
	for _, k := range n.Kids {
		if k.XMLName.Space == ns && k.XMLName.Local == local {
			return true
		}
	}
	return false
}

// davResponse is one <response>: its href (unescaped path) and the
// properties the server found (only those in a 200 propstat).
type davResponse struct {
	Path  string
	props map[xml.Name]xnode
}

// prop is a found property (zero when missing).
func (r davResponse) prop(ns, local string) (xnode, bool) {
	p, ok := r.props[xml.Name{Space: ns, Local: local}]
	return p, ok
}

// text is a property's text, trimmed.
func (r davResponse) text(ns, local string) string {
	p, _ := r.prop(ns, local)
	return strings.TrimSpace(p.Text)
}

// isA says whether the resource type includes ns:local.
func (r davResponse) isA(ns, local string) bool {
	p, _ := r.prop(nsDAV, "resourcetype")
	return p.has(ns, local)
}

type multistatus struct {
	Responses []struct {
		Href      string `xml:"DAV: href"`
		Propstats []struct {
			Prop   xnode  `xml:"DAV: prop"`
			Status string `xml:"DAV: status"`
		} `xml:"DAV: propstat"`
	} `xml:"DAV: response"`
}

// maxListing bounds one PROPFIND or REPORT answer read into memory (a
// folder of a hundred thousand files is well under it).
const maxListing = 256 << 20

// parseMultistatus reads a 207 answer.
func parseMultistatus(r io.Reader) ([]davResponse, error) {
	var ms multistatus
	if err := xml.NewDecoder(io.LimitReader(r, maxListing)).Decode(&ms); err != nil {
		return nil, fmt.Errorf("reading the server's listing: %w", err)
	}
	out := make([]davResponse, 0, len(ms.Responses))
	for _, rs := range ms.Responses {
		p, err := url.PathUnescape(rs.Href)
		if err != nil {
			return nil, fmt.Errorf("a listing names %q: %w", rs.Href, err)
		}
		if u, err := url.Parse(rs.Href); err == nil && u.IsAbs() {
			p, _ = url.PathUnescape(u.EscapedPath())
		}
		d := davResponse{Path: p, props: map[xml.Name]xnode{}}
		for _, ps := range rs.Propstats {
			if !strings.Contains(ps.Status, " 200") {
				continue
			}
			for _, k := range ps.Prop.Kids {
				d.props[k.XMLName] = k
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// propfind lists path (escaped) at depth 0 or 1 with the given request body.
func (c *Client) propfind(ctx context.Context, path string, depth int, body string) ([]davResponse, error) {
	res, err := c.Do(ctx, importkit.Request{Method: "PROPFIND", Path: path, Body: body,
		Header: map[string]string{"Depth": fmt.Sprint(depth), "Content-Type": "application/xml; charset=utf-8"}}, http.StatusMultiStatus)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return parseMultistatus(res.Body)
}

// report sends a REPORT query (a multiget).
func (c *Client) report(ctx context.Context, path, body string) ([]davResponse, error) {
	res, err := c.Do(ctx, importkit.Request{Method: "REPORT", Path: path, Body: body,
		Header: map[string]string{"Depth": "1", "Content-Type": "application/xml; charset=utf-8"}}, http.StatusMultiStatus)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return parseMultistatus(res.Body)
}

// escapePath escapes each segment of a "/"-separated path.
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// xmlText escapes s for an XML text node.
func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
