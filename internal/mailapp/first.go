package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/jmap"
	"hearth/internal/kv"
)

// The mail screen's first paint needs no request: the page arrives with
// the account list, each account's session, and the inbox of the view
// that was open last (one JMAP request per account, made while the page
// is rendered, in parallel, each given at most firstWait). An account
// that does not answer in time is loaded by the browser right after.

// MailBoot is what the mail screen starts from.
type MailBoot struct {
	Accounts []MailAccount `json:"accounts"`
	// Sessions are the accounts' JMAP sessions as the browser uses them
	// (BrowserSession), by account id.
	Sessions map[string]json.RawMessage `json:"sessions"`
	// FirstScreens are inboxes fetched while the page was made.
	FirstScreens map[string]FirstScreen `json:"firstScreens"`
	// View is the view that was open last: "all", an account id, or "".
	View          string `json:"view"`
	Semantic      bool   `json:"semantic"`
	SemanticOn    bool   `json:"semanticAvailable"`
	LinkThreshold int64  `json:"linkThreshold"`
	IMAP          bool   `json:"imap"`
	Google        bool   `json:"google"`
	Microsoft     bool   `json:"microsoft"`
	// Plain: mail servers without TLS may be added (MAIL_ALLOW_PRIVATE_SERVERS,
	// test setups on one machine only).
	Plain bool `json:"plain"`
	// GroupMailboxes: the other accounts the sessions list are shown as
	// mailboxes (MAIL_GROUP_MAILBOXES; groups.go).
	GroupMailboxes bool `json:"groupMailboxes"`
	// Signatures, every sending address's that has one, and the font and
	// size new mail is written in: the composer needs them at once.
	Signatures  []Signature `json:"signatures"`
	ComposeFont string      `json:"composeFont"`
	ComposeSize int16       `json:"composeSize"`
}

// FirstScreen is an inbox's first page: the responses of Mailbox/get,
// Identity/get and the list calls (query, threads, emails), by call id.
type FirstScreen struct {
	InboxID string          `json:"inboxId"`
	M       json.RawMessage `json:"m"`
	I       json.RawMessage `json:"i"`
	Q       json.RawMessage `json:"q"`
	T       json.RawMessage `json:"t"`
	E       json.RawMessage `json:"e"`
}

const (
	firstWait  = 1200 * time.Millisecond
	firstMax   = 4
	firstLimit = 50
)

// listProps are the list rows' properties (web/src/screens/mail/jmap.ts
// LIST_PROPERTIES; the two must agree).
var listProps = []string{"id", "threadId", "mailboxIds", "keywords", "from", "to", "subject", "receivedAt", "preview", "hasAttachment", "size"}

func inboxKey(id int64) string { return fmt.Sprintf("%smail:inbox:%d", kv.Prefix, id) }

// rememberInbox keeps an account's inbox id, so the first screen is one
// request instead of two.
func (s *Service) rememberInbox(ctx context.Context, id int64, inbox string) {
	_ = s.kv.Do(ctx, s.kv.B().Set().Key(inboxKey(id)).Value(inbox).Ex(30*24*time.Hour).Build()).Error()
}

// Boot builds the mail screen's starting data.
func (s *Service) Boot(ctx context.Context, u User) (MailBoot, error) {
	accts, err := s.Accounts(ctx, u)
	if err != nil {
		return MailBoot{}, err
	}
	prefs, err := s.Prefs(ctx, u)
	if err != nil {
		return MailBoot{}, err
	}
	b := MailBoot{Accounts: accts, Sessions: map[string]json.RawMessage{}, FirstScreens: map[string]FirstScreen{}, View: prefs.View,
		Semantic: prefs.Semantic, SemanticOn: s.index != nil && s.index.Meaning(ctx), LinkThreshold: s.cfg.LinkThreshold, IMAP: s.imap != nil,
		Google: s.ProviderAvailable("google"), Microsoft: s.ProviderAvailable("microsoft"), Plain: s.cfg.AllowPrivate, GroupMailboxes: s.cfg.GroupMailboxes,
		ComposeFont: prefs.ComposeFont, ComposeSize: prefs.ComposeSize}
	if b.Signatures, err = s.Signatures(ctx, u); err != nil {
		return MailBoot{}, err
	}
	want := map[int64]bool{}
	if id, err := strconv.ParseInt(prefs.View, 10, 64); err == nil {
		want[id] = true
	} else {
		for i, a := range accts {
			if i < firstMax {
				want[a.ID] = true
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, firstWait)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, a := range accts {
		if a.NeedsSignIn {
			continue
		}
		wg.Add(1)
		go func(a MailAccount) {
			defer wg.Done()
			c, err := s.connFor(ctx, a)
			if errors.Is(err, ErrMailPolicy) {
				// Switched off by the policy just now: the first screen
				// says so, as the list will from now on.
				mu.Lock()
				for i := range b.Accounts {
					if b.Accounts[i].ID == a.ID {
						b.Accounts[i].Error = policyOff
					}
				}
				mu.Unlock()
				return
			}
			if err != nil {
				return
			}
			sess, err := c.Session(ctx)
			if err != nil {
				return
			}
			var fs *FirstScreen
			if want[a.ID] {
				fs = s.firstScreen(ctx, a, c, sess.MailAccount())
				// The first screen's answer said whether the kept session
				// is still the server's (jmap.HTTPConn drops it when not):
				// the page gets the one of now, so a group mailbox that
				// came or went is right from the first paint. Kept: no
				// request. (With group mailboxes off, the session as it
				// always was.)
				if s.cfg.GroupMailboxes {
					if now, err := c.Session(ctx); err == nil {
						sess = now
					}
				}
			}
			bs, err := browserSession(sess, a.ID)
			if err != nil {
				return
			}
			mu.Lock()
			b.Sessions[a.Ref()] = bs
			if fs != nil {
				b.FirstScreens[a.Ref()] = *fs
			}
			mu.Unlock()
		}(a)
	}
	wg.Wait()
	return b, nil
}

// firstScreen fetches one inbox's first page, or nil when it takes too
// long or the inbox is not known yet (the browser then loads it).
func (s *Service) firstScreen(ctx context.Context, a MailAccount, c jmap.Conn, acct string) *FirstScreen {
	inbox, err := s.kv.Do(ctx, s.kv.B().Get().Key(inboxKey(a.ID)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		r, err := jmap.Run(ctx, c, jmap.Using, jmap.Call("Mailbox/get", map[string]any{"accountId": acct, "properties": []string{"id", "role"}}, "m"))
		if err != nil {
			return nil
		}
		var boxes struct{ List []jmap.Mailbox }
		_ = r.Get("m", &boxes)
		inbox = roleIDs(boxes.List)["inbox"]
		if inbox == "" {
			return nil
		}
		s.rememberInbox(ctx, a.ID, inbox)
	} else if err != nil {
		return nil
	}
	r, err := jmap.Run(ctx, c, jmap.Using,
		jmap.Call("Mailbox/get", map[string]any{"accountId": acct}, "m"),
		jmap.Call("Identity/get", map[string]any{"accountId": acct}, "i"),
		jmap.Call("Email/query", map[string]any{"accountId": acct, "filter": map[string]any{"inMailbox": inbox},
			"sort": []map[string]any{{"property": "receivedAt", "isAscending": false}}, "collapseThreads": true, "position": 0, "limit": firstLimit, "calculateTotal": true}, "q"),
		jmap.Call("Email/get", map[string]any{"accountId": acct, "#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": []string{"threadId"}}, "t0"),
		jmap.Call("Thread/get", map[string]any{"accountId": acct, "#ids": jmap.Ref{ResultOf: "t0", Name: "Email/get", Path: "/list/*/threadId"}}, "t"),
		jmap.Call("Email/get", map[string]any{"accountId": acct, "#ids": jmap.Ref{ResultOf: "t", Name: "Thread/get", Path: "/list/*/emailIds"}, "properties": listProps}, "e"))
	if err != nil {
		return nil
	}
	fs := &FirstScreen{InboxID: inbox}
	for _, m := range r.MethodResponses {
		if m.Name == "error" {
			// A stale inbox id (the folder was replaced): forget it.
			_ = s.kv.Do(ctx, s.kv.B().Del().Key(inboxKey(a.ID)).Build()).Error()
			return nil
		}
		switch m.ID {
		case "m":
			fs.M = m.Args
		case "i":
			fs.I = m.Args
		case "q":
			fs.Q = m.Args
		case "t":
			fs.T = m.Args
		case "e":
			fs.E = m.Args
		}
	}
	return fs
}
