package imapjmap

// A throwaway IMAP server in this process (go-imap's in-memory one) and an
// SMTP server beside it, for faults that need a server's answers but no
// container: the integration tests cover real servers.

import (
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"hearth/internal/jmap"
)

// memIMAP starts the IMAP server with the usual folders and returns its
// address.
func memIMAP(t *testing.T) string {
	addr, _ := memIMAPStop(t)
	return addr
}

// memIMAPStop is memIMAP with the way to stop the server.
func memIMAPStop(t *testing.T) (string, func()) {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("ann@example.org", "pass")
	for _, f := range []string{"INBOX", "Drafts", "Sent", "Trash", "Archive", "Snoozed", "Scheduled"} {
		if err := user.Create(f, nil); err != nil {
			t.Fatal(err)
		}
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String(), func() { srv.Close() }
}

// rudeSMTP takes every message and hangs up at QUIT without an answer, as
// some servers do. It counts what it accepted.
type rudeSMTP struct {
	mu    sync.Mutex
	taken int
	// then, when set, runs once a message is taken, before the answer.
	then func()
}

func (s *rudeSMTP) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.taken
}

func startRudeSMTP(t *testing.T) (*rudeSMTP, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := &rudeSMTP{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s, ln.Addr().String()
}

func (s *rudeSMTP) serve(c net.Conn) {
	defer c.Close()
	say := func(l string) { _, _ = io.WriteString(c, l+"\r\n") }
	say("220 rude ESMTP")
	buf := make([]byte, 0, 4096)
	line := func() (string, bool) {
		one := make([]byte, 1)
		buf = buf[:0]
		for {
			if _, err := c.Read(one); err != nil {
				return "", false
			}
			if one[0] == '\n' {
				return strings.TrimRight(string(buf), "\r"), true
			}
			buf = append(buf, one[0])
		}
	}
	for {
		l, ok := line()
		if !ok {
			return
		}
		switch verb := strings.ToUpper(strings.SplitN(l, " ", 2)[0]); verb {
		case "EHLO":
			say("250-rude")
			say("250 AUTH PLAIN")
		case "AUTH":
			say("235 ok")
		case "DATA":
			say("354 go on")
			for {
				if l, ok = line(); !ok {
					return
				} else if l == "." {
					break
				}
			}
			s.mu.Lock()
			s.taken++
			then := s.then
			s.mu.Unlock()
			if then != nil {
				then()
			}
			say("250 taken")
		case "QUIT":
			return // no 221: the connection just ends
		default:
			say("250 ok")
		}
	}
}

// draftOf is a message to bob with one attachment, for Email/set create.
func draftOf(folder, blob string) map[string]any {
	return map[string]any{"mailboxIds": map[string]bool{folder: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
		"from": []jmap.Address{{Email: "ann@example.org"}}, "to": []jmap.Address{{Email: "bob@example.net"}}, "subject": "Report",
		"bodyValues":  map[string]any{"text": map[string]string{"value": "See attached."}},
		"textBody":    []map[string]string{{"partId": "text", "type": "text/plain"}},
		"attachments": []map[string]any{{"blobId": blob, "type": "application/pdf", "name": "report.pdf", "disposition": "attachment"}}}
}

// attachmentOf is the blob of a stored message's one attachment.
func attachmentOf(t *testing.T, c *Conn, id string) string {
	t.Helper()
	r := run(t, c, jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": []string{id}, "properties": []string{"attachments"}}, "g"))
	list := get[struct{ List []jmap.Email }](t, r, "g").List
	if len(list) != 1 || len(list[0].Attachments) != 1 {
		t.Fatalf("the draft's attachment: %s", r.MethodResponses[0].Args)
	}
	return list[0].Attachments[0].BlobID
}

// TestDraftAttachmentOutlivesItsDraft: the composer keeps the blob id an
// attachment had when the draft was opened, and each save replaces the
// draft; the second save (and the send after it) still has the file.
func TestDraftAttachmentOutlivesItsDraft(t *testing.T) {
	c := openTest(t, memIMAP(t), "", "", "ann@example.org", "pass")
	drafts := roles(t, c)["drafts"]
	up, err := c.Upload(t.Context(), c.account, "application/pdf", strings.NewReader("%PDF-1.7 report"))
	if err != nil {
		t.Fatal(err)
	}
	set := func(args map[string]any) jmap.SetResult {
		args["accountId"] = c.account
		return get[jmap.SetResult](t, run(t, c, jmap.Call("Email/set", args, "s")), "s")
	}
	first := set(map[string]any{"create": map[string]any{"d": draftOf(drafts, up.BlobID)}})
	blob := attachmentOf(t, c, first.CreatedID("d"))
	// Opened again: saved with the draft's own part, the old draft gone.
	second := set(map[string]any{"create": map[string]any{"d": draftOf(drafts, blob)}, "destroy": []string{first.CreatedID("d")}})
	if second.Err() != nil {
		t.Fatalf("the first save after opening: %v", second.Err())
	}
	third := set(map[string]any{"create": map[string]any{"d": draftOf(drafts, blob)}, "destroy": []string{second.CreatedID("d")}})
	if third.Err() != nil {
		t.Fatalf("the second save after opening lost the attachment: %v", third.Err())
	}
}

// TestSentThoughQuitFailed: a message the SMTP server took is sent, however
// the goodbye went: reported as failed, a scheduled one would go again at
// every retry.
func TestSentThoughQuitFailed(t *testing.T) {
	smtp, addr := startRudeSMTP(t)
	c := openTest(t, memIMAP(t), addr, "", "ann@example.org", "pass")
	f := roles(t, c)
	up, err := c.Upload(t.Context(), c.account, "application/pdf", strings.NewReader("%PDF-1.7 report"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := jmap.Run(t.Context(), c, jmap.Using,
		jmap.Call("Email/set", map[string]any{"accountId": c.account, "create": map[string]any{"d": draftOf(f["drafts"], up.BlobID)}}, "e"),
		jmap.Call("EmailSubmission/set", map[string]any{"accountId": c.account, "create": map[string]any{"sub": map[string]any{"identityId": "i0", "emailId": "#d"}},
			"onSuccessUpdateEmail": map[string]any{"#sub": map[string]any{"mailboxIds/" + f["drafts"]: nil, "mailboxIds/" + f["sent"]: true, "keywords/$draft": nil}}}, "s"))
	if err != nil {
		t.Fatal(err)
	}
	var sub jmap.SetResult
	if err := r.Get("s", &sub); err != nil {
		t.Fatalf("taken %d times by the server, yet reported as not sent: %v", smtp.count(), err)
	}
	if smtp.count() != 1 || sub.CreatedID("sub") == "" {
		t.Fatalf("taken %d times, answer %+v", smtp.count(), sub)
	}
}

// TestSentThoughNotFiled: the mail went out and the IMAP server was gone
// before it could be moved to Sent: sent, all the same.
func TestSentThoughNotFiled(t *testing.T) {
	smtp, addr := startRudeSMTP(t)
	imapAddr, stop := memIMAPStop(t)
	c := openTest(t, imapAddr, addr, "", "ann@example.org", "pass")
	f := roles(t, c)
	up, err := c.Upload(t.Context(), c.account, "application/pdf", strings.NewReader("%PDF-1.7 report"))
	if err != nil {
		t.Fatal(err)
	}
	id := get[jmap.SetResult](t, run(t, c, jmap.Call("Email/set", map[string]any{"accountId": c.account, "create": map[string]any{"d": draftOf(f["archive"], up.BlobID)}}, "e")), "e").CreatedID("d")
	smtp.then = stop
	r, err := jmap.Run(t.Context(), c, jmap.Using,
		jmap.Call("EmailSubmission/set", map[string]any{"accountId": c.account, "create": map[string]any{"sub": map[string]any{"identityId": "i0", "emailId": id}},
			"onSuccessUpdateEmail": map[string]any{"#sub": map[string]any{"mailboxIds/" + f["archive"]: nil, "mailboxIds/" + f["sent"]: true, "keywords/$draft": nil}}}, "s"))
	if err != nil {
		t.Fatal(err)
	}
	var sub jmap.SetResult
	if err := r.Get("s", &sub); err != nil || smtp.count() != 1 {
		t.Fatalf("taken %d times by the server, reported as not sent: %v", smtp.count(), err)
	}
}

// TestMovedMessageKeepsNoID records what the callers must know: moving a
// message gives it a new id here, so an id kept from before the move finds
// nothing (snooze and reminders keep Message-IDs beside it for that).
func TestMovedMessageKeepsNoID(t *testing.T) {
	c := openTest(t, memIMAP(t), "", "", "ann@example.org", "pass")
	f := roles(t, c)
	up, _ := c.Upload(t.Context(), c.account, "application/pdf", strings.NewReader("%PDF-1.7 report"))
	id := get[jmap.SetResult](t, run(t, c, jmap.Call("Email/set", map[string]any{"accountId": c.account, "create": map[string]any{"d": draftOf(f["inbox"], up.BlobID)}}, "s")), "s").CreatedID("d")
	run(t, c, jmap.Call("Email/set", map[string]any{"accountId": c.account, "update": map[string]any{id: map[string]any{"mailboxIds/" + f["inbox"]: nil, "mailboxIds/" + f["archive"]: true}}}, "s"))
	r := run(t, c, jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": []string{id}, "properties": []string{"id"}}, "g"))
	if n := len(get[struct{ List []jmap.Email }](t, r, "g").List); n != 0 {
		t.Fatalf("the old id still finds %d messages", n)
	}
}

// TestPhotoInTheText: a photo sent from an iPhone lies between two texts,
// inline and with no Content-ID. RFC 8621 lists it with the body only, so
// a reader that shows text there would lose it: it is an attachment too.
func TestPhotoInTheText(t *testing.T) {
	raw := strings.ReplaceAll(`From: bob@example.net
To: ann@example.org
Subject: The garden
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary=b

--b
Content-Type: text/plain

Look:
--b
Content-Type: image/jpeg; name=IMG_1.jpeg
Content-Disposition: inline; filename=IMG_1.jpeg
Content-Transfer-Encoding: base64

/9j/4AAQ
--b
Content-Type: text/plain

Sent from my iPhone
--b--
`, "\n", "\r\n")
	p, err := parseMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	text, _, attachments := bodies(p.root)
	if len(attachments) != 1 || attachments[0].name != "IMG_1.jpeg" {
		t.Fatalf("attachments %v (text parts %d): the photo is nowhere a reader looks", attachments, len(text))
	}
}

// TestFolderWithMailStays: a folder nobody opened yet is counted before it
// is removed; IMAP's DELETE would take its messages along.
func TestFolderWithMailStays(t *testing.T) {
	addr := memIMAP(t)
	c := openTest(t, addr, "", "", "ann@example.org", "pass")
	f := roles(t, c)
	up, _ := c.Upload(t.Context(), c.account, "application/pdf", strings.NewReader("%PDF-1.7 report"))
	run(t, c, jmap.Call("Email/set", map[string]any{"accountId": c.account, "create": map[string]any{"d": draftOf(f["archive"], up.BlobID)}}, "s"))
	// Another start of Hearth: nothing known of the folder but its name.
	fresh := openTest(t, addr, "", "", "ann@example.org", "pass")
	res := get[jmap.SetResult](t, run(t, fresh, jmap.Call("Mailbox/set", map[string]any{"accountId": fresh.account, "destroy": []string{f["archive"]}}, "d")), "d")
	if res.NotDestroyed[f["archive"]].Type != "mailboxHasEmail" {
		t.Fatalf("a folder with a message in it was removed: %+v", res)
	}
}
