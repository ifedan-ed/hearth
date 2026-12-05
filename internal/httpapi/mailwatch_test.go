package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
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
		case name == "Email/changes":
			var since int
			_, _ = fmt.Sscanf(args["sinceState"].(string), "s%d", &since)
			for i := since; i < len(f.emails); i++ {
				created = append(created, f.emails[i]["id"].(string))
			}
			out = append(out, []any{name, map[string]any{"accountId": "A", "oldState": args["sinceState"], "newState": state,
				"hasMoreChanges": false, "created": created, "updated": []any{}, "destroyed": []any{}}, id})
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
func (f *pushJMAP) arrive(subject string, refuse int) {
	f.mu.Lock()
	f.state++
	f.refuse = refuse
	f.emails = append(f.emails, map[string]any{"id": fmt.Sprintf("e%d", f.state), "threadId": fmt.Sprintf("t%d", f.state),
		"mailboxIds": map[string]bool{"in": true}, "keywords": map[string]bool{},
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
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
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
