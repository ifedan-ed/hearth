package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"hearth/internal/jmap"
	"hearth/internal/jobs"
	"hearth/internal/pim"
	"hearth/internal/testenv"
)

// Other contacts from mail sent in the past (senthistory.go), on a real
// Postgres with a stand-in for the mail server that records every call
// made to it: what is asked of the server is the proof that no body or
// attachment is ever read. The whole path against a real mail server
// (the watcher queues it, the job runs) is httpapi's TestMailSentHistory.

// sentServer is a mail server as the reading sees it: mailboxes, the
// messages in them newest first, and a record of every call.
type sentServer struct {
	t    *testing.T
	mu   sync.Mutex
	mail map[string][]jmap.Email // by mailbox id, newest first
	// calls is every method call made, in order.
	calls []jmap.Invocation
	// gone answers the next anchored query "anchorNotFound", once.
	gone bool
}

func (f *sentServer) Session(context.Context) (*jmap.Session, error) {
	return &jmap.Session{PrimaryAccounts: map[string]string{jmap.CapMail: "j1"}}, nil
}

func (f *sentServer) Upload(context.Context, string, string, io.Reader) (jmap.Blob, error) {
	f.t.Error("the reading uploaded a blob")
	return jmap.Blob{}, errors.New("no uploads")
}

func (f *sentServer) Download(context.Context, string, string) (io.ReadCloser, string, error) {
	f.t.Error("the reading downloaded a blob (a body or an attachment)")
	return nil, "", errors.New("no downloads")
}

func (f *sentServer) Watch(context.Context, []string, func(jmap.StateChange)) error {
	return jmap.ErrNoPush
}

func (f *sentServer) Close() error { return nil }

func (f *sentServer) Do(_ context.Context, request []byte) ([]byte, error) {
	var req jmap.Request
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out jmap.Response
	var ids []string // the last query's, for the get's back-reference
	for _, c := range req.MethodCalls {
		f.calls = append(f.calls, c)
		switch c.Name {
		case "Mailbox/get":
			out.MethodResponses = append(out.MethodResponses, jmap.Call(c.Name, map[string]any{"list": []jmap.Mailbox{
				{ID: "in", Role: "inbox"}, {ID: "out", Role: "sent"}, {ID: "old", Name: "Old sent"}}}, c.ID))
		case "Email/query":
			var q struct {
				Filter struct {
					InMailbox string `json:"inMailbox"`
				} `json:"filter"`
				Limit        int    `json:"limit"`
				Anchor       string `json:"anchor"`
				AnchorOffset int    `json:"anchorOffset"`
			}
			_ = json.Unmarshal(c.Args, &q)
			all, start := f.mail[q.Filter.InMailbox], 0
			ids = nil
			if q.Anchor != "" {
				at := slices.IndexFunc(all, func(e jmap.Email) bool { return e.ID == q.Anchor })
				if at < 0 || f.gone {
					f.gone = false
					out.MethodResponses = append(out.MethodResponses, jmap.Call("error", jmap.MethodError{Type: "anchorNotFound"}, c.ID))
					continue
				}
				start = at + q.AnchorOffset
			}
			for _, e := range all[min(start, len(all)):min(start+q.Limit, len(all))] {
				ids = append(ids, e.ID)
			}
			out.MethodResponses = append(out.MethodResponses, jmap.Call(c.Name, map[string]any{"ids": append([]string{}, ids...)}, c.ID))
		case "Email/get":
			list := []jmap.Email{}
			for _, box := range f.mail {
				for _, e := range box {
					if slices.Contains(ids, e.ID) {
						list = append(list, e)
					}
				}
			}
			out.MethodResponses = append(out.MethodResponses, jmap.Call(c.Name, map[string]any{"list": list}, c.ID))
		default:
			f.t.Errorf("the reading called %s", c.Name)
		}
	}
	return json.Marshal(out)
}

// taken empties the record of calls and returns it.
func (f *sentServer) taken() []jmap.Invocation {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

// sentTestEnv is a service on the test database with one person (Ada,
// ada@example.org) and one mailbox of hers (ada@mail.test).
func sentTestEnv(t *testing.T) (*Service, MailAccount, pim.User) {
	t.Helper()
	pool, kvc := testenv.Postgres(t), testenv.Valkey(t)
	ctx := context.Background()
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	s := New(Deps{Pool: pool, KV: kvc, PIM: p, Log: slog.Default()})
	var uid, acct int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, display_name, password_hash, webauthn_handle)
		VALUES ('ada', 'ada@example.org', 'Ada', 'x', sha256('ada'::bytea)) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
		VALUES ($1, 'jmap', 'password', 'https://mail.test', 'ada@mail.test', '\x00', true) RETURNING id`, uid).Scan(&acct); err != nil {
		t.Fatal(err)
	}
	return s, MailAccount{ID: acct, Username: "ada@mail.test", userID: uid}, pim.User{ID: uid, Username: "ada"}
}

// sentMsg is a message as the server holds it: with a subject, a preview
// and a body part, none of which the reading may ask for.
func sentMsg(id string, sent time.Time, to ...jmap.Address) jmap.Email {
	return jmap.Email{ID: id, To: to, SentAt: sent.UTC().Format(time.RFC3339), ReceivedAt: sent.UTC().Format(time.RFC3339),
		Subject: "Private subject " + id, Preview: "Private text " + id,
		TextBody: []jmap.BodyPart{{PartID: "1", BlobID: "blob-" + id, Type: "text/plain"}}}
}

// othersNow is the person's Other contacts as "address|name|uses|date".
func othersNow(t *testing.T, s *Service, uid int64) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `SELECT email, name, uses, last_used FROM mail_other_contacts WHERE user_id = $1 ORDER BY email`, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var email, name string
		var uses int
		var at time.Time
		if err := rows.Scan(&email, &name, &uses, &at); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s|%s|%d|%s", email, name, uses, at.UTC().Format("2006-01-02")))
	}
	return out
}

func TestSentHistoryReadsOnlyRecipients(t *testing.T) {
	s, a, ada := sentTestEnv(t)
	ctx := context.Background()
	day := func(d string) time.Time {
		at, err := time.Parse("2006-01-02", d)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	// A contact of Ada's, a member of the directory and someone kept
	// already (written to three times since the watcher began).
	books, err := s.pim.Collections(ctx, ada, pim.KindAddressBook)
	if err != nil || len(books) == 0 {
		t.Fatalf("address books: %v %v", books, err)
	}
	card := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:cy\r\nFN:Cy Card\r\nEMAIL:cy@cards.example\r\nEND:VCARD\r\n"
	if _, _, err := s.pim.PutObject(ctx, ada, books[0], "cy.vcf", []byte(card), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO users (username, email, display_name, password_hash, webauthn_handle)
		VALUES ('bob', 'bob@corp.example', 'Bob', 'x', sha256('bob'::bytea))`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO mail_other_contacts (user_id, email, name, uses, last_used)
		VALUES ($1, 'kept@example.net', '', 3, '2026-12-08')`, a.userID); err != nil {
		t.Fatal(err)
	}

	f := &sentServer{t: t, mail: map[string][]jmap.Email{
		// Mail received, and sent mail filed elsewhere: never read.
		"in":  {{ID: "i1", From: []jmap.Address{{Email: "stranger@example.net"}}, To: []jmap.Address{{Email: "inbox-only@example.net"}}, ReceivedAt: "2026-10-01T10:00:00Z"}},
		"old": {sentMsg("o1", day("2026-01-01"), jmap.Address{Email: "filed@example.net"})},
		"out": {
			sentMsg("s5", day("2026-10-29"), jmap.Address{Name: "Tess Told", Email: "Tess.Told@Example.net"}, jmap.Address{Email: "ada@mail.test"}, jmap.Address{Email: "ADA@example.org"}),
			sentMsg("s4", day("2026-09-10"), jmap.Address{Email: "cy@cards.example"}, jmap.Address{Email: "bob@corp.example"}, jmap.Address{Name: "Kept Person", Email: "kept@example.net"}),
			sentMsg("s3", day("2026-08-01"), jmap.Address{Email: "not an address"}, jmap.Address{Name: "lee@example.com", Email: "lee@example.com"}),
			sentMsg("s2", day("2026-03-05"), jmap.Address{Name: "T. Told", Email: "tess.told@example.net"}),
			sentMsg("s1", day("2025-12-24"), jmap.Address{Name: "Lee Old", Email: "LEE@example.com"}),
		},
	}}
	f.mail["out"][0].Cc = []jmap.Address{{Name: "Cee Cee", Email: "cc@example.net"}}
	f.mail["out"][0].Bcc = []jmap.Address{{Name: "Bee", Email: "bcc@example.net"}}

	done, err := s.readSentHistory(ctx, a, f, "j1", time.Now().Add(time.Minute))
	if err != nil || !done {
		t.Fatalf("reading: done %v, %v", done, err)
	}

	// What was asked of the mail server: the folders' ids and roles, the
	// Sent folder's messages, and of each only recipients and dates.
	asked := f.taken()
	if len(asked) != 3 {
		t.Fatalf("%d calls for a folder of one page, want 3", len(asked))
	}
	for _, c := range asked {
		var args map[string]any
		if err := json.Unmarshal(c.Args, &args); err != nil {
			t.Fatal(err)
		}
		switch c.Name {
		case "Mailbox/get":
			if !reflect.DeepEqual(args["properties"], []any{"id", "role"}) {
				t.Errorf("Mailbox/get asked for %v", args["properties"])
			}
		case "Email/query":
			if !reflect.DeepEqual(args["filter"], map[string]any{"inMailbox": "out"}) {
				t.Errorf("Email/query looked in %v, not only the Sent folder", args["filter"])
			}
		case "Email/get":
			if !reflect.DeepEqual(args["properties"], []any{"id", "to", "cc", "bcc", "sentAt", "receivedAt"}) {
				t.Errorf("Email/get asked for %v", args["properties"])
			}
			// A body is asked for through further arguments
			// (bodyProperties, fetchTextBodyValues and the like).
			for k := range args {
				if !slices.Contains([]string{"accountId", "#ids", "properties"}, k) {
					t.Errorf("Email/get carried %q", k)
				}
			}
		default:
			t.Errorf("called %s", c.Name)
		}
	}

	// Who is kept: the people written to from Sent, each once, with the
	// name and date of the latest message; not Ada herself, her contact,
	// the member, what is no address, mail received or filed elsewhere.
	// The one kept already is neither counted again nor moved down, and
	// gets the name she lacked.
	want := []string{
		"bcc@example.net|Bee|1|2026-10-29",
		"cc@example.net|Cee Cee|1|2026-10-29",
		"kept@example.net|Kept Person|3|2026-12-08",
		"lee@example.com|Lee Old|1|2026-08-01",
		"tess.told@example.net|Tess Told|1|2026-10-29",
	}
	if got := othersNow(t, s, a.userID); !slices.Equal(got, want) {
		t.Fatalf("kept:\n%v\nwant:\n%v", got, want)
	}

	// Done: the job run again asks the mail server nothing.
	if done, err := s.readSentHistory(ctx, a, f, "j1", time.Now().Add(time.Minute)); err != nil || !done {
		t.Fatalf("second run: %v %v", done, err)
	}
	if calls := f.taken(); len(calls) != 0 {
		t.Fatalf("a finished mailbox was read again: %d calls", len(calls))
	}
	// And the whole folder read a second time changes nothing.
	if _, err := s.pool.Exec(ctx, `DELETE FROM mail_sent_history`); err != nil {
		t.Fatal(err)
	}
	if done, err := s.readSentHistory(ctx, a, f, "j1", time.Now().Add(time.Minute)); err != nil || !done {
		t.Fatalf("read again: %v %v", done, err)
	}
	if got := othersNow(t, s, a.userID); !slices.Equal(got, want) {
		t.Fatalf("after reading twice:\n%v\nwant:\n%v", got, want)
	}

	// Suggested by recency: Tess (October) before Lee (August), after the
	// one written to three times, as mail sent from now on ranks.
	hits, err := s.otherHits(ctx, User{ID: a.userID}, "e", 10)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, h := range hits {
		order = append(order, h.Email)
	}
	if !slices.Equal(order, []string{"kept@example.net", "bcc@example.net", "cc@example.net", "tess.told@example.net", "lee@example.com"}) {
		t.Fatalf("ranking: %v", order)
	}
}

// A large folder is read a page a time and goes on from where it stopped:
// after a turn that ended (a deploy, the lane's turn), after the place
// was deleted, and never while Other contacts are switched off.
func TestSentHistoryResumes(t *testing.T) {
	s, a, _ := sentTestEnv(t)
	ctx := context.Background()
	const n = 2*sentHistoryPage + 30
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f := &sentServer{t: t, mail: map[string][]jmap.Email{}}
	for i := n - 1; i >= 0; i-- { // newest first
		f.mail["out"] = append(f.mail["out"], sentMsg(fmt.Sprintf("m%03d", i), base.Add(time.Duration(i)*time.Hour),
			jmap.Address{Email: fmt.Sprintf("p%03d@example.net", i)}, jmap.Address{Email: "everyone@example.net"}))
	}
	anchors := func() []string {
		var out []string
		for _, c := range f.taken() {
			if c.Name == "Email/query" {
				var q struct{ Anchor string }
				_ = json.Unmarshal(c.Args, &q)
				out = append(out, q.Anchor)
			}
		}
		return out
	}
	var messages int
	var isDone bool
	state := func() {
		t.Helper()
		if err := s.pool.QueryRow(ctx, `SELECT messages, done_at IS NOT NULL FROM mail_sent_history WHERE account_id = $1`, a.ID).Scan(&messages, &isDone); err != nil {
			t.Fatal(err)
		}
	}

	// Switched off: nothing asked, nothing kept, nothing marked.
	if err := s.SetOtherContacts(ctx, User{ID: a.userID}, false); err != nil {
		t.Fatal(err)
	}
	if done, err := s.readSentHistory(ctx, a, f, "j1", time.Now().Add(time.Minute)); err != nil || !done {
		t.Fatalf("switched off: %v %v", done, err)
	}
	var rows int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM mail_sent_history`).Scan(&rows); err != nil || rows != 0 || len(f.taken()) != 0 {
		t.Fatalf("switched off, yet read or marked: %d rows, %v", rows, err)
	}
	if err := s.SetOtherContacts(ctx, User{ID: a.userID}, true); err != nil {
		t.Fatal(err)
	}

	// A turn that is over after its first page: one page, the place kept.
	done, err := s.readSentHistory(ctx, a, f, "j1", time.Now())
	if err != nil || done {
		t.Fatalf("first turn: done %v, %v", done, err)
	}
	if got := anchors(); !slices.Equal(got, []string{""}) {
		t.Fatalf("first turn's pages: %v", got)
	}
	if state(); messages != sentHistoryPage || isDone {
		t.Fatalf("after one page: %d, done %v", messages, isDone)
	}
	// The place deleted meanwhile: from the top at the next turn, and
	// nobody counted twice for it.
	f.gone = true
	if done, err := s.readSentHistory(ctx, a, f, "j1", time.Now().Add(time.Minute)); err != nil || done {
		t.Fatalf("place gone: done %v, %v", done, err)
	}
	f.taken()
	// The next turn reads it all, each page starting after the last.
	if done, err := s.readSentHistory(ctx, a, f, "j1", time.Now().Add(time.Minute)); err != nil || !done {
		t.Fatalf("last turn: done %v, %v", done, err)
	}
	want := []string{"", fmt.Sprintf("m%03d", n-sentHistoryPage), fmt.Sprintf("m%03d", n-2*sentHistoryPage)}
	if got := anchors(); !slices.Equal(got, want) {
		t.Fatalf("last turn's pages: %v, want %v", got, want)
	}
	if state(); messages != n || !isDone {
		t.Fatalf("at the end: %d of %d, done %v", messages, n, isDone)
	}
	got := othersNow(t, s, a.userID)
	if len(got) != n+1 {
		t.Fatalf("%d people kept, want %d", len(got), n+1)
	}
	sort.Strings(got)
	// The one on every message: once, with the newest message's date.
	if want := "everyone@example.net||1|" + base.Add((n-1)*time.Hour).Format("2006-01-02"); got[0] != want {
		t.Fatalf("everyone: %s, want %s", got[0], want)
	}
}

// The reading is queued for a mailbox that has not had it, once, and
// never again for one that has: what the watcher does for every mailbox
// it starts to follow, one connected later included.
func TestSentHistoryQueuedOnce(t *testing.T) {
	s, a, _ := sentTestEnv(t)
	ctx := context.Background()
	s.jobs = jobs.New(s.pool, slog.Default(), 1)
	s.RegisterJobs()
	key := jobKey(a.ID, jobSentHistory, "")
	waiting := func() int {
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND key = $2 AND lane = $3 AND priority = $4`,
			jobSentHistory, key, sentHistoryLane, jobs.PriorityNormal).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	s.queueSentHistory(ctx, a.ID)
	s.queueSentHistory(ctx, a.ID)
	if n := waiting(); n != 1 {
		t.Fatalf("%d jobs for one mailbox", n)
	}
	// A mailbox connected later.
	var later int64
	if err := s.pool.QueryRow(ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret)
		VALUES ($1, 'jmap', 'password', 'https://mail.test', 'ada@later.test', '\x00') RETURNING id`, a.userID).Scan(&later); err != nil {
		t.Fatal(err)
	}
	s.queueSentHistory(ctx, later)
	if ok, err := s.jobs.Queued(ctx, jobSentHistory, jobKey(later, jobSentHistory, "")); err != nil || !ok {
		t.Fatalf("a mailbox connected later was not queued: %v %v", ok, err)
	}
	// Read: never queued again.
	if _, err := s.pool.Exec(ctx, `DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}
	if done, err := s.readSentHistory(ctx, a, &sentServer{t: t, mail: map[string][]jmap.Email{}}, "j1", time.Now().Add(time.Minute)); err != nil || !done {
		t.Fatalf("reading an empty folder: %v %v", done, err)
	}
	s.queueSentHistory(ctx, a.ID)
	if n := waiting(); n != 0 {
		t.Fatal("a mailbox already read was queued again")
	}
	// Switching Other contacts off and on reads it again.
	if err := s.SetOtherContacts(ctx, User{ID: a.userID}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOtherContacts(ctx, User{ID: a.userID}, true); err != nil {
		t.Fatal(err)
	}
	if n := waiting(); n != 1 {
		t.Fatalf("switched on again: %d jobs", n)
	}
}
