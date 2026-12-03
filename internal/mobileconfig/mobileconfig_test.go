package mobileconfig

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"regexp"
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
	raw, err := DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "ABCDE-FGHIJ", AppPasswordID: 7})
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
	raw, err := DAV(DAVProfile{Origin: origin("https://h.example"), Name: name, Username: "d.an", Password: secret, AppPasswordID: 1})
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
	raw, err := DAV(DAVProfile{Origin: origin("http://127.0.0.1:18930"), Name: "Hearth", Username: "dan", Password: "x", AppPasswordID: 1})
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

// The same app password gives the same UUIDs (installing again replaces
// the profile); another gives others, under the same identifier.
func TestDAVProfileStableUUIDs(t *testing.T) {
	uuids := func(id int64) []string {
		raw, err := DAV(DAVProfile{Origin: origin("https://h.example"), Name: "H", Username: "dan", Password: "x", AppPasswordID: id})
		if err != nil {
			t.Fatal(err)
		}
		p := parse(t, raw)
		out := []string{p["PayloadUUID"].(string)}
		for _, c := range p["PayloadContent"].([]any) {
			out = append(out, c.(map[string]any)["PayloadUUID"].(string))
		}
		return out
	}
	a, b, c := uuids(5), uuids(5), uuids(6)
	for i := range a {
		if a[i] != b[i] || a[i] == c[i] {
			t.Fatalf("uuids %v %v %v", a, b, c)
		}
	}
}

// Each chosen mailbox is an Exchange account with mail on and contacts,
// calendars, reminders and notes off (the DAV accounts carry those), named
// by its address, so the same choice replaces the same payloads.
func TestDAVProfileMail(t *testing.T) {
	mail := []Exchange{{Host: "mail.example.com", Email: "dan@example.com", Password: "pw-1"},
		{Host: "mail.example.com", Email: "Office@example.com", Password: "pw-2"}}
	raw, err := DAV(DAVProfile{Origin: origin("https://cloud.example.com"), Name: "Hearth", Username: "dan", Password: "ABCDE",
		AppPasswordID: 7, Mail: mail})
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
