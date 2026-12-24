// Package mobileconfig writes the Apple configuration profile that sets
// up an iPhone's, iPad's or Mac's own Contacts, Calendar and Reminders
// against Hearth's CardDAV and CalDAV (the native app's "Contacts and
// calendars" setting; internal/httpapi davaccounts.go), and, when the
// person has a Hearth Mail mailbox and mail in profiles is on, its Mail
// app against that mailbox over Exchange ActiveSync (push).
//
// When the person's native mailbox signs in with the profile's Hearth
// app password of the Mail scope (internal/mailprov's rule), it is one
// Exchange account for everything: mail, and calendars, contacts and
// reminders, which Hearth Mail's ActiveSync bridge reads and writes in
// Hearth's CalDAV and CardDAV with that same password
// (docs/mail-integration.md, section 7.5). Such a profile carries no
// CardDAV or CalDAV account, so the phone never shows the same calendar
// twice. Every other Exchange account is mail only, and a profile without
// a Hearth-password mailbox keeps the two DAV accounts.
//
// It is pure: the
// caller gives the server's address, the account and the app password,
// and gets the profile's bytes, an unsigned XML property list.
//
// Installing a profile whose PayloadIdentifier is already installed
// replaces that profile, so the identifier is fixed per server and
// account (reversed host + ".dav." + username), and so is each payload's:
// its identifier and its UUID name the server, the account and the
// payload's role (the mailbox's address for an Exchange account), never
// the app password. A new download (a new password, a new choice of
// mailboxes) then updates the accounts already on the phone in place
// instead of removing them and adding new ones: with new UUIDs every
// reinstall made new Exchange accounts, which synced every folder afresh
// and announced every message as new (2026-12-07).
package mobileconfig

import (
	"bytes"
	"crypto/sha1"
	"encoding/xml"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// DAVProfile is what the profile is made from.
type DAVProfile struct {
	// Origin is Hearth's public origin (scheme, host and port), the
	// configured PUBLIC_URL's.
	Origin *url.URL
	// Name is the instance's name (theming), the accounts' description
	// and the profile's display name.
	Name string
	// Username is the account's login name, the accounts' user name.
	Username string
	// Password is the app password's secret.
	Password string
	// Mail is the Hearth Mail mailboxes the person chose, each an
	// Exchange ActiveSync account (push, the phone's own Mail app); none:
	// the profile carries contacts and calendars only.
	Mail []Exchange
	// NoContacts and NoCalendars leave the CardDAV or the CalDAV account
	// out: the server has the app switched off (internal/appswitch).
	NoContacts, NoCalendars bool
}

// Exchange is a Hearth Mail mailbox for the profile's Exchange
// ActiveSync account.
type Exchange struct {
	// Host is Hearth Mail's host name (it serves ActiveSync over HTTPS).
	Host string
	// Email is the mailbox's address, also its sign-in name.
	Email string
	// Password is the mailbox's password for this profile: the profile's
	// own Hearth app password for the person's native mailbox, else an
	// app password of the mailbox made for it (internal/mailprov).
	Password string
	// Hearth: Password is a Hearth app password of the Mail scope
	// (mailprov.DeviceMailbox.Hearth). Hearth Mail's bridge passes it on
	// to Hearth's CalDAV and CardDAV, so this account carries calendars,
	// contacts and reminders too, and the profile then has no CardDAV or
	// CalDAV account. With a password the mail server made, Hearth's DAV
	// would refuse the bridge, so such an account stays mail only. At most
	// one.
	Hearth bool
}

// MediaType is what the profile is served as; Safari offers to install
// a download of this type.
const MediaType = "application/x-apple-aspen-config"

// davRoot is where Hearth's DAV tree lives (internal/caldav).
const davRoot = "/remote.php/dav/"

// endpoint is the host, port and TLS switch a payload names.
type endpoint struct {
	host string
	port int
	ssl  bool
}

// endpointOf reads the server's host, port and TLS from its origin: an
// https origin with no port is 443, an http one 80.
func endpointOf(u *url.URL) (endpoint, error) {
	e := endpoint{host: u.Hostname(), ssl: u.Scheme == "https"}
	if u.Scheme != "https" && u.Scheme != "http" {
		return e, fmt.Errorf("mobileconfig: origin scheme %q", u.Scheme)
	}
	switch p := u.Port(); {
	case p != "":
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return e, fmt.Errorf("mobileconfig: origin port %q", p)
		}
		e.port = n
	case e.ssl:
		e.port = 443
	default:
		e.port = 80
	}
	if e.host == "" {
		return e, fmt.Errorf("mobileconfig: origin has no host")
	}
	return e, nil
}

// reverseHost turns "cloud.example.com" into "com.example.cloud", the
// start of a reverse-DNS identifier.
func reverseHost(host string) string {
	parts := strings.Split(host, ".")
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ".")
}

// stableUUID is a name-based UUID (version 5 layout, SHA-1) of the
// server, the account and the payload's role: the same on every
// download for that person, whatever the password.
func stableUUID(host, username, role string) string {
	h := sha1.Sum([]byte("hearth dav profile\x00" + host + "\x00" + username + "\x00" + role))
	h[6] = (h[6] & 0x0f) | 0x50
	h[8] = (h[8] & 0x3f) | 0x80
	return fmt.Sprintf("%X-%X-%X-%X-%X", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// DAV writes the profile: one CardDAV and one CalDAV account payload, and
// an Exchange account per mailbox; with a mailbox that signs in with the
// Hearth password among them, its Exchange account in place of the two
// DAV accounts.
func DAV(p DAVProfile) ([]byte, error) {
	e, err := endpointOf(p.Origin)
	if err != nil {
		return nil, err
	}
	if p.Username == "" || p.Password == "" {
		return nil, fmt.Errorf("mobileconfig: no account or password")
	}
	hearths := 0
	for _, m := range p.Mail {
		if m.Host == "" || m.Email == "" || m.Password == "" {
			return nil, fmt.Errorf("mobileconfig: mail without a host, address or password")
		}
		if m.Hearth {
			hearths++
		}
	}
	// Two accounts each carrying the same calendars is the duplicate this
	// rule exists to prevent; a caller asking for it has a bug.
	if hearths > 1 {
		return nil, fmt.Errorf("mobileconfig: %d mailboxes with the Hearth password, at most one", hearths)
	}
	id := reverseHost(e.host) + ".dav." + p.Username
	principal := davRoot + "principals/users/" + url.PathEscape(p.Username) + "/"
	account := func(kind, payloadType string) dict {
		k := func(s string) string { return kind + s }
		return dict{
			{k("AccountDescription"), p.Name},
			{k("HostName"), e.host},
			{k("Port"), e.port},
			{k("UseSSL"), e.ssl},
			{k("Username"), p.Username},
			{k("Password"), p.Password},
			{k("PrincipalURL"), principal},
			{"PayloadType", payloadType},
			{"PayloadVersion", 1},
			{"PayloadIdentifier", id + "." + strings.ToLower(kind)},
			{"PayloadUUID", stableUUID(e.host, p.Username, kind)},
			{"PayloadDisplayName", p.Name + " " + map[string]string{"CardDAV": "contacts", "CalDAV": "calendars"}[kind]},
		}
	}
	content := []any{}
	if hearths == 0 && !p.NoContacts {
		content = append(content, account("CardDAV", "com.apple.carddav.account"))
	}
	if hearths == 0 && !p.NoCalendars {
		content = append(content, account("CalDAV", "com.apple.caldav.account"))
	}
	for _, m := range p.Mail {
		// Each mailbox's identifier and UUID name its address: the same
		// choice gives the same payloads, so a new download replaces them.
		content = append(content, dict{
			{"EmailAddress", m.Email},
			{"Host", m.Host},
			{"SSL", true},
			{"UserName", m.Email},
			{"Password", m.Password},
			// The account with the Hearth password carries the person's
			// calendars, contacts and reminders through the bridge; every
			// other mailbox is mail only: Hearth's DAV refuses the mail
			// server's own passwords, and a second account would show the
			// person's one set of calendars twice. Notes
			// stay off for all: a phone's Notes app is not synced with
			// Hearth (docs/mail-integration.md, section 7.3).
			{"EnableMail", true},
			{"EnableContacts", m.Hearth},
			{"EnableCalendars", m.Hearth},
			{"EnableReminders", m.Hearth},
			{"EnableNotes", false},
			{"PayloadType", "com.apple.eas.account"},
			{"PayloadVersion", 1},
			{"PayloadIdentifier", id + ".mail." + strings.ToLower(m.Email)},
			{"PayloadUUID", stableUUID(e.host, p.Username, "Exchange "+strings.ToLower(m.Email))},
			{"PayloadDisplayName", m.Email},
		})
	}
	root := dict{
		{"PayloadContent", content},
		{"PayloadDisplayName", p.Name},
		{"PayloadIdentifier", id},
		{"PayloadType", "Configuration"},
		{"PayloadUUID", stableUUID(e.host, p.Username, "profile")},
		{"PayloadVersion", 1},
		{"PayloadRemovalDisallowed", false},
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	write(&b, root, 0)
	b.WriteString("</plist>\n")
	return b.Bytes(), nil
}

// entry is one key and value of a plist dictionary; dict keeps them in
// the order written, so the profile's bytes are the same every time.
type entry struct {
	key   string
	value any
}

type dict []entry

// write writes one plist value (a dict, an array, a string, an integer
// or a boolean), every string escaped.
func write(b *bytes.Buffer, v any, depth int) {
	pad := strings.Repeat("\t", depth)
	switch t := v.(type) {
	case dict:
		b.WriteString(pad + "<dict>\n")
		for _, e := range t {
			b.WriteString(pad + "\t<key>")
			escape(b, e.key)
			b.WriteString("</key>\n")
			write(b, e.value, depth+1)
		}
		b.WriteString(pad + "</dict>\n")
	case []any:
		b.WriteString(pad + "<array>\n")
		for _, x := range t {
			write(b, x, depth+1)
		}
		b.WriteString(pad + "</array>\n")
	case string:
		b.WriteString(pad + "<string>")
		escape(b, t)
		b.WriteString("</string>\n")
	case int:
		b.WriteString(pad + "<integer>" + strconv.Itoa(t) + "</integer>\n")
	case bool:
		if t {
			b.WriteString(pad + "<true/>\n")
		} else {
			b.WriteString(pad + "<false/>\n")
		}
	default:
		panic(fmt.Sprintf("mobileconfig: no plist form for %T", v))
	}
}

// escape writes text as XML character data (&, <, >, quotes; characters
// XML cannot carry become U+FFFD, as encoding/xml does).
func escape(b *bytes.Buffer, s string) {
	_ = xml.EscapeText(b, []byte(s))
}
