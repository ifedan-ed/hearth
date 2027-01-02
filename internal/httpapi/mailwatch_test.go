package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/events"
)

// pushJMAP is a JMAP server small enough to steer: one mailbox, an inbox,
// mail added by the test, a push stream the test writes state changes
// to, and refusals of the watcher's checks on demand. Refusals answer as
// Hearth Mail does when a mailbox has too many requests at once (HTTP 429
// with a "limit" problem document), the refusal the end-to-end runs met.
type pushJMAP struct {
	srv *httptest.Server

	mu     sync.Mutex
	state  int
	emails []map[string]any // in the order they arrived; index+1 = the state that made them
	refuse int              // the next n watcher checks are refused
	primed bool             // the watcher took its starting state
	pushes []chan string    // the open push streams
	unread bool             // the next reading of new messages fails on its own
	forget bool             // no state is known any more: Email/changes cannot answer
}

func newPushJMAP(t *testing.T) *pushJMAP {
	f := &pushJMAP{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *pushJMAP) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/.well-known/jmap":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"capabilities":    map[string]any{"urn:ietf:params:jmap:core": map[string]any{}, "urn:ietf:params:jmap:mail": map[string]any{}},
			"accounts":        map[string]any{"A": map[string]any{"name": "pat@example.org", "isPersonal": true}},
			"primaryAccounts": map[string]any{"urn:ietf:params:jmap:mail": "A"},
			"username":        "pat@example.org",
			"apiUrl":          "/api", "downloadUrl": "/download/{accountId}/{blobId}/{name}?type={type}", "uploadUrl": "/upload/{accountId}",
			"eventSourceUrl": "/events?types={types}&closeafter={closeafter}&ping={ping}",
			"state":          "s",
		})
	case "/events":
		f.stream(w, r)
	case "/api":
		f.api(w, r)
	case "/upload/A":
		n, _ := io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"accountId": "A", "blobId": "b", "type": r.Header.Get("Content-Type"), "size": n})
	case "/download/A/cut/blob":
		// A connection that breaks: less than was announced.
		w.Header().Set("Content-Length", "100000")
		_, _ = w.Write(make([]byte, 50000))
	default:
		http.NotFound(w, r)
	}
}

// stream is the push stream: whatever the test pushes, until the watcher
// hangs up.
func (f *pushJMAP) stream(w http.ResponseWriter, r *http.Request) {
	ch := make(chan string, 8)
	f.mu.Lock()
	f.pushes = append(f.pushes, ch)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			_, _ = fmt.Fprintf(w, "event: state\ndata: %s\n\n", msg)
			w.(http.Flusher).Flush()
		}
	}
}

func (f *pushJMAP) api(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MethodCalls [][3]json.RawMessage `json:"methodCalls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	names := map[string]bool{}
	for _, c := range req.MethodCalls {
		var name string
		_ = json.Unmarshal(c[0], &name)
		names[name] = true
	}
	// The watcher's check after its first: the mailboxes and the changes
	// since its last state, in one request.
	if f.refuse > 0 && names["Mailbox/get"] && names["Email/changes"] {
		f.refuse--
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"type":"urn:ietf:params:jmap:error:limit","limit":"maxConcurrentRequests","status":429,"detail":"The request exceeds the maximum number of concurrent requests."}`))
		return
	}
	state := fmt.Sprintf("s%d", f.state)
	unread := len(f.emails)
	var out []any
	var created []string
	for _, c := range req.MethodCalls {
		var name, id string
		var args map[string]any
		_ = json.Unmarshal(c[0], &name)
		_ = json.Unmarshal(c[1], &args)
		_ = json.Unmarshal(c[2], &id)
		switch {
		case name == "Mailbox/get":
			out = append(out, []any{name, map[string]any{"accountId": "A", "state": "m", "notFound": []any{},
				"list": []any{map[string]any{"id": "in", "name": "Inbox", "role": "inbox", "unreadEmails": unread, "totalEmails": unread}}}, id})
		case name == "Identity/get":
			out = append(out, []any{name, map[string]any{"accountId": "A", "state": "i", "notFound": []any{},
				"list": []any{map[string]any{"id": "me", "email": "pat@example.org"}}}, id})
		case name == "Email/changes" && f.forget:
			out = append(out, []any{"error", map[string]any{"type": "cannotCalculateChanges"}, id})
		case name == "Email/query":
			// The Inbox from a date on, oldest first, in pages of two.
			after, _ := args["filter"].(map[string]any)["after"].(string)
			pos, _ := args["position"].(float64)
			created = []string{}
			for _, e := range f.emails {
				if at, _ := e["receivedAt"].(string); at >= after {
					created = append(created, e["id"].(string))
				}
			}
			created = created[min(int(pos), len(created)):]
			created = created[:min(2, len(created))]
			out = append(out, []any{name, map[string]any{"accountId": "A", "queryState": state, "canCalculateChanges": false, "position": pos, "ids": created}, id})
		case name == "Email/changes":
			var since int
			_, _ = fmt.Sscanf(args["sinceState"].(string), "s%d", &since)
			for i := since; i < len(f.emails); i++ {
				created = append(created, f.emails[i]["id"].(string))
			}
			out = append(out, []any{name, map[string]any{"accountId": "A", "oldState": args["sinceState"], "newState": state,
				"hasMoreChanges": false, "created": created, "updated": []any{}, "destroyed": []any{}}, id})
		case id == "n" && f.unread:
			f.unread = false
			out = append(out, []any{"error", map[string]any{"type": "serverFail"}, id})
		case name == "Email/get" && args["#ids"] != nil:
			// The back-reference to Email/changes' created ids.
			var list []any
			for _, e := range f.emails {
				for _, c := range created {
					if e["id"] == c {
						list = append(list, e)
					}
				}
			}
			out = append(out, []any{name, map[string]any{"accountId": "A", "state": state, "list": list, "notFound": []any{}}, id})
		case name == "Email/get":
			if ids, _ := args["ids"].([]any); len(ids) == 0 && !f.primed {
				f.primed = true
			}
			out = append(out, []any{name, map[string]any{"accountId": "A", "state": state, "list": []any{}, "notFound": []any{}}, id})
		default:
			out = append(out, []any{"error", map[string]any{"type": "unknownMethod"}, id})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": out, "sessionState": "s"})
}

// arrive adds an unread message to the inbox and tells the push streams,
// with the next n watcher checks refused.
func (f *pushJMAP) arrive(subject string, refuse int) { f.arriveAt(subject, refuse, time.Now()) }

// arriveAt is arrive with the time it was received and its keywords.
func (f *pushJMAP) arriveAt(subject string, refuse int, at time.Time, keywords ...string) {
	kws := map[string]bool{}
	for _, k := range keywords {
		kws[k] = true
	}
	f.mu.Lock()
	f.state++
	f.refuse = refuse
	f.emails = append(f.emails, map[string]any{"id": fmt.Sprintf("e%d", f.state), "threadId": fmt.Sprintf("t%d", f.state),
		"mailboxIds": map[string]bool{"in": true}, "keywords": kws, "receivedAt": at.UTC().Format("2006-01-02T15:04:05Z"),
		"from": []any{map[string]any{"name": "Sam Sender", "email": "sam@example.org"}}, "subject": subject, "preview": "Are you there?"})
	msg := fmt.Sprintf(`{"@type":"StateChange","changed":{"A":{"Email":"s%d","Mailbox":"m%d"}}}`, f.state, f.state)
	pushes := f.pushes
	f.mu.Unlock()
	for _, ch := range pushes {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (f *pushJMAP) ready() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.primed && len(f.pushes) > 0
}

func (f *pushJMAP) refusalsLeft() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refuse
}

// TestMailWatcherRetriesARefusedCheck: new mail is announced on the event
// stream (mail.new, mail.unread) even when the mail server refuses the
// check that follows its push, here twice in a row. The push tells of a
// change once; before the retry, the refused check was the last word
// until some other change in the mailbox, so the person on another screen
// was never told (web/e2e/mail.spec.ts, "new mail on another screen",
// failed this way whenever the test mailbox had too many requests at
// once).
func TestMailWatcherRetriesARefusedCheck(t *testing.T) {
	f := newPushJMAP(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.app.Mail.Run(ctx)

	pat := e.user("pat", false, "user")
	c := e.client()
	must(t, c.signin("pat", pw), 200)
	acct := int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": f.srv.URL, "username": "pat@example.org", "secret": "secret", "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	eventually(t, "the watcher following the mailbox", 10*time.Second, f.ready)

	sub := e.app.Hub.Subscribe(pat.ID, "")
	defer e.app.Hub.Unsubscribe(sub)
	started := time.Now()
	f.arrive("Ping while elsewhere", 2)
	var newMail, unread bool
	eventually(t, "mail.new and mail.unread after two refused checks", 15*time.Second, func() bool {
		for {
			select {
			case ev := <-sub.C:
				if ev.Type == "mail.new" && strings.Contains(string(ev.Data), "Ping while elsewhere") {
					newMail = true
				}
				if ev.Type == "mail.unread" && strings.Contains(string(ev.Data), fmt.Sprintf(`"account":%d,"unread":1`, acct)) {
					unread = true
				}
			default:
				return newMail && unread
			}
		}
	})
	if n := f.refusalsLeft(); n != 0 {
		t.Fatalf("the refusals were not met: %d left", n)
	}
	t.Logf("new mail announced %v after its push, past two refused checks", time.Since(started).Round(time.Millisecond))
}

// TestMailWatcherReadsNewMailAgain: when the server tells that mail came
// but fails to hand it over, the watcher keeps its place and the mail is
// announced by the next check.
func TestMailWatcherReadsNewMailAgain(t *testing.T) {
	f := newPushJMAP(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.app.Mail.Run(ctx)
	pat := e.user("pat", false, "user")
	c := e.client()
	must(t, c.signin("pat", pw), 200)
	must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": f.srv.URL, "username": "pat@example.org", "secret": "secret", "auth": "password"}), 201)
	eventually(t, "the watcher following the mailbox", 10*time.Second, f.ready)
	sub := e.app.Hub.Subscribe(pat.ID, "")
	defer e.app.Hub.Unsubscribe(sub)
	f.mu.Lock()
	f.unread = true
	f.mu.Unlock()
	f.arrive("Not lost", 0)
	eventually(t, "mail.new after a failed reading", 15*time.Second, func() bool {
		for {
			select {
			case ev := <-sub.C:
				if ev.Type == "mail.new" && strings.Contains(string(ev.Data), "Not lost") {
					return true
				}
			default:
				return false
			}
		}
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unread {
		t.Fatal("the failure was not met")
	}
}

// TestMailWatcherCatchesUp: mail that arrives while nobody watches the
// mailbox is acted on when somebody does again. The last day's is
// announced, a week's is not; an invitation is taken up however old. So
// too when the mail server no longer knows the state the watcher stopped
// at (as for every IMAP mailbox after a restart), and nothing is told
// twice.
func TestMailWatcherCatchesUp(t *testing.T) {
	f := newPushJMAP(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	// watch runs the watcher until stop, which waits for its end.
	watch := func() (stop func()) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { e.app.Mail.Run(ctx); close(done) }()
		return func() { cancel(); <-done }
	}
	stop := watch()
	pat := e.user("pat", false, "user")
	c := e.client()
	must(t, c.signin("pat", pw), 200)
	acct := int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": f.srv.URL, "username": "pat@example.org", "secret": "secret", "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	eventually(t, "the watcher following the mailbox", 10*time.Second, f.ready)

	sub := e.app.Hub.Subscribe(pat.ID, "")
	defer e.app.Hub.Unsubscribe(sub)
	told := map[string]int{}
	hear := func(ev events.Event) {
		if ev.Type != "mail.new" {
			return
		}
		var got struct {
			Emails []struct{ Subject string }
		}
		if err := json.Unmarshal(ev.Data, &got); err != nil {
			t.Fatal(err)
		}
		for _, m := range got.Emails {
			told[m.Subject]++
		}
	}
	announced := func(subject string) {
		t.Helper()
		eventually(t, subject+" announced", 15*time.Second, func() bool {
			for {
				select {
				case ev := <-sub.C:
					hear(ev)
				default:
					return told[subject] > 0
				}
			}
		})
	}
	// alone puts a message in a second of its own: dates are told to the
	// second, and the watcher's place is the newest one's.
	alone := func(subject string) {
		time.Sleep(1100 * time.Millisecond)
		f.arrive(subject, 0)
		announced(subject)
		time.Sleep(1100 * time.Millisecond)
	}
	alone("While watched")

	for _, lost := range []bool{false, true} {
		name := map[bool]string{false: "state known", true: "state lost"}[lost]
		// The check that announced it also kept its place.
		eventually(t, "the watcher's place kept", 5*time.Second, func() bool {
			var id string
			_ = e.app.Pool.QueryRow(context.Background(), `SELECT newest_id FROM mail_watch WHERE account_id = $1`, acct).Scan(&id)
			f.mu.Lock()
			defer f.mu.Unlock()
			return id == fmt.Sprintf("e%d", f.state)
		})
		stop()
		now := time.Now()
		if !lost { // by state the server tells of mail of any date
			f.arriveAt("A week old, "+name, 0, now.Add(-7*24*time.Hour), "$itip")
		}
		f.arriveAt("Invitation, "+name, 0, now, "$itip")
		f.arriveAt("Second, "+name, 0, now)
		f.arriveAt("Newest, "+name, 0, now)
		f.mu.Lock()
		f.forget = lost
		f.mu.Unlock()
		stop = watch()
		for _, s := range []string{"Invitation, ", "Second, ", "Newest, "} {
			announced(s + name)
		}
		f.mu.Lock()
		f.forget = false
		f.mu.Unlock()
		alone("After, " + name) // the watcher goes on from where it caught up
	}
	defer func() { stop() }()
	for subject, n := range told {
		if n != 1 || strings.HasPrefix(subject, "A week old") {
			t.Errorf("%q announced %d times", subject, n)
		}
	}
	var invitations int
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = 'mail.itip'`).Scan(&invitations); err != nil {
		t.Fatal(err)
	}
	if invitations != 3 {
		t.Errorf("%d invitations taken up, want 3 (the week-old one too)", invitations)
	}
}
