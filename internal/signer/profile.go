package signer

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"hearth/internal/signer/api"
)

// Refusal is why a profile is not signed. Its text names keys and kinds
// only, never a value (a profile carries a password).
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return "profile refused: " + r.Reason }

func refuse(format string, args ...any) error { return &Refusal{Reason: fmt.Sprintf(format, args...)} }

// The payload types the signer signs: an account in Contacts, one in
// Calendar (which Reminders uses too) and a mail account on Hearth Mail
// (Exchange ActiveSync, the only kind of mail account Hearth puts in a
// profile). Anything else (certificates, MDM enrolment, VPN, Wi-Fi,
// restrictions, web clips, IMAP accounts) is refused.
const (
	cardDAV  = "com.apple.carddav.account"
	calDAV   = "com.apple.caldav.account"
	exchange = "com.apple.eas.account"
)

// accountPrefix is the prefix of each DAV payload type's own keys.
var accountPrefix = map[string]string{cardDAV: "CardDAV", calDAV: "CalDAV"}

// maxMail is how many mail accounts one profile may carry: Hearth's own
// request takes at most 20 mailboxes (httpapi davaccounts.go, maxItems).
const maxMail = 20

// appleDoctype is the one document type declaration allowed: Apple's own,
// as plutil and internal/mobileconfig write it.
const appleDoctype = `DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"`

// maxDepth bounds nesting: the profile's dict, its PayloadContent array,
// each payload's dict and their plain values need four.
const maxDepth = 6

// Hosts are the two servers a profile's accounts may point at.
type Hosts struct {
	// Domain is Hearth's host name: CardDAV and CalDAV accounts.
	Domain string
	// Mail is Hearth Mail's host name (SIGNER_MAIL_HOST): Exchange mail
	// accounts. Empty: no mail account is signed, and a profile carrying
	// one is refused with that reason.
	Mail string
}

// Profile is what a checked profile holds that the audit line may name.
type Profile struct {
	// Payloads are the payload types, in order.
	Payloads []string
}

// CheckProfile reads b as an XML property list and accepts it only if it
// is a configuration profile of at most api.MaxProfile bytes holding at
// most one CardDAV account and one CalDAV account for hosts.Domain and up
// to maxMail Exchange mail accounts for hosts.Mail, all over TLS,
// removable, and nothing else: every key is on an allow list and every
// value of the kind that key takes. Binary plists, comments, entities,
// <data>, <date> and <real> values, duplicate keys and other document
// types are refused before any rule is looked at.
func CheckProfile(b []byte, hosts Hosts) (Profile, error) {
	if len(b) == 0 {
		return Profile{}, refuse("empty")
	}
	if len(b) > api.MaxProfile {
		return Profile{}, refuse("larger than %d bytes", api.MaxProfile)
	}
	root, err := parsePlist(b)
	if err != nil {
		return Profile{}, err
	}
	return checkConfiguration(root, hosts)
}

// ---------------------------------------------------------------- rules --

// payloadRules are the keys every payload has, whatever its type.
func payloadRules() map[string]rule {
	return map[string]rule{
		"PayloadType":         {kind: kindString, required: true},
		"PayloadVersion":      {kind: kindInteger, required: true, intEquals: 1},
		"PayloadIdentifier":   {kind: kindString, required: true},
		"PayloadUUID":         {kind: kindString, required: true},
		"PayloadDisplayName":  {kind: kindString},
		"PayloadDescription":  {kind: kindString},
		"PayloadOrganization": {kind: kindString},
	}
}

// checkConfiguration holds the profile's own keys to their rules, then
// each payload to its type's.
func checkConfiguration(root *value, hosts Hosts) (Profile, error) {
	if root.kind != kindDict {
		return Profile{}, refuse("the top level is not a dictionary")
	}
	rules := map[string]rule{
		"PayloadContent":           {kind: kindArray, required: true},
		"PayloadDisplayName":       {kind: kindString, required: true},
		"PayloadIdentifier":        {kind: kindString, required: true},
		"PayloadType":              {kind: kindString, required: true, equals: "Configuration"},
		"PayloadUUID":              {kind: kindString, required: true},
		"PayloadVersion":           {kind: kindInteger, required: true, intEquals: 1},
		"PayloadRemovalDisallowed": {kind: kindBool, boolEquals: false},
		"PayloadDescription":       {kind: kindString},
		"PayloadOrganization":      {kind: kindString},
	}
	if err := checkKeys("the profile", root, rules); err != nil {
		return Profile{}, err
	}
	content := root.get("PayloadContent")
	// The count is bounded before any payload is read: two DAV accounts
	// and maxMail mail accounts at most.
	if n := len(content.arr); n == 0 || n > len(accountPrefix)+maxMail {
		return Profile{}, refuse("PayloadContent holds %d payloads (1 to %d)", n, len(accountPrefix)+maxMail)
	}
	var p Profile
	seen := map[string]bool{}
	// addresses are the mail accounts' addresses, lower case: one account
	// per address, as Hearth writes them.
	addresses := map[string]bool{}
	for i, pl := range content.arr {
		if pl.kind != kindDict {
			return Profile{}, refuse("payload %d is not a dictionary", i+1)
		}
		t := pl.get("PayloadType")
		if t == nil || t.kind != kindString {
			return Profile{}, refuse("payload %d has no PayloadType", i+1)
		}
		if t.str == exchange {
			addr, err := checkMail(i+1, pl, hosts.Mail)
			if err != nil {
				return Profile{}, err
			}
			if addresses[addr] {
				return Profile{}, refuse("payload %d: a second mail account for one address", i+1)
			}
			addresses[addr] = true
			p.Payloads = append(p.Payloads, t.str)
			continue
		}
		prefix, ok := accountPrefix[t.str]
		if !ok {
			return Profile{}, refuse("payload type %q is not a contacts, calendar or mail account", clip(t.str))
		}
		if seen[t.str] {
			return Profile{}, refuse("payload type %q twice", t.str)
		}
		seen[t.str] = true
		if err := checkAccount(i+1, pl, prefix, hosts.Domain); err != nil {
			return Profile{}, err
		}
		p.Payloads = append(p.Payloads, t.str)
	}
	return p, nil
}

// checkAccount holds one CardDAV or CalDAV payload to its keys: the
// server must be domain, over TLS, and the principal a path on it.
func checkAccount(n int, pl *value, prefix, domain string) error {
	k := func(s string) string { return prefix + s }
	rules := payloadRules()
	for key, r := range map[string]rule{
		k("AccountDescription"): {kind: kindString},
		k("HostName"):           {kind: kindString, required: true},
		k("Port"):               {kind: kindInteger},
		k("UseSSL"):             {kind: kindBool, required: true, boolEquals: true},
		k("Username"):           {kind: kindString, required: true},
		k("Password"):           {kind: kindString},
		k("PrincipalURL"):       {kind: kindString},
	} {
		rules[key] = r
	}
	where := fmt.Sprintf("payload %d", n)
	if err := checkKeys(where, pl, rules); err != nil {
		return err
	}
	if host := pl.get(k("HostName")).str; !strings.EqualFold(host, domain) {
		return refuse("%s names a server other than this one", where)
	}
	if port := pl.get(k("Port")); port != nil && (port.int < 1 || port.int > 65535) {
		return refuse("%s: %s out of range", where, k("Port"))
	}
	if pr := pl.get(k("PrincipalURL")); pr != nil && (!strings.HasPrefix(pr.str, "/") || strings.HasPrefix(pr.str, "//")) {
		return refuse("%s: %s is not a path on this server", where, k("PrincipalURL"))
	}
	return nil
}

// checkMail holds one Exchange payload to its keys: the server must be
// Hearth Mail's (mailHost), over TLS, for one plain address. Only the
// account keys Hearth writes are allowed: certificates (Certificate,
// PayloadCertificateUUID), OAuth and S/MIME keys are not, so a signed
// profile cannot slip a certificate or another sign-in in beside the
// account. The Enable keys only choose which apps the account feeds, so
// either value passes. It answers the address in lower case.
func checkMail(n int, pl *value, mailHost string) (string, error) {
	where := fmt.Sprintf("payload %d", n)
	if mailHost == "" {
		// Said before any key is read, so the reason is the setting, not
		// whatever the payload holds.
		return "", refuse("%s is a mail account and the signer has no mail server set (SIGNER_MAIL_HOST)", where)
	}
	rules := payloadRules()
	for key, r := range map[string]rule{
		"EmailAddress":    {kind: kindString, required: true},
		"Host":            {kind: kindString, required: true},
		"SSL":             {kind: kindBool, required: true, boolEquals: true},
		"UserName":        {kind: kindString, required: true},
		"Password":        {kind: kindString},
		"EnableMail":      {kind: kindBool, anyBool: true},
		"EnableContacts":  {kind: kindBool, anyBool: true},
		"EnableCalendars": {kind: kindBool, anyBool: true},
		"EnableReminders": {kind: kindBool, anyBool: true},
		"EnableNotes":     {kind: kindBool, anyBool: true},
	} {
		rules[key] = r
	}
	if err := checkKeys(where, pl, rules); err != nil {
		return "", err
	}
	if host := pl.get("Host").str; !strings.EqualFold(host, mailHost) {
		return "", refuse("%s names a mail server other than this one", where)
	}
	addr := pl.get("EmailAddress").str
	local, domain, ok := strings.Cut(addr, "@")
	if !ok || local == "" || domain == "" || strings.ContainsAny(addr, " \t\r\n<>,;") || strings.Contains(domain, "@") {
		return "", refuse("%s: EmailAddress is not one address", where)
	}
	if pl.get("UserName").str == "" {
		return "", refuse("%s: UserName is empty", where)
	}
	return strings.ToLower(addr), nil
}

// rule is what one key may hold.
type rule struct {
	kind     kind
	required bool
	// equals, when set, is the one string the key may hold.
	equals string
	// intEquals, when not 0, is the one integer the key may hold.
	intEquals int64
	// boolEquals is the one value a boolean key may hold, unless anyBool.
	boolEquals bool
	// anyBool lets a boolean key hold either value.
	anyBool bool
}

// checkKeys refuses a key not in rules, a value of another kind or
// another value than the rule's, and a required key that is missing.
func checkKeys(where string, d *value, rules map[string]rule) error {
	for _, e := range d.dict {
		r, ok := rules[e.key]
		if !ok {
			return refuse("%s: key %q is not allowed", where, clip(e.key))
		}
		v := e.val
		if v.kind != r.kind {
			return refuse("%s: %s is a %s, not a %s", where, e.key, v.kind, r.kind)
		}
		switch {
		case r.equals != "" && v.str != r.equals:
			return refuse("%s: %s is not %q", where, e.key, r.equals)
		case r.intEquals != 0 && v.int != r.intEquals:
			return refuse("%s: %s is not %d", where, e.key, r.intEquals)
		case r.kind == kindBool && !r.anyBool && v.b != r.boolEquals:
			return refuse("%s: %s must be %t", where, e.key, r.boolEquals)
		}
	}
	for key, r := range rules {
		if r.required && d.get(key) == nil {
			return refuse("%s: %s is missing", where, key)
		}
	}
	return nil
}

// clip shortens a name taken from the profile for a message.
func clip(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}

// ---------------------------------------------------------------- plist --

// kind is a property list value's type; only these five are read.
type kind int

const (
	kindString kind = iota
	kindInteger
	kindBool
	kindArray
	kindDict
)

func (k kind) String() string {
	return [...]string{"string", "integer", "boolean", "array", "dictionary"}[k]
}

// value is one property list value.
type value struct {
	kind kind
	str  string
	int  int64
	b    bool
	arr  []*value
	dict []entry
}

type entry struct {
	key string
	val *value
}

// get is a dictionary's value for key, or nil.
func (v *value) get(key string) *value {
	for _, e := range v.dict {
		if e.key == key {
			return e.val
		}
	}
	return nil
}

// plistReader reads tokens from a strict decoder (unknown entities and
// malformed XML fail; encoding/xml never fetches external entities). back
// is a start element read ahead by peekEnd, handed out again by token.
type plistReader struct {
	d    *xml.Decoder
	back xml.Token
}

// parsePlist reads one XML property list whose top value is anything of
// the five kinds; what surrounds it may be only the XML declaration,
// Apple's document type and white space.
func parsePlist(b []byte) (*value, error) {
	if bytes.HasPrefix(b, []byte("bplist")) {
		return nil, refuse("a binary property list")
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = true
	r := &plistReader{d: d}
	// The prolog, up to <plist>.
	for {
		tok, err := r.token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.ProcInst:
			if t.Target != "xml" {
				return nil, refuse("a processing instruction")
			}
		case xml.Directive:
			if string(t) != appleDoctype {
				return nil, refuse("a document type other than Apple's")
			}
		case xml.StartElement:
			if t.Name.Local != "plist" || t.Name.Space != "" {
				return nil, refuse("the root element is not <plist>")
			}
			for _, a := range t.Attr {
				if a.Name.Local != "version" || a.Value != "1.0" {
					return nil, refuse("an attribute on <plist>")
				}
			}
			v, err := r.value(1)
			if err != nil {
				return nil, err
			}
			if err := r.end("plist"); err != nil {
				return nil, err
			}
			// Nothing but white space after </plist>.
			if _, err := r.token(); !errors.Is(err, io.EOF) {
				if err == nil {
					return nil, refuse("content after </plist>")
				}
				return nil, err
			}
			return v, nil
		default:
			return nil, refuse("content before <plist>")
		}
	}
}

// token is the next token that is not white space between elements; a
// comment or text there is refused. io.EOF passes through.
func (r *plistReader) token() (xml.Token, error) {
	if t := r.back; t != nil {
		r.back = nil
		return t, nil
	}
	for {
		tok, err := r.d.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			return nil, refuse("not well-formed XML")
		}
		switch t := tok.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return nil, refuse("text outside a value")
			}
			continue
		case xml.Comment:
			return nil, refuse("a comment")
		}
		return tok, nil
	}
}

// value reads one value, its start element first.
func (r *plistReader) value(depth int) (*value, error) {
	if depth > maxDepth {
		return nil, refuse("nested deeper than %d", maxDepth)
	}
	tok, err := r.token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, refuse("ends inside a value")
		}
		return nil, err
	}
	start, ok := tok.(xml.StartElement)
	if !ok {
		return nil, refuse("a value was expected")
	}
	if start.Name.Space != "" || len(start.Attr) != 0 {
		return nil, refuse("a namespace or attribute on <%s>", clip(start.Name.Local))
	}
	switch name := start.Name.Local; name {
	case "dict":
		return r.dict(depth)
	case "array":
		v := &value{kind: kindArray}
		for {
			tok, err := r.peekEnd("array")
			if err != nil {
				return nil, err
			}
			if tok {
				return v, nil
			}
			x, err := r.value(depth + 1)
			if err != nil {
				return nil, err
			}
			v.arr = append(v.arr, x)
		}
	case "string":
		s, err := r.text("string")
		return &value{kind: kindString, str: s}, err
	case "integer":
		s, err := r.text("integer")
		if err != nil {
			return nil, err
		}
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return nil, refuse("an integer that is not one")
		}
		return &value{kind: kindInteger, int: n}, nil
	case "true", "false":
		if err := r.end(name); err != nil {
			return nil, err
		}
		return &value{kind: kindBool, b: name == "true"}, nil
	default:
		return nil, refuse("a <%s> value", clip(name))
	}
}

// dict reads a dictionary's <key> and value pairs up to </dict>; a key
// written twice is refused (which one a reader takes is not agreed).
func (r *plistReader) dict(depth int) (*value, error) {
	v := &value{kind: kindDict}
	seen := map[string]bool{}
	for {
		tok, err := r.token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, refuse("ends inside a dictionary")
			}
			return nil, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local != "dict" {
				return nil, refuse("a misplaced </%s>", clip(t.Name.Local))
			}
			return v, nil
		case xml.StartElement:
			if t.Name.Local != "key" || t.Name.Space != "" || len(t.Attr) != 0 {
				return nil, refuse("a dictionary entry without a <key>")
			}
			key, err := r.text("key")
			if err != nil {
				return nil, err
			}
			if seen[key] {
				return nil, refuse("key %q twice", clip(key))
			}
			seen[key] = true
			x, err := r.value(depth + 1)
			if err != nil {
				return nil, err
			}
			v.dict = append(v.dict, entry{key: key, val: x})
		default:
			return nil, refuse("a dictionary entry without a <key>")
		}
	}
}

// peekEnd reads past white space and says whether </name> came; if a
// start element came instead, it is pushed back for value to read.
func (r *plistReader) peekEnd(name string) (bool, error) {
	tok, err := r.token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return false, refuse("ends inside <%s>", name)
		}
		return false, err
	}
	switch t := tok.(type) {
	case xml.EndElement:
		if t.Name.Local != name {
			return false, refuse("a misplaced </%s>", clip(t.Name.Local))
		}
		return true, nil
	case xml.StartElement:
		r.back = t.Copy()
		return false, nil
	}
	return false, refuse("a value was expected in <%s>", name)
}

// text reads an element's character data up to </name>; an element
// inside it is refused.
func (r *plistReader) text(name string) (string, error) {
	var b strings.Builder
	for {
		tok, err := r.d.Token()
		if err != nil {
			return "", refuse("not well-formed XML")
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.EndElement:
			if t.Name.Local != name {
				return "", refuse("a misplaced </%s>", clip(t.Name.Local))
			}
			return b.String(), nil
		default:
			return "", refuse("markup inside <%s>", name)
		}
	}
}

// end reads </name>, the next token after an empty element's start.
func (r *plistReader) end(name string) error {
	tok, err := r.token()
	if err != nil {
		return refuse("ends before </%s>", name)
	}
	if t, ok := tok.(xml.EndElement); !ok || t.Name.Local != name {
		return refuse("<%s> is not closed where expected", name)
	}
	return nil
}
