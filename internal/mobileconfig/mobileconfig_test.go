package mobileconfig

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// parse reads a property list back with encoding/xml (dict, array,
// string, integer, true, false): the profile must be a plist any reader
// takes, not only text that looks like one.
func parse(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.Strict = true
	var value func(start xml.StartElement) (any, error)
	value = func(start xml.StartElement) (any, error) {
		switch start.Name.Local {
		case "dict":
			m := map[string]any{}
			var key string
			for {
				tok, err := d.Token()
				if err != nil {
					return nil, err
				}
				switch el := tok.(type) {
				case xml.StartElement:
					if el.Name.Local == "key" {
						if err := d.DecodeElement(&key, &el); err != nil {
							return nil, err
						}
						continue
					}
					if _, dup := m[key]; dup {
						return nil, fmt.Errorf("key %q twice", key)
					}
					v, err := value(el)
					if err != nil {
						return nil, err
					}
					m[key] = v
				case xml.EndElement:
					return m, nil
				}
			}
		case "array":
			var a []any
			for {
				tok, err := d.Token()
				if err != nil {
					return nil, err
				}
				switch el := tok.(type) {
				case xml.StartElement:
					v, err := value(el)
					if err != nil {
						return nil, err
					}
					a = append(a, v)
				case xml.EndElement:
					return a, nil
				}
			}
		case "string":
			var s string
			err := d.DecodeElement(&s, &start)
			return s, err
		case "integer":
			var s string
			if err := d.DecodeElement(&s, &start); err != nil {
				return nil, err
			}
			return strconv.Atoi(s)
		case "true", "false":
			return start.Name.Local == "true", d.Skip()
		}
		return nil, fmt.Errorf("unknown element %s", start.Name.Local)
	}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			t.Fatal("no plist")
		}
		if err != nil {
			t.Fatal(err)
		}
		if el, ok := tok.(xml.StartElement); ok && el.Name.Local == "dict" {
			v, err := value(el)
			if err != nil {
				t.Fatal(err)
			}
			return v.(map[string]any)
		}
	}
}

func origin(s string) *url.URL { u, _ := url.Parse(s); return u }

var uuidShape = regexp.MustCompile(`^[0-9A-F]{8}-[0-9A-F]{4}-5[0-9A-F]{3}-[89AB][0-9A-F]{3}-[0-9A-F]{12}$`)

// The profile has the two accounts with the server's host, port and TLS
// from the origin, the account, the app password and the principal; the
// fixed identifier and the UUIDs from the app password's id.
func TestDAVProfile(t *testing.T) {
	raw, err := DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "ABCDE-FGHIJ"})
	if err != nil {
		t.Fatal(err)
	}
	p := parse(t, raw)
	if p["PayloadType"] != "Configuration" || p["PayloadIdentifier"] != "com.example.cloud.dav.dan" || p["PayloadDisplayName"] != "Hearth" ||
		p["PayloadRemovalDisallowed"] != false || p["PayloadVersion"] != 1 || !uuidShape.MatchString(p["PayloadUUID"].(string)) {
		t.Fatalf("profile: %v", p)
	}
	content := p["PayloadContent"].([]any)
	if len(content) != 2 {
		t.Fatalf("payloads: %v", content)
	}
	uuids := map[string]bool{p["PayloadUUID"].(string): true}
	for i, kind := range []string{"CardDAV", "CalDAV"} {
		c := content[i].(map[string]any)
		want := map[string]any{
			kind + "AccountDescription": "Hearth", kind + "HostName": "cloud.example.com", kind + "Port": 443, kind + "UseSSL": true,
			kind + "Username": "dan", kind + "Password": "ABCDE-FGHIJ", kind + "PrincipalURL": "/remote.php/dav/principals/users/dan/",
			"PayloadType":    map[string]string{"CardDAV": "com.apple.carddav.account", "CalDAV": "com.apple.caldav.account"}[kind],
			"PayloadVersion": 1,
		}
		for k, v := range want {
			if c[k] != v {
				t.Errorf("%s %s = %v, want %v", kind, k, c[k], v)
			}
		}
		u := c["PayloadUUID"].(string)
		if !uuidShape.MatchString(u) || uuids[u] {
			t.Errorf("%s UUID %q", kind, u)
		}
		uuids[u] = true
	}
}

// Every string is escaped: a name or password with markup in it stays
// text, and the plist still parses.
func TestDAVProfileEscapes(t *testing.T) {
	name := `Dan & Co <"Cloud">`
	secret := `a<b>&c"d'e`
	raw, err := DAV(DAVProfile{Origin: origin("https://h.example"), Name: name, Username: "d.an", Password: secret})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("<\"Cloud\">")) || bytes.Contains(raw, []byte("a<b>")) {
		t.Fatalf("unescaped: %s", raw)
	}
	p := parse(t, raw)
	c := p["PayloadContent"].([]any)[1].(map[string]any)
	if p["PayloadDisplayName"] != name || c["CalDAVAccountDescription"] != name || c["CalDAVPassword"] != secret || p["PayloadIdentifier"] != "example.h.dav.d.an" {
		t.Fatalf("escaped values: %v %v", p, c)
	}
}

// An http origin with a port (a test server's) gives no TLS and that port.
func TestDAVProfileHTTPOrigin(t *testing.T) {
	raw, err := DAV(DAVProfile{Origin: origin("http://127.0.0.1:18930"), Name: "Hearth", Username: "dan", Password: "x"})
	if err != nil {
		t.Fatal(err)
	}
	c := parse(t, raw)["PayloadContent"].([]any)[0].(map[string]any)
	if c["CardDAVHostName"] != "127.0.0.1" || c["CardDAVPort"] != 18930 || c["CardDAVUseSSL"] != false {
		t.Fatalf("http origin: %v", c)
	}
	if _, err := DAV(DAVProfile{Origin: origin("ftp://h"), Name: "x", Username: "d", Password: "x"}); err == nil {
		t.Fatal("ftp origin taken")
	}
}

// Every download for one person gives the same payload identifiers and
// UUIDs, whatever its password (each download makes a new one), so a
// reinstall updates the accounts on the phone in place: new UUIDs made
// new Exchange accounts each time, which synced afresh and announced
// every message (2026-12-07). Another person's differ.
func TestDAVProfileStableUUIDs(t *testing.T) {
	ids := func(user, password string) []string {
		mail := []Exchange{{Host: "mail.h.example", Email: user + "@h.example", Password: password, Hearth: true},
			{Host: "mail.h.example", Email: "team@h.example", Password: "mail-made"}}
		raw, err := DAV(DAVProfile{Origin: origin("https://h.example"), Name: "H", Username: user, Password: password, Mail: mail})
		if err != nil {
			t.Fatal(err)
		}
		p := parse(t, raw)
		out := []string{p["PayloadUUID"].(string), p["PayloadIdentifier"].(string)}
		for _, c := range p["PayloadContent"].([]any) {
			out = append(out, c.(map[string]any)["PayloadUUID"].(string), c.(map[string]any)["PayloadIdentifier"].(string))
		}
		return out
	}
	a, b, c := ids("dan", "first-password"), ids("dan", "second-password"), ids("eve", "first-password")
	if len(a) != len(b) || len(a) != 6 {
		t.Fatalf("payloads: %v %v", a, b)
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("a new password changed payload %d: %s, then %s", i/2, a[i], b[i])
		}
		if a[i] == c[i] {
			t.Fatalf("two people share payload %d: %s", i/2, a[i])
		}
	}
}

// Without a mailbox on the Hearth password, each chosen mailbox is an
// Exchange account with mail on and contacts, calendars, reminders and
// notes off (the DAV accounts carry those), named by its address, so the
// same choice replaces the same payloads.
func TestDAVProfileMail(t *testing.T) {
	mail := []Exchange{{Host: "mail.example.com", Email: "dan@example.com", Password: "pw-1"},
		{Host: "mail.example.com", Email: "Office@example.com", Password: "pw-2"}}
	raw, err := DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "ABCDE", Mail: mail})
	if err != nil {
		t.Fatal(err)
	}
	content := parse(t, raw)["PayloadContent"].([]any)
	if len(content) != 4 {
		t.Fatalf("payloads: %d", len(content))
	}
	for i, m := range mail {
		c := content[2+i].(map[string]any)
		want := map[string]any{"PayloadType": "com.apple.eas.account", "EmailAddress": m.Email, "UserName": m.Email,
			"Host": "mail.example.com", "SSL": true, "Password": m.Password, "EnableMail": true, "EnableContacts": false,
			"EnableCalendars": false, "EnableReminders": false, "EnableNotes": false, "PayloadDisplayName": m.Email,
			"PayloadIdentifier": "com.example.cloud.dav.dan.mail." + strings.ToLower(m.Email)}
		for k, v := range want {
			if c[k] != v {
				t.Errorf("mailbox %d %s = %v, want %v", i, k, c[k], v)
			}
		}
		if !uuidShape.MatchString(c["PayloadUUID"].(string)) {
			t.Errorf("mailbox %d UUID %v", i, c["PayloadUUID"])
		}
	}
	if content[2].(map[string]any)["PayloadUUID"] == content[3].(map[string]any)["PayloadUUID"] {
		t.Error("two mailboxes share a UUID")
	}
	if _, err := DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "x",
		Mail: []Exchange{{Host: "mail.example.com", Email: "dan@example.com"}}}); err == nil {
		t.Error("a mailbox without its password was written")
	}
}

// payloadTypes lists the profile's payload types in order.
func payloadTypes(content []any) []string {
	var out []string
	for _, c := range content {
		out = append(out, c.(map[string]any)["PayloadType"].(string))
	}
	return out
}

// The mailbox on the profile's Hearth password (the native one, under
// mailprov's rule) is one Exchange account for mail, calendars,
// contacts and reminders (notes stay off), and the profile has no CardDAV
// or CalDAV account beside it: the phone would show every calendar and
// address book twice. Another mailbox in the same profile stays mail
// only. Two such mailboxes are refused.
func TestDAVProfileHearthPasswordMailbox(t *testing.T) {
	mail := []Exchange{{Host: "mail.example.com", Email: "Dan@example.com", Password: "pw-1", Hearth: true},
		{Host: "mail.example.com", Email: "office@example.com", Password: "pw-2"}}
	raw, err := DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "ABCDE", Mail: mail})
	if err != nil {
		t.Fatal(err)
	}
	p := parse(t, raw)
	content := p["PayloadContent"].([]any)
	if got := payloadTypes(content); !slices.Equal(got, []string{"com.apple.eas.account", "com.apple.eas.account"}) {
		t.Fatalf("payloads %v, want the two Exchange accounts and no CardDAV or CalDAV account", got)
	}
	for i, want := range []map[string]any{
		{"EmailAddress": "Dan@example.com", "Password": "pw-1", "EnableMail": true, "EnableCalendars": true, "EnableContacts": true,
			"EnableReminders": true, "EnableNotes": false},
		{"EmailAddress": "office@example.com", "Password": "pw-2", "EnableMail": true, "EnableCalendars": false, "EnableContacts": false,
			"EnableReminders": false, "EnableNotes": false},
	} {
		c := content[i].(map[string]any)
		for k, v := range want {
			if c[k] != v {
				t.Errorf("mailbox %d %s = %v, want %v", i, k, c[k], v)
			}
		}
	}
	// The identifiers stay those of the profile with DAV accounts, so
	// installing this one replaces that one and its DAV accounts go.
	if p["PayloadIdentifier"] != "com.example.cloud.dav.dan" ||
		content[0].(map[string]any)["PayloadIdentifier"] != "com.example.cloud.dav.dan.mail.dan@example.com" {
		t.Errorf("identifiers %v %v", p["PayloadIdentifier"], content[0].(map[string]any)["PayloadIdentifier"])
	}

	// Without a mailbox on the Hearth password (the native one on its own
	// mail server password, or another mailbox): the DAV accounts stay
	// and every Exchange account is mail only.
	raw, err = DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "ABCDE", Mail: mail[1:]})
	if err != nil {
		t.Fatal(err)
	}
	if got := payloadTypes(parse(t, raw)["PayloadContent"].([]any)); !slices.Equal(got,
		[]string{"com.apple.carddav.account", "com.apple.caldav.account", "com.apple.eas.account"}) {
		t.Fatalf("without a mailbox on the Hearth password: %v", got)
	}

	two := []Exchange{mail[0], {Host: "mail.example.com", Email: "other@example.com", Password: "pw-3", Hearth: true}}
	if _, err := DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "x", Mail: two}); err == nil {
		t.Error("two mailboxes on the Hearth password were written")
	}
}
