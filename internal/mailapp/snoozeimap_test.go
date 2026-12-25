package mailapp

import (
	"net"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"hearth/internal/imapjmap"
	"hearth/internal/jmap"
)

// TestSnoozedInIMAPIsFoundAgain: moving a message to Snoozed gives it a
// new id in an IMAP mailbox; the job, which was given the ids from before
// the move, still finds what it brings back.
func TestSnoozedInIMAPIsFoundAgain(t *testing.T) {
	mem := imapmemserver.New()
	box := imapmemserver.NewUser("ann@example.org", "pass")
	for _, f := range []string{"INBOX", "Snoozed"} {
		if err := box.Create(f, nil); err != nil {
			t.Fatal(err)
		}
	}
	mem.AddUser(box)
	srv := imapserver.New(&imapserver.Options{InsecureAuth: true, Caps: imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}},
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	auth := imapjmap.Auth{Username: "ann@example.org", Password: "pass"}
	c, err := imapjmap.New(imapjmap.Config{AllowPrivate: true, Identities: []imapjmap.Identity{{Email: "ann@example.org"}},
		IMAP: imapjmap.Server{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: imapjmap.None, Auth: auth},
		SMTP: imapjmap.Server{Host: "127.0.0.1", Port: 9, Security: imapjmap.None, Auth: auth}}, &imapjmap.MemoryBlobs{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	// Native: no mail policy to ask the database about.
	a := MailAccount{ID: 1, Kind: KindIMAP, Username: "ann@example.org", Native: true}
	s := &Service{conns: map[int64]*connEntry{1: {conn: c, account: a}}}
	call := func(name string, args map[string]any, out any) {
		t.Helper()
		r, _, err := s.run(t.Context(), a, jmap.Call(name, args, "x"))
		if err == nil {
			err = r.Get("x", out)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var folders struct{ List []jmap.Mailbox }
	call("Mailbox/get", map[string]any{}, &folders)
	id := map[string]string{}
	for _, m := range folders.List {
		id[strings.ToLower(m.Name)] = m.ID
	}
	var made, moved jmap.SetResult
	call("Email/set", map[string]any{"create": map[string]any{"m": map[string]any{"mailboxIds": map[string]bool{id["inbox"]: true}, "subject": "Later",
		"from": []jmap.Address{{Email: "bob@example.net"}}, "bodyValues": map[string]any{"t": map[string]string{"value": "Hi"}},
		"textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}}}, &made)
	old := made.CreatedID("m")
	names, err := s.messageIDs(t.Context(), a, []string{old})
	if err != nil || len(names) != 1 {
		t.Fatalf("the message's own name: %v, %v", names, err)
	}
	call("Email/set", map[string]any{"update": map[string]any{old: map[string]any{"mailboxIds/" + id["inbox"]: nil, "mailboxIds/" + id["snoozed"]: true}}}, &moved)
	if moved.Err() != nil {
		t.Fatal(moved.Err())
	}
	if lost, err := s.snoozed(t.Context(), a, jobPayload{EmailIDs: []string{old}, SnoozedID: id["snoozed"]}); err != nil || len(lost) != 0 {
		t.Fatalf("the old id still names the moved message: %v, %v", lost, err)
	}
	here, err := s.snoozed(t.Context(), a, jobPayload{EmailIDs: []string{old}, MessageIDs: names, SnoozedID: id["snoozed"]})
	if err != nil || len(here) != 1 || here[0].Subject != "Later" {
		t.Fatalf("snoozed: %v, %v", here, err)
	}
}
