package httpapi_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A small Exchange ActiveSync client, enough to stand in for an iPhone's
// Exchange account in TestPhoneExchangeAccountEndToEnd: WBXML out and
// back, and the three commands a phone's calendar and contacts use
// (FolderSync, Sync with adds and changes). Hearth has no ActiveSync of
// its own; Hearth Mail serves it, so this lives with the tests only.
//
// The requests are the ones Hearth Mail's own device replays send
// (hearth-mail tests/resources/activesync/hearth.txt, tools/activesync
// replay.py): protocol 16.1, the plain query form
// (Cmd, User, DeviceId, DeviceType), Basic sign-in, no Provision (Hearth
// Mail asks for none).

// The code pages this client speaks, from [MS-ASWBXML] as Hearth Mail's
// table has them (crates/activesync-proto/src/wbxml/codepages.rs): page
// number and tag tokens.
const (
	pageAirSync         = 0
	pageContacts        = 1
	pageCalendar        = 4
	pageFolderHierarchy = 7
	pageAirSyncBase     = 17
)

var easPages = map[byte]map[string]byte{
	pageAirSync: {"Sync": 0x05, "Responses": 0x06, "Add": 0x07, "Change": 0x08, "Delete": 0x09, "Fetch": 0x0A,
		"SyncKey": 0x0B, "ClientId": 0x0C, "ServerId": 0x0D, "Status": 0x0E, "Collection": 0x0F, "Class": 0x10,
		"CollectionId": 0x12, "GetChanges": 0x13, "MoreAvailable": 0x14, "WindowSize": 0x15, "Commands": 0x16,
		"Options": 0x17, "FilterType": 0x18, "Conflict": 0x1B, "Collections": 0x1C, "ApplicationData": 0x1D},
	pageContacts: {"Body": 0x09, "CompanyName": 0x19, "Email1Address": 0x1B, "FileAs": 0x1E, "FirstName": 0x1F,
		"HomePhoneNumber": 0x27, "JobTitle": 0x28, "LastName": 0x29, "MiddleName": 0x2A, "MobilePhoneNumber": 0x2B},
	pageCalendar: {"Timezone": 0x05, "AllDayEvent": 0x06, "Attendees": 0x07, "Attendee": 0x08, "Email": 0x09,
		"Name": 0x0A, "Body": 0x0B, "BusyStatus": 0x0D, "DtStamp": 0x11, "EndTime": 0x12, "Location": 0x17,
		"MeetingStatus": 0x18, "OrganizerEmail": 0x19, "OrganizerName": 0x1A, "Reminder": 0x24, "Sensitivity": 0x25,
		"Subject": 0x26, "StartTime": 0x27, "UID": 0x28},
	pageFolderHierarchy: {"DisplayName": 0x07, "ServerId": 0x08, "ParentId": 0x09, "Type": 0x0A, "Status": 0x0C,
		"Changes": 0x0E, "Add": 0x0F, "Delete": 0x10, "Update": 0x11, "SyncKey": 0x12, "FolderSync": 0x16, "Count": 0x17},
	pageAirSyncBase: {"BodyPreference": 0x05, "Type": 0x06, "TruncationSize": 0x07, "Body": 0x0A, "Data": 0x0B,
		"EstimatedDataSize": 0x0C, "Truncated": 0x0D, "NativeBodyType": 0x16, "Preview": 0x18},
}

// easNode is one WBXML element: its page and tag, and text or children.
// A tag this client does not know is read back as "p<page>:<token>" so
// an answer with more than the test asks about still decodes.
type easNode struct {
	page byte
	tag  string
	text string
	kids []*easNode
}

// el and tx build a request: an element with children, one with text.
func el(page byte, tag string, kids ...*easNode) *easNode {
	return &easNode{page: page, tag: tag, kids: kids}
}

func tx(page byte, tag, text string) *easNode { return &easNode{page: page, tag: tag, text: text} }

// child is the first direct child with this tag (page ignored: the tags
// the test looks for are unique among their siblings), or nil.
func (n *easNode) child(tag string) *easNode {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.tag == tag {
			return k
		}
	}
	return nil
}

// path follows child by child; nil when any step is missing.
func (n *easNode) path(tags ...string) *easNode {
	for _, t := range tags {
		n = n.child(t)
	}
	return n
}

// all is every direct child with this tag.
func (n *easNode) all(tag string) []*easNode {
	var out []*easNode
	if n != nil {
		for _, k := range n.kids {
			if k.tag == tag {
				out = append(out, k)
			}
		}
	}
	return out
}

// value is the text of the child path, "" when missing.
func (n *easNode) value(tags ...string) string {
	if m := n.path(tags...); m != nil {
		return m.text
	}
	return ""
}

// String is the element as indented XML-ish text, for failure messages.
func (n *easNode) String() string {
	var b strings.Builder
	var walk func(*easNode, int)
	walk = func(n *easNode, depth int) {
		pad := strings.Repeat("  ", depth)
		switch {
		case len(n.kids) > 0:
			fmt.Fprintf(&b, "%s<%s>\n", pad, n.tag)
			for _, k := range n.kids {
				walk(k, depth+1)
			}
			fmt.Fprintf(&b, "%s</%s>\n", pad, n.tag)
		case n.text != "":
			fmt.Fprintf(&b, "%s<%s>%s</%s>\n", pad, n.tag, n.text, n.tag)
		default:
			fmt.Fprintf(&b, "%s<%s/>\n", pad, n.tag)
		}
	}
	if n != nil {
		walk(n, 0)
	}
	return b.String()
}

// encodeWBXML writes a document: version 1.3, public id 1, UTF-8, no
// string table, then the elements with inline strings.
func encodeWBXML(root *easNode) ([]byte, error) {
	out := bytes.NewBuffer([]byte{0x03, 0x01, 0x6A, 0x00})
	page := byte(0)
	var write func(n *easNode) error
	write = func(n *easNode) error {
		tok, ok := easPages[n.page][n.tag]
		if !ok {
			return fmt.Errorf("wbxml: no token for %s on page %d", n.tag, n.page)
		}
		if n.page != page {
			out.Write([]byte{0x00, n.page})
			page = n.page
		}
		switch {
		case len(n.kids) > 0:
			out.WriteByte(tok | 0x40)
			for _, k := range n.kids {
				if err := write(k); err != nil {
					return err
				}
			}
			out.WriteByte(0x01)
		case n.text != "":
			out.WriteByte(tok | 0x40)
			out.WriteByte(0x03)
			out.WriteString(n.text)
			out.Write([]byte{0x00, 0x01})
		default:
			out.WriteByte(tok)
		}
		return nil
	}
	if err := write(root); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// decodeWBXML reads a document as Hearth Mail writes it: page switches,
// inline strings and opaque data (taken as text), no attributes.
func decodeWBXML(data []byte) (*easNode, error) {
	if len(data) < 4 || data[2] != 0x6A {
		return nil, fmt.Errorf("wbxml: not an ActiveSync document: % x", data[:min(len(data), 16)])
	}
	names := map[byte]map[byte]string{}
	for p, tags := range easPages {
		names[p] = map[byte]string{}
		for name, tok := range tags {
			names[p][tok] = name
		}
	}
	pos, page := 4, byte(0)
	var stack []*easNode
	var root *easNode
	closeEl := func(n *easNode) {
		if len(stack) > 0 {
			parent := stack[len(stack)-1]
			parent.kids = append(parent.kids, n)
		} else {
			root = n
		}
	}
	for pos < len(data) {
		tok := data[pos]
		pos++
		switch tok {
		case 0x00:
			if pos >= len(data) {
				return nil, fmt.Errorf("wbxml: page switch at the end")
			}
			page = data[pos]
			pos++
		case 0x01:
			if len(stack) == 0 {
				return nil, fmt.Errorf("wbxml: END with nothing open")
			}
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			closeEl(n)
		case 0x03:
			end := bytes.IndexByte(data[pos:], 0)
			if end < 0 || len(stack) == 0 {
				return nil, fmt.Errorf("wbxml: bad inline string at %d", pos)
			}
			stack[len(stack)-1].text += string(data[pos : pos+end])
			pos += end + 1
		case 0xC3:
			n := 0
			for {
				if pos >= len(data) {
					return nil, fmt.Errorf("wbxml: opaque length runs past the end")
				}
				b := data[pos]
				pos++
				n = n<<7 | int(b&0x7F)
				if b&0x80 == 0 {
					break
				}
			}
			if pos+n > len(data) || len(stack) == 0 {
				return nil, fmt.Errorf("wbxml: bad opaque data at %d", pos)
			}
			stack[len(stack)-1].text += string(data[pos : pos+n])
			pos += n
		default:
			name, ok := names[page][tok&0x3F]
			if !ok {
				name = fmt.Sprintf("p%d:%02X", page, tok&0x3F)
			}
			n := &easNode{page: page, tag: name}
			if tok&0x40 != 0 {
				stack = append(stack, n)
			} else {
				closeEl(n)
			}
		}
	}
	if root == nil || len(stack) > 0 {
		return nil, fmt.Errorf("wbxml: the document does not close")
	}
	return root, nil
}

// easClient is one phone's Exchange account: the mail server's address,
// the mailbox's address and the password the phone was given.
type easClient struct {
	t      *testing.T
	base   string
	login  string
	secret string
	device string
}

// cmd sends one command and decodes the answer. An empty answer (200
// with no body: "nothing changed" in Sync) is nil.
func (c *easClient) cmd(command string, body *easNode) *easNode {
	c.t.Helper()
	raw, err := encodeWBXML(body)
	if err != nil {
		c.t.Fatal(err)
	}
	q := url.Values{"Cmd": {command}, "User": {c.login}, "DeviceId": {c.device}, "DeviceType": {"iPhone"}}
	req, _ := http.NewRequest("POST", c.base+"/Microsoft-Server-ActiveSync?"+q.Encode(), bytes.NewReader(raw))
	req.SetBasicAuth(c.login, c.secret)
	req.Header.Set("MS-ASProtocolVersion", "16.1")
	req.Header.Set("Content-Type", "application/vnd.ms-sync.wbxml")
	req.Header.Set("User-Agent", "Apple-iPhone16C2/2201.170")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("ActiveSync %s: %v", command, err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		c.t.Fatalf("ActiveSync %s: HTTP %d %q", command, res.StatusCode, out)
	}
	if len(out) == 0 {
		return nil
	}
	n, err := decodeWBXML(out)
	if err != nil {
		c.t.Fatalf("ActiveSync %s: %v", command, err)
	}
	return n
}

// The codec reads back what it writes, page switches and text included.
func TestWBXMLRoundTrip(t *testing.T) {
	in := el(pageAirSync, "Sync", el(pageAirSync, "Collections", el(pageAirSync, "Collection",
		tx(pageAirSync, "SyncKey", "1"), tx(pageAirSync, "CollectionId", "c"),
		el(pageAirSync, "Commands", el(pageAirSync, "Add", tx(pageAirSync, "ClientId", "x"),
			el(pageAirSync, "ApplicationData", tx(pageCalendar, "Subject", "Plan ä"), tx(pageContacts, "FirstName", "Ira"),
				el(pageAirSyncBase, "Body", tx(pageAirSyncBase, "Type", "1"))))))))
	raw, err := encodeWBXML(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := decodeWBXML(raw)
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != in.String() {
		t.Fatalf("round trip:\n%s\nwant\n%s", out, in)
	}
	if _, err := encodeWBXML(tx(pageAirSync, "NoSuchTag", "")); err == nil {
		t.Fatal("an unknown tag was written")
	}
}
