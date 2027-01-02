package imapjmap

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"hearth/internal/jmap"
)

// crlf writes a message with the line ends mail has.
func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

// stored is a Conn whose Inbox holds these messages, and their ids.
func stored(t *testing.T, messages ...string) (*Conn, []string) {
	t.Helper()
	c := openTest(t, memIMAP(t), "", "", "ann@example.org", "pass")
	in := roles(t, c)["inbox"]
	var ids []string
	for _, m := range messages {
		up, err := c.Upload(t.Context(), c.account, "message/rfc822", strings.NewReader(m))
		if err != nil {
			t.Fatal(err)
		}
		r := run(t, c, jmap.Call("Email/import", map[string]any{"accountId": c.account,
			"emails": map[string]any{"m": map[string]any{"blobId": up.BlobID, "mailboxIds": map[string]bool{in: true}}}}, "i"))
		var res jmap.SetResult
		if err := r.Get("i", &res); err != nil || res.Err() != nil {
			t.Fatalf("%v %v", err, res.Err())
		}
		ids = append(ids, res.CreatedID("m"))
	}
	return c, ids
}

func download(t *testing.T, c *Conn, blob string) (string, string) {
	t.Helper()
	rc, typ, err := c.Download(t.Context(), c.account, blob)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	return string(b), typ
}

const textFiles = `From: bob@example.net
To: ann@example.org
Subject: Lists
Message-ID: <lists@example.net>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary=b

--b
Content-Type: text/plain; charset=iso-8859-1
Content-Transfer-Encoding: quoted-printable

Gr=FC=DFe
--b
Content-Type: text/csv; name=bank.csv
Content-Disposition: attachment; filename=bank.csv
Content-Transfer-Encoding: quoted-printable

Jos=E9;=A3 5
--b
Content-Type: text/csv; name=named.csv; charset=windows-1252
Content-Disposition: attachment; filename=named.csv
Content-Transfer-Encoding: quoted-printable

Jos=E9;=80 5
--b--
`

// A text file is given as it was sent, whatever its charset; the message's
// own text is shown in UTF-8.
func TestTextFileBytes(t *testing.T) {
	c, ids := stored(t, crlf(textFiles))
	if b, _ := download(t, c, blobOf(ids[0], "2")); b != "Jos\xe9;\xa3 5" {
		t.Errorf("without a charset: %q", b)
	}
	if b, typ := download(t, c, blobOf(ids[0], "3")); b != "Jos\xe9;\x80 5" || typ != "text/csv; charset=windows-1252" {
		t.Errorf("with one: %q %q", b, typ)
	}
	r := run(t, c, jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": ids, "properties": []string{"bodyValues", "preview"}, "fetchTextBodyValues": true}, "g"))
	e := get[struct{ List []jmap.Email }](t, r, "g").List[0]
	if v := e.BodyValues["1"].Value; v != "Grüße" || e.Preview != "Grüße" {
		t.Errorf("the text: %q, its preview %q", v, e.Preview)
	}
	// Forwarded: the same bytes.
	create, bad := parseCreate(json.RawMessage(`{"mailboxIds":{"x":true},"from":[{"email":"ann@example.org"}],"subject":"Fwd","bodyValues":{"t":{"value":"See"}},
		"textBody":[{"partId":"t","type":"text/plain"}],"attachments":[{"blobId":"` + blobOf(ids[0], "3") + `","type":"text/csv","name":"named.csv","disposition":"attachment"}]}`))
	if len(bad) > 0 {
		t.Fatal(bad)
	}
	raw, _, err := c.buildMessage(t.Context(), create)
	if err != nil {
		t.Fatal(err)
	}
	_, _, files := bodies(parseMessage(raw).root)
	if len(files) != 1 || string(files[0].data) != "Jos\xe9;\x80 5" {
		t.Errorf("forwarded: %+v", files)
	}
}

// Header lines that are none are passed over, in the message's header and in
// a part's; the rest of the message is there.
func TestBadHeaderLines(t *testing.T) {
	good := crlf(textFiles)
	if string(mendHeaders([]byte(good))) != good {
		t.Error("a good message was changed")
	}
	bad := " begins with a space\r\nScanner model 5\r\n and more of it\r\nBad key: x\r\n" +
		strings.ReplaceAll(good, "Content-Disposition: attachment; filename=bank.csv", "sent by the scanner\r\nContent-Disposition: attachment; filename=bank.csv")
	if got := string(mendHeaders([]byte(bad))); got != good {
		t.Fatalf("left out the wrong lines:\n%s", got)
	}
	p := parseMessage([]byte(bad))
	text, _, files := bodies(p.root)
	if p.header.Get("Subject") != "Lists" || len(text) != 1 || len(files) != 2 {
		t.Errorf("subject %q, %d texts, %d files", p.header.Get("Subject"), len(text), len(files))
	}
	// Words of the text that look like such a line stay.
	body := "Subject: x\r\n\r\nno colon here\r\n--b\r\nnor here\r\n"
	if got := string(mendHeaders([]byte(body))); got != body {
		t.Errorf("the text was changed: %q", got)
	}
}

// Large messages are fetched one after another, small ones together.
func TestWholeMessagesInBatches(t *testing.T) {
	var size, fetches atomic.Int64
	addr := scripted(t, nil, func(tag, cmd string) string {
		if !strings.HasPrefix(cmd, "UID FETCH") {
			return ""
		}
		var b strings.Builder
		if strings.Contains(cmd, "BODY.PEEK[]") {
			fetches.Add(1)
			lo, hi := 0, 0
			set := strings.Fields(cmd)[2]
			if n, _ := fmt.Sscanf(set, "%d:%d", &lo, &hi); n == 1 {
				hi = lo
			}
			for uid := lo; uid <= hi; uid++ {
				fmt.Fprintf(&b, "* %d FETCH (UID %d BODY[] {17}\r\nSubject: x\r\n\r\nhi%d)\r\n", uid, uid, uid)
			}
		} else {
			for uid := 1; uid <= 3; uid++ {
				fmt.Fprintf(&b, "* %d FETCH (UID %d FLAGS () RFC822.SIZE %d BODY[HEADER.FIELDS (\"References\")] {2}\r\n\r\n)\r\n", uid, uid, size.Load())
			}
		}
		return b.String() + tag + " OK done\r\n"
	})
	for _, tc := range []struct{ size, fetches int64 }{{12 << 20, 3}, {1000, 1}} {
		size.Store(tc.size)
		fetches.Store(0)
		c := openTest(t, addr, "", "", "ann@example.org", "pass")
		roles(t, c)
		var ids []string
		for uid := uint32(1); uid <= 3; uid++ {
			ids = append(ids, emailRef{folderID("INBOX"), 1, uid}.id())
		}
		r := run(t, c, jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": ids, "properties": []string{"bodyValues"}, "fetchTextBodyValues": true}, "g"))
		list := get[struct{ List []jmap.Email }](t, r, "g").List
		if len(list) != 3 || list[2].BodyValues["1"].Value != "hi3" {
			t.Errorf("messages of %d bytes: %+v", tc.size, list)
		}
		if fetches.Load() != tc.fetches {
			t.Errorf("messages of %d bytes: %d fetches, want %d", tc.size, fetches.Load(), tc.fetches)
		}
	}
}

// A folder's name is all that follows its parent's and the separator.
func TestFolderNames(t *testing.T) {
	c := openTest(t, scripted(t, nil, func(tag, cmd string) string {
		if !strings.HasPrefix(cmd, "LIST") {
			return ""
		}
		return "* LIST () \"/\" INBOX\r\n* LIST () \"/\" Clients\r\n* LIST () \"/\" Clients/acme.com\r\n" + tag + " OK done\r\n"
	}), "", "", "ann@example.org", "pass")
	r := run(t, c, jmap.Call("Mailbox/get", map[string]any{"accountId": c.account}, "m"))
	for _, m := range get[mailboxList](t, r, "m").List {
		if m.ID == folderID("Clients/acme.com") && m.Name != "acme.com" {
			t.Errorf("named %q", m.Name)
		}
	}
}
