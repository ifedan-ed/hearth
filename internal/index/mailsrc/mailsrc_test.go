package mailsrc

// The mail source against a real Postgres and Qdrant, a made-up JMAP
// server and a made-up model (fakes_test.go), with the real job runner:
// mailboxes are read, messages found by words and by meaning as their
// owner and by nobody else, changes followed, and a mailbox switched off
// or removed gone at once. The search and similar cases are the ones the
// separate mail index it replaced was held to (parity).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/index"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// noReader reads a .doc as the text it is: a message hands its text over,
// and its files need a reader.
type noReader struct{}

func (noReader) Supported(name, _ string) bool { return strings.HasSuffix(name, ".doc") }
func (noReader) Plain(string, string) bool     { return false }
func (noReader) Read(_ context.Context, _, _ string, data []byte) (index.Extracted, error) {
	return index.Extracted{Text: string(data)}, nil
}
func (noReader) Streams(string, string) bool { return false }
func (noReader) ReadStream(context.Context, string, string, index.Seekable, func(context.Context) error, func(int, string) error) (int, error) {
	return 0, errors.New("no reader")
}
func (noReader) PageAlone(context.Context, string, string, index.Seekable, int) ([]byte, int, error) {
	return nil, 0, errors.New("no reader")
}

type rig struct {
	t    *testing.T
	ctx  context.Context
	x    *index.Service
	s    *Source
	q    *store.Queries
	llm  *fakeLiteLLM
	exec func(sql string, args ...any)
	one  func(sql string, args ...any) int
}

// newRig builds the index with the mail source over the given mailboxes
// (account id to its server; accounts 1x belong to the first person, 2x
// to the second) and runs the jobs.
func newRig(t *testing.T, conns map[int64]jmap.Conn) *rig {
	t.Helper()
	qurl, qkey := os.Getenv("TEST_QDRANT_URL"), os.Getenv("TEST_QDRANT_KEY")
	if qurl == "" {
		t.Skip("TEST_QDRANT_URL not set; run scripts/test.sh")
	}
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.DiscardHandler)
	r := &rig{t: t, ctx: ctx, q: store.New(pool), llm: newFakeLiteLLM(t)}
	r.exec = func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	r.one = func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, name := range []string{"ada", "ben"} {
		r.exec(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8')))`, name)
	}
	for id := range conns {
		owner := "ada"
		if id >= 20 {
			owner = "ben"
		}
		r.exec(`INSERT INTO mail_accounts (id, user_id, kind, auth, server, username, secret) OVERRIDING SYSTEM VALUE
			VALUES ($1, (SELECT id FROM users WHERE username = $2), 'jmap', 'token', 'https://mail.example.org', $3, '\x00')`,
			id, owner, "box"+strconv.FormatInt(id, 10)+"@example.org")
	}
	runner := jobs.New(pool, log, 4)
	r.x = index.New(index.Deps{Pool: pool, Jobs: runner, Log: log, Reader: noReader{}, OCR: pictureReader{}, LiteLLMURL: r.llm.srv.URL, LiteLLMKey: "key",
		QdrantURL: qurl, QdrantKey: qkey, Collection: "test_mailsrc"})
	r.s = New(pool, runner, log)
	r.s.SetAccounts(&fakeAccounts{q: r.q, conns: conns})
	r.x.AddSource(r.s)
	r.x.Register()
	set, err := r.x.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The backlog unheld: a test's first pass is a backlog too.
	set.EmbedModel, set.RateDay, set.RateNight = "bge", 100000, 100000
	if _, err := r.x.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = runner.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return r
}

func (r *rig) user(name string) int64 {
	return int64(r.one(`SELECT id FROM users WHERE username = $1`, name))
}

// eventually waits for cond, at most three minutes (a first pass of two
// thousand messages on a loaded machine).
func (r *rig) eventually(what string, cond func() bool) {
	r.t.Helper()
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return
		}
	}
	r.t.Fatalf("never happened: %s", what)
}

// embedded is how many of a mailbox's messages are findable by words
// and by meaning.
func (r *rig) embedded(acct int64) int {
	return r.one(`SELECT count(*) FROM index_docs WHERE scope = $1 AND state = 'ready' AND vec_model = 'bge'`, Scope(acct))
}

func ids(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = Ref(h.AccountID, h.EmailID)
	}
	return out
}

func TestMailInTheOneIndex(t *testing.T) {
	// Two mailboxes of Ada use the same email ids (two servers); Ben has
	// mail with the very same words.
	a, b, c := newFakeMail("A"), newFakeMail("B"), newFakeMail("C")
	a.add("M1", "Invoice for November", "Please find the invoice for November attached, payment within thirty days. Reference QX-4471.")
	a.add("M2", "Lunch on Friday", "Shall we have lunch at the Italian place on Friday?")
	b.add("M1", "Your invoice is overdue", "The invoice payment is overdue, please settle the outstanding amount.")
	b.add("M2", "Holiday photos", "Here are the photos from the beach holiday.")
	c.add("M1", "Invoice for November", "Please find the invoice for November attached, payment within thirty days. Reference QX-4471.")
	r := newRig(t, map[int64]jmap.Conn{11: a, 12: b, 21: c})
	ctx := r.ctx
	ada, ben := r.user("ada"), r.user("ben")
	if err := r.x.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	r.eventually("the first pass", func() bool { return r.embedded(11) == 2 && r.embedded(12) == 2 && r.embedded(21) == 1 })

	// The one search, as the header and the Copilot ask it: a code found
	// by its word, the hit typed, linked and cited as Mail's own tools
	// cite a message.
	res, err := r.x.Search(ctx, index.Viewer{ID: ada}, index.Query{Text: "QX-4471", Match: index.MatchWords})
	if err != nil || len(res.Hits) != 1 {
		t.Fatalf("search: %v %+v", err, res.Hits)
	}
	h := res.Hits[0]
	if h.Kind != "mail" || h.Title != "Invoice for November" || h.Link != "/mail?open=11:M1" || h.Cite != "11:M1" ||
		h.Path != "/box11@example.org/Invoice for November" || len(h.Passages) == 0 {
		t.Fatalf("hit: %+v", h)
	}
	// By a correspondent (the person filter; addresses are lower case).
	if res, _ := r.x.Search(ctx, index.Viewer{ID: ada}, index.Query{Text: "invoice", Person: "ann@example.org", Match: index.MatchWords}); len(res.Hits) != 2 {
		t.Fatalf("by person: %+v", res.Hits)
	}
	if res, _ := r.x.Search(ctx, index.Viewer{ID: ada}, index.Query{Text: "invoice", Person: "nobody@example.org", Match: index.MatchWords}); len(res.Hits) != 0 {
		t.Fatalf("by another person: %+v", res.Hits)
	}
	// Ben finds his own copy and never Ada's.
	res, _ = r.x.Search(ctx, index.Viewer{ID: ben}, index.Query{Text: "invoice November overdue", Limit: 50})
	if len(res.Hits) != 1 || res.Hits[0].Ref != "21:M1" {
		t.Fatalf("ben: %+v", res.Hits)
	}

	// The Mail screen's search by meaning (the old mail index's cases).
	hits, err := r.s.Search(ctx, ada, "overdue invoice payment", []int64{11, 12}, 10)
	if err != nil {
		t.Fatal(err)
	}
	// The two invoices lead; mail with no word in common (similarity
	// nought in the made-up model) may or may not follow.
	if got := ids(hits); len(got) < 2 || got[0] != "12:M1" || got[1] != "11:M1" {
		t.Fatalf("meaning: %v", got)
	}
	if hits, _ := r.s.Search(ctx, ada, "invoice", []int64{11}, 10); len(hits) != 2 || hits[0].AccountID != 11 {
		t.Fatalf("one mailbox: %v", ids(hits))
	}
	if _, err := r.s.Search(ctx, ben, "invoice", []int64{11, 12}, 10); !errors.Is(err, ErrNotOn) {
		t.Fatalf("another person's mailboxes: %v", err)
	}
	if hits, _ := r.s.Search(ctx, ben, "invoice", []int64{11, 21}, 10); len(hits) != 1 || hits[0].AccountID != 21 {
		t.Fatalf("ben by meaning: %v", ids(hits))
	}
	sim, err := r.s.Similar(ctx, ada, 11, "M1", []int64{11, 12}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(sim); len(got) == 0 || got[0] != "12:M1" || slices.Contains(got, "11:M1") {
		t.Fatalf("similar: %v", got)
	}
	if _, err := r.s.Similar(ctx, ada, 11, "nope", []int64{11}, 10); !errors.Is(err, index.ErrNotIndexed) {
		t.Fatalf("similar to an unknown message: %v", err)
	}
	// Ben may not start from Ada's message, even naming his own mailbox.
	if _, err := r.s.Similar(ctx, ben, 11, "M1", []int64{21}, 10); !errors.Is(err, index.ErrNotIndexed) {
		t.Fatalf("similar from another person's message: %v", err)
	}

	// New mail, and the push watcher's nudge.
	a.add("M3", "Invoice reminder", "A reminder about the November invoice.")
	start := time.Now()
	if err := r.s.Changed(ctx, 11); err != nil {
		t.Fatal(err)
	}
	r.eventually("the new mail", func() bool { return r.embedded(11) == 3 })
	t.Logf("a new mail findable %v after Changed", time.Since(start).Round(time.Millisecond))
	// A deleted mail leaves the index.
	a.remove("M2")
	_ = r.s.Changed(ctx, 11)
	r.eventually("the deletion", func() bool { return r.embedded(11) == 2 })
	if res, _ := r.x.Search(ctx, index.Viewer{ID: ada}, index.Query{Text: "lunch Italian", Match: index.MatchWords}); len(res.Hits) != 0 {
		t.Fatalf("a deleted mail is still found: %+v", res.Hits)
	}

	// (The job that read the deletion ends a moment after the index has
	// forgotten the message.)
	r.eventually("the mailbox's job done", func() bool {
		return r.one(`SELECT count(*) FROM mail_index_accounts WHERE account_id = 11 AND state = 'idle'`) == 1
	})
	st, err := r.s.Status(ctx, ada)
	if err != nil || len(st.Accounts) != 2 || !st.Model.OK || !st.Qdrant.OK || st.Error != nil || st.Accounts[0].Total == nil ||
		*st.Accounts[0].Total != 2 || st.Accounts[0].Indexed != 2 || st.Accounts[0].State != "idle" {
		t.Fatalf("status: %v %+v", err, st)
	}

	// The server forgets the state the changes were read from: the
	// mailbox is forgotten whole and read again in the same run.
	listed := a.queries.Load()
	a.mu.Lock()
	a.forget = true
	a.mu.Unlock()
	_ = r.s.Changed(ctx, 11)
	r.eventually("the mailbox read again", func() bool { return a.queries.Load() > listed && r.embedded(11) == 2 })

	// Ada switches the search of her mail off: nothing of hers is found
	// from that moment, before anything is removed, and then it is gone.
	r.exec(`INSERT INTO mail_prefs (user_id, semantic) VALUES ($1, false)`, ada)
	if res, _ := r.x.Search(ctx, index.Viewer{ID: ada}, index.Query{Text: "invoice", Limit: 50}); len(res.Hits) != 0 {
		t.Fatalf("found after switching off: %+v", res.Hits)
	}
	if err := r.s.ForgetUser(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if n := r.one(`SELECT count(*) FROM index_docs WHERE scope IN ('mail:11', 'mail:12')`); n != 0 {
		t.Fatalf("%d documents left after ForgetUser", n)
	}
	// A job still queued for one of her messages writes no row.
	if err := r.x.IndexNow(ctx, Kind, "11:M1"); err != nil {
		t.Fatal(err)
	}
	if n := r.one(`SELECT count(*) FROM index_docs WHERE scope = 'mail:11'`); n != 0 {
		t.Fatal("a message of a switched-off mailbox was indexed")
	}
	// Ben's mailbox removed: the sweep clears it.
	r.exec(`DELETE FROM mail_accounts WHERE id = 21`)
	if err := r.s.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	r.eventually("the removed mailbox cleared", func() bool {
		return r.one(`SELECT count(*) FROM index_docs WHERE scope = 'mail:21'`) == 0 && r.one(`SELECT count(*) FROM mail_index_accounts`) == 0
	})
}

// A mailbox's first pass is listed in pages, and every message arrives
// once: also one that comes while it is listed, which the count of the
// mailbox holds once too. A blank message counts as read.
func TestFirstPassInPages(t *testing.T) {
	a := newFakeMail("A")
	n := pageSize*3 + 7
	for i := range n {
		a.add("M"+strconv.Itoa(i), "Note "+strconv.Itoa(i), "Stock count for bin "+strconv.Itoa(i)+".")
	}
	a.add("blank", "", "")
	a.midway = func() { a.put("late", "Note late", "Stock count for the late bin.") }
	found := n + 1
	n += 2
	r := newRig(t, map[int64]jmap.Conn{11: a})
	start := time.Now()
	if err := r.x.Backfill(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.eventually("every message indexed", func() bool {
		return r.one(`SELECT count(*) FROM index_docs WHERE scope = 'mail:11' AND state = 'ready'`) == found &&
			r.one(`SELECT count(*) FROM mail_index_accounts WHERE account_id = 11 AND state = 'idle'`) == 1
	})
	gets := int(a.gets.Load())
	t.Logf("%d messages listed and indexed in %v; %d Email/get", n, time.Since(start).Round(time.Millisecond), gets)
	if got := r.one(`SELECT total FROM mail_index_accounts WHERE account_id = 11 AND backfill_done`); got != n {
		t.Fatalf("total %d, want %d", got, n)
	}
	if c, err := r.q.IndexScopeCounts(r.ctx, []string{Scope(11)}); err != nil || len(c) != 1 || int(c[0].Ready) != n {
		t.Fatalf("counted as read: %+v %v, want %d", c, err, n)
	}
	// Read in batches (batch.go), the index's second read of each answered
	// from them: one at a time it was 2n+1 requests (615 here), all
	// against the person's limit at the mail server. The bound allows a
	// batch per job running at once (the lane runs two) and the state.
	if limit := 2*((n+readBatch-1)/readBatch) + 4; gets > limit {
		t.Fatalf("%d Email/get for %d messages; at most %d", gets, n, limit)
	}
}

// withGroup is a member's sign-in at a mail server that also lets them
// use a group mailbox: the session lists both accounts, and the group's
// mail is answered like the person's own. asked keeps every account id a
// request named.
type withGroup struct {
	own, group *fakeMail
	mu         sync.Mutex
	asked      map[string]bool
}

func (w *withGroup) Session(ctx context.Context) (*jmap.Session, error) {
	s, err := w.own.Session(ctx)
	if err != nil {
		return nil, err
	}
	mailCap := map[string]json.RawMessage{jmap.CapMail: json.RawMessage(`{}`)}
	s.Accounts = map[string]jmap.Account{
		w.own.acct:   {Name: w.own.username, IsPersonal: true, AccountCapabilities: mailCap},
		w.group.acct: {Name: w.group.username, AccountCapabilities: mailCap},
	}
	return s, nil
}

func (w *withGroup) Do(ctx context.Context, body []byte) ([]byte, error) {
	var req jmap.Request
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	to := w.own
	w.mu.Lock()
	for _, c := range req.MethodCalls {
		var a struct {
			AccountID string `json:"accountId"`
		}
		_ = json.Unmarshal(c.Args, &a)
		w.asked[a.AccountID] = true
		if a.AccountID == w.group.acct {
			to = w.group
		}
	}
	w.mu.Unlock()
	return to.Do(ctx, body)
}

func (w *withGroup) Upload(ctx context.Context, a, t string, r io.Reader) (jmap.Blob, error) {
	return w.own.Upload(ctx, a, t, r)
}
func (w *withGroup) Download(ctx context.Context, a, b string) (io.ReadCloser, string, error) {
	return w.own.Download(ctx, a, b)
}
func (w *withGroup) Watch(ctx context.Context, t []string, f func(jmap.StateChange)) error {
	return w.own.Watch(ctx, t, f)
}
func (w *withGroup) Close() error { return nil }

// TestIndexKeepsToOwnMailbox: a member's sign-in may use a group mailbox
// (the session lists it), and the content index still reads the person's
// own mailbox only: the group's mail is not indexed, not found by words
// or by meaning, and no request ever names the group's account. Whether
// the all-mail search and the Copilot should cover group mailboxes is not
// decided; until it is, this fails if the index starts to.
func TestIndexKeepsToOwnMailbox(t *testing.T) {
	own, group := newFakeMail("A"), newFakeMail("G")
	own.add("M1", "Lunch on Friday", "Shall we have lunch at the Italian place on Friday?")
	group.add("G1", "Order ZK-9902 for the desk", "The desk's order ZK-9902 is ready to collect on Friday.")
	conn := &withGroup{own: own, group: group, asked: map[string]bool{}}
	r := newRig(t, map[int64]jmap.Conn{11: conn})
	ada := r.user("ada")
	if err := r.x.Backfill(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.eventually("the first pass", func() bool { return r.embedded(11) == 1 })
	// A change in the person's own mailbox is followed; the group's never is.
	own.add("M2", "Minutes", "The minutes of Friday's meeting.")
	group.add("G2", "Another order", "Order ZK-9903 for the desk.")
	if err := r.s.Changed(r.ctx, 11); err != nil {
		t.Fatal(err)
	}
	r.eventually("the change", func() bool { return r.embedded(11) == 2 })
	if n := r.one(`SELECT count(*) FROM index_docs WHERE scope = $1`, Scope(11)); n != 2 {
		t.Fatalf("%d documents indexed for the mailbox: the group mailbox's two came in", n)
	}
	for _, q := range []index.Query{{Text: "ZK-9902", Match: index.MatchWords}, {Text: "desk order ready to collect", Limit: 20}} {
		res, err := r.x.Search(r.ctx, index.Viewer{ID: ada}, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range res.Hits {
			if h.Ref == "11:G1" || h.Ref == "11:G2" {
				t.Fatalf("the search found the group mailbox's mail: %+v", h)
			}
		}
	}
	if hits, _ := r.s.Search(r.ctx, ada, "order for the desk", []int64{11}, 10); slices.ContainsFunc(hits, func(h Hit) bool { return h.EmailID == "G1" || h.EmailID == "G2" }) {
		t.Fatalf("Mail's search by meaning found the group mailbox's mail: %v", ids(hits))
	}
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.asked["G"] || !conn.asked["A"] {
		t.Fatalf("the index asked for accounts %v: only the person's own (A)", conn.asked)
	}
}
