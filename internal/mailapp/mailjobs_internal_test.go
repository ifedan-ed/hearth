package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"hearth/internal/events"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
)

// itipServer is a mail server whose Inbox holds invitations: each
// message's id is its calendar part's blob too.
type itipServer struct {
	jmap.Conn
	from  string
	parts map[string]string
}

func (f *itipServer) Session(context.Context) (*jmap.Session, error) {
	return &jmap.Session{PrimaryAccounts: map[string]string{jmap.CapMail: "j1"}}, nil
}

func (f *itipServer) Download(_ context.Context, _, blob string) (io.ReadCloser, string, error) {
	return io.NopCloser(strings.NewReader(f.parts[blob])), "text/calendar", nil
}

func (f *itipServer) Do(_ context.Context, request []byte) ([]byte, error) {
	var req jmap.Request
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	var out jmap.Response
	for _, c := range req.MethodCalls {
		var list any = []jmap.Mailbox{{ID: "in", Role: "inbox"}}
		if c.Name == "Email/get" {
			var args struct{ IDs []string }
			if err := json.Unmarshal(c.Args, &args); err != nil {
				return nil, err
			}
			id := args.IDs[0]
			list = []jmap.Email{{ID: id, MailboxIDs: map[string]bool{"in": true}, From: []jmap.Address{{Email: f.from}},
				Attachments: []jmap.BodyPart{{BlobID: id, Type: "text/calendar"}}}}
		}
		out.MethodResponses = append(out.MethodResponses, jmap.Call(c.Name, map[string]any{"list": list}, c.ID))
	}
	return json.Marshal(out)
}

// A cancellation whose job runs before its invitation's looks once more,
// and then finds the event; one for an event that never came stops there.
func TestCancellationBeforeItsInvitation(t *testing.T) {
	s, a, _ := sentTestEnv(t)
	ctx := context.Background()
	s.jobs = jobs.New(s.pool, slog.Default(), 1)
	s.RegisterJobs()
	a.Native = true
	const boss = "boss@partner.test"
	s.conns[a.ID] = &connEntry{account: a, conn: &itipServer{from: boss, parts: map[string]string{
		"invite": ics("REQUEST", boss, a.Username), "cancel": ics("CANCEL", boss, a.Username)}}}
	if err := s.SetInvitations(ctx, User{ID: a.userID}, InvitationsAlways); err != nil {
		t.Fatal(err)
	}
	again := func() (p jobPayload, n int) {
		t.Helper()
		rows, err := s.pool.Query(ctx, `DELETE FROM jobs WHERE kind = $1 AND run_at > now() + interval '1 minute' RETURNING payload`, jobItip)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for ; rows.Next(); n++ {
			var raw []byte
			if err := rows.Scan(&raw); err != nil || json.Unmarshal(raw, &p) != nil {
				t.Fatal("unreadable job", err)
			}
		}
		return p, n
	}
	first := jobPayload{Account: a.ID, EmailID: "cancel"}
	if err := s.itipArrived(ctx, a, first); err != nil {
		t.Fatal(err)
	}
	second, n := again()
	if n != 1 || second.EmailID != "cancel" {
		t.Fatalf("%d later looks: %+v", n, second)
	}
	// Nothing came: no third look.
	if err := s.itipArrived(ctx, a, second); err != nil {
		t.Fatal(err)
	}
	if _, n := again(); n != 0 {
		t.Fatal("it goes on looking")
	}
	// The invitation came in between: cancelled by the second look.
	if err := s.itipArrived(ctx, a, jobPayload{Account: a.ID, EmailID: "invite"}); err != nil {
		t.Fatal(err)
	}
	if err := s.itipArrived(ctx, a, second); err != nil {
		t.Fatal(err)
	}
	copies, err := s.pim.CopiesOf(ctx, a.userID, "u1@example.org")
	if err != nil || len(copies) != 1 || !strings.Contains(copies[0].Data, "STATUS:CANCELLED") {
		t.Fatalf("the meeting stands: %+v %v", copies, err)
	}
}

// A save rule's job that fails for good tells the person, with a link to
// the message that still has the attachments.
func TestSaveRuleFailureIsTold(t *testing.T) {
	s, a, _ := sentTestEnv(t)
	ctx := context.Background()
	s.notes = notifications.New(s.pool, events.NewHub(s.kv, slog.Default()), nil)
	var rule int64
	if err := s.pool.QueryRow(ctx, `INSERT INTO mail_save_rules (user_id, account_id, sender, folder_id)
		VALUES ($1, $2, 'bills@shop.test', 1) RETURNING id`, a.userID, a.ID).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(jobPayload{Account: a.ID, EmailID: "m7", Rule: rule})
	if err != nil {
		t.Fatal(err)
	}
	s.saveFailed(ctx, raw, errors.New("No space left"))
	var subject, link string
	if err := s.pool.QueryRow(ctx, `SELECT subject, link FROM notifications WHERE user_id = $1`, a.userID).Scan(&subject, &link); err != nil {
		t.Fatal(err)
	}
	if subject != "Attachments from bills@shop.test not saved (No space left)" || !strings.HasSuffix(link, ":m7") {
		t.Fatalf("told %q, %q", subject, link)
	}
}
