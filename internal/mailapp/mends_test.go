package mailapp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/jmap"
	"hearth/internal/jobs"
	"hearth/internal/pim"
	"hearth/internal/secretbox"
)

// An invitation to an event a calendar program stored under a name of its
// own is answered in that event.
func TestAnswerAnEventWithAnyName(t *testing.T) {
	s, a, u := sentTestEnv(t)
	ctx := context.Background()
	a, err := s.accountByID(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	const boss, name = "boss@partner.test", "{u1}:example+org"
	coll, err := s.pim.DefaultCalendar(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.pim.PutObject(ctx, u, coll, name, []byte(ics("", boss, a.Username)), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	s.conns[a.ID] = &connEntry{account: a, conn: &itipServer{from: boss, parts: map[string]string{"invite": ics("REQUEST", boss, a.Username)}}}
	// This mail server has no Sent folder: the answer's mail fails, after
	// the calendar has the answer.
	_, err = s.RespondInvitation(ctx, User{ID: u.ID, Username: u.Username}, a.ID, "invite", "ACCEPTED", 0)
	copies, cerr := s.pim.CopiesOf(ctx, u.ID, "u1@example.org")
	if cerr != nil || len(copies) != 1 || copies[0].URI != name || !strings.Contains(copies[0].Data, "ACCEPTED") {
		t.Fatalf("not answered: %+v %v (%v)", copies, cerr, err)
	}
}

// A renewal goes through though the request that began it was given up:
// the server has ended the old refresh token by then.
func TestRenewalOutlivesItsRequest(t *testing.T) {
	s, a, _ := sentTestEnv(t)
	var err error
	if s.box, err = secretbox.New(make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	ctx, giveUp := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		giveUp()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"a2","refresh_token":"r2","expires_in":3600}`)
	}))
	defer srv.Close()
	s.http = srv.Client()
	sealed, err := s.seal(a.ID, Secret{Refresh: "r1", Access: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE mail_accounts SET auth = 'oauth', secret = $2 WHERE id = $1`, a.ID, sealed); err != nil {
		t.Fatal(err)
	}
	a.Auth, a.settings.OAuth = AuthOAuth, &OAuthClient{ClientID: "c", TokenEndpoint: srv.URL}
	_, _ = s.renew(ctx, a, "a1")
	if sec, err := s.secretOf(context.Background(), a.ID); err != nil || sec.Refresh != "r2" {
		t.Fatalf("the new grant is lost: %q %v", sec.Refresh, err)
	}
}

// The mailbox's own address comes before the person's and any alias.
func TestOwnIdentity(t *testing.T) {
	a, u := MailAccount{Username: "ward@mail.test"}, User{Email: "ada@example.org"}
	list := []jmap.Identity{{Email: "alias@mail.test"}, {Email: "Ada@example.org"}, {Email: "Ward@mail.test"}}
	for n, want := range map[int]string{1: "alias@mail.test", 2: "Ada@example.org", 3: "Ward@mail.test"} {
		if got := ownIdentity(list[:n], a, u); got == nil || got.Email != want {
			t.Errorf("of %d: %+v, not %s", n, got, want)
		}
	}
	if ownIdentity(nil, a, u) != nil {
		t.Error("an identity out of none")
	}
}

// A scheduled mail whose Scheduled folder is gone is told of; one sent
// or taken back in the meantime is not.
func TestScheduledFolderGone(t *testing.T) {
	s, a, _ := sentTestEnv(t)
	due := func(boxes, in, keywords string) error {
		s.conns[a.ID] = &connEntry{account: a, conn: dueServer{body: `{"methodResponses":[["Mailbox/get",{"list":[` + boxes + `{"id":"d","role":"drafts"}]},"m"],
			["Email/get",{"list":[{"id":"e1","mailboxIds":{"` + in + `":true},"keywords":{` + keywords + `}}]},"e"]]}`}}
		return s.sendDue(context.Background(), a, jobPayload{Account: a.ID, EmailID: "e1"})
	}
	if err := due(`{"id":"x","name":"Later"},`, "x", `"$draft":true`); !jobs.IsPermanent(err) {
		t.Errorf("renamed: %v", err)
	}
	if err := due(`{"id":"x","name":"Later"},`, "x", ``); err != nil {
		t.Errorf("sent elsewhere: %v", err)
	}
	if err := due(`{"id":"x","name":"Scheduled"},`, "d", `"$draft":true`); err != nil {
		t.Errorf("taken back: %v", err)
	}
}

// dueServer gives one answer to every request.
type dueServer answering

func (dueServer) Session(context.Context) (*jmap.Session, error) {
	return &jmap.Session{PrimaryAccounts: map[string]string{jmap.CapMail: "j1"}}, nil
}

func (d dueServer) Do(context.Context, []byte) ([]byte, error) { return []byte(d.body), d.err }
