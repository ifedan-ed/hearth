package mailapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jmap"
	"hearth/internal/kv"
)

// Following every mailbox: the server holds each account's push stream
// (JMAP EventSource, or IDLE through the IMAP connector), so new mail is
// known with every tab closed, and the open tabs hear of it through
// Hearth's one event stream instead of a stream of their own.
//
// Each account is followed by one instance at a time, the holder of its
// Valkey lease; the others leave it alone until the lease runs out.

// Events the tabs hear.
const (
	// EventChanged: something changed in an account; the mail screen
	// fetches the changes (data: {account}).
	EventChanged = "mail"
	// EventUnread: an inbox's unread count changed (data: {account,
	// unread, total}); the top bar and the tab title show the total.
	EventUnread = "mail.unread"
	// EventNew: new mail worth a notification (data: {account, emails}).
	EventNew = "mail.new"
	// EventAccounts: the account list changed (added, removed, signed out).
	EventAccounts = "mail.accounts"
)

const (
	leaseTTL     = 60 * time.Second
	leaseRenew   = 20 * time.Second
	scanEvery    = 20 * time.Second
	pollEvery    = 60 * time.Second
	debounceWait = 250 * time.Millisecond
	// maxNotify: more new mails than this at once are announced as a count.
	maxNotify = 20
)

// OnArrival names who is told of new mail worth a notification (the
// Copilot, which drafts replies for those who asked it to): with the
// person, the account and the messages, from the watcher's own loop, so
// it must only queue work, never do it there. Set once at start-up.
func (s *Service) OnArrival(fn func(ctx context.Context, userID, account int64, mails []NewMail)) {
	s.arrived = fn
}

// NewMail is one arrived message as a notification needs it.
type NewMail struct {
	ID       string        `json:"id"`
	ThreadID string        `json:"threadId"`
	From     *jmap.Address `json:"from,omitempty"`
	Subject  string        `json:"subject"`
	Preview  string        `json:"preview"`
	Mailbox  string        `json:"mailbox"`
}

type changedEvent struct {
	Account int64 `json:"account"`
}

type unreadEvent struct {
	Account int64 `json:"account"`
	Unread  int   `json:"unread"`
	Total   int64 `json:"total"`
}

type newEvent struct {
	Account int64     `json:"account"`
	Emails  []NewMail `json:"emails"`
	More    int       `json:"more,omitempty"`
}

func unreadKey(userID int64) string { return fmt.Sprintf("%smail:unread:%d", kv.Prefix, userID) }

// Unread is a person's unread inbox mail over every account, as last
// counted by the watcher (no mail server is asked).
func (s *Service) Unread(ctx context.Context, userID int64) (map[string]int64, int64) {
	m, err := s.kv.Do(ctx, s.kv.B().Hgetall().Key(unreadKey(userID)).Build()).AsIntMap()
	if err != nil {
		return map[string]int64{}, 0
	}
	var total int64
	for _, n := range m {
		total += n
	}
	return m, total
}

// Run follows every account this instance holds the lease of, until ctx
// ends.
func (s *Service) Run(ctx context.Context) {
	// Run returns only once every account's follower has ended, so a
	// shutdown can wait for them to sign out of their mail servers.
	var followers sync.WaitGroup
	defer followers.Wait()
	var mu sync.Mutex
	following := map[int64]bool{}
	instance := randomToken()
	tick := time.NewTicker(scanEvery)
	defer tick.Stop()
	for {
		rows, err := store.New(s.pool).AllMailAccounts(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "mail: account list for the watcher failed", "err", err)
		}
		for _, r := range rows {
			mu.Lock()
			busy := following[r.ID]
			mu.Unlock()
			if busy || r.NeedsSignin {
				continue
			}
			if !s.takeLease(ctx, r.ID, instance) {
				continue
			}
			mu.Lock()
			following[r.ID] = true
			mu.Unlock()
			followers.Add(1)
			go func(id int64) {
				defer followers.Done()
				defer func() {
					mu.Lock()
					delete(following, id)
					mu.Unlock()
				}()
				s.follow(ctx, id, instance)
			}(r.ID)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.poke:
		}
	}
}

func leaseKey(id int64) string { return fmt.Sprintf("%smail:watch:%d", kv.Prefix, id) }

func (s *Service) takeLease(ctx context.Context, id int64, instance string) bool {
	return s.kv.Do(ctx, s.kv.B().Set().Key(leaseKey(id)).Value(instance).Nx().Px(leaseTTL).Build()).Error() == nil
}

// renewLease extends the lease while it is still ours.
func (s *Service) renewLease(ctx context.Context, id int64, instance string) bool {
	n, err := s.kv.Do(ctx, s.kv.B().Eval().
		Script(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("pexpire", KEYS[1], ARGV[2]) else return 0 end`).
		Numkeys(1).Key(leaseKey(id)).Arg(instance).Arg(fmt.Sprint(leaseTTL.Milliseconds())).Build()).AsInt64()
	return err == nil && n == 1
}

func (s *Service) dropLease(id int64, instance string) {
	_ = s.kv.Do(context.Background(), s.kv.B().Eval().
		Script(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) else return 0 end`).
		Numkeys(1).Key(leaseKey(id)).Arg(instance).Build()).Error()
}

// watchState is what the follower of one account remembers between
// checks: where Email/changes starts, the last unread count, and the
// account's own addresses (mail from them is not "new").
type watchState struct {
	emailState string
	unread     int
	own        map[string]bool
	primed     bool
}

// follow holds one account: a push stream (or polling), and a check after
// each change, until the lease is lost, the account goes or ctx ends.
func (s *Service) follow(ctx context.Context, id int64, instance string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.dropLease(id, instance)
	go func() {
		t := time.NewTicker(leaseRenew)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !s.renewLease(ctx, id, instance) {
					cancel()
					return
				}
			}
		}
	}()

	st := &watchState{}
	// The first check (it records where Email/changes starts) runs now,
	// before anything follows the account: run after the debounce, it
	// could start from a state that already holds mail that arrived in
	// those milliseconds, and that mail would never be announced.
	if a, err := s.accountByID(ctx, id); err == nil && !a.NeedsSignIn {
		if err := s.check(ctx, a, st); err != nil && ctx.Err() == nil {
			s.log.DebugContext(ctx, "mail: first check failed", "account", id, "err", err)
		}
	}
	kick := make(chan struct{}, 1)
	nudge := func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
	go func() {
		// Checks run one at a time, after a short pause that gathers the
		// several state changes one new mail causes.
		for {
			select {
			case <-ctx.Done():
				return
			case <-kick:
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(debounceWait):
			}
			a, err := s.accountByID(ctx, id)
			if err != nil {
				cancel()
				return
			}
			if err := s.check(ctx, a, st); errors.Is(err, ErrMailPolicy) {
				cancel() // the policy ended it while it was followed
				return
			} else if err != nil && ctx.Err() == nil {
				s.log.DebugContext(ctx, "mail: check failed", "account", id, "err", err)
			} else {
				s.log.DebugContext(ctx, "mail: checked", "account", id, "state", st.emailState)
			}
		}
	}()

	backoff := time.Second
	for ctx.Err() == nil {
		a, err := s.accountByID(ctx, id)
		if err != nil || a.NeedsSignIn {
			return
		}
		nudge() // catch up on whatever happened while there was no stream
		var c jmap.Conn
		err = s.checked(ctx, a, func(conn jmap.Conn) error { c = conn; return nil })
		if err == nil {
			started := time.Now()
			s.log.DebugContext(ctx, "mail: following", "account", id)
			err = c.Watch(ctx, []string{"Email", "Mailbox"}, func(jmap.StateChange) { nudge() })
			s.log.DebugContext(ctx, "mail: stream ended", "account", id, "err", err)
			if time.Since(started) > time.Minute {
				backoff = time.Second
			}
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrMailPolicy) {
			return // switched off by the organisation: followed again only once allowed
		}
		if errors.Is(err, jmap.ErrUnauthorized) || errors.Is(err, ErrNeedsSignIn) {
			s.checked(ctx, a, func(jmap.Conn) error { return err })
			return
		}
		wait := backoff
		if errors.Is(err, jmap.ErrNoPush) {
			wait = pollEvery
		} else {
			backoff = min(backoff*2, time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// check brings the account's counts up to date and announces what
// changed: always "mail" (open mail screens fetch the changes), the
// unread count when it moved, and new mail worth a notification.
func (s *Service) check(ctx context.Context, a MailAccount, st *watchState) error {
	calls := []jmap.Invocation{jmap.Call("Mailbox/get", map[string]any{"properties": []string{"id", "name", "role", "parentId", "unreadEmails", "totalEmails"}}, "m")}
	if st.own == nil {
		calls = append(calls, jmap.Call("Identity/get", map[string]any{"properties": []string{"email"}}, "i"))
	}
	if st.emailState != "" {
		calls = append(calls,
			jmap.Call("Email/changes", map[string]any{"sinceState": st.emailState, "maxChanges": 500}, "c"),
			jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "c", Name: "Email/changes", Path: "/created"},
				"properties": []string{"id", "threadId", "mailboxIds", "keywords", "from", "subject", "preview"}}, "n"))
	} else {
		calls = append(calls, jmap.Call("Email/get", map[string]any{"ids": []string{}}, "s"))
	}
	r, _, err := s.run(ctx, a, calls...)
	if err != nil {
		return err
	}
	var boxes struct{ List []jmap.Mailbox }
	if err := r.Get("m", &boxes); err != nil {
		return err
	}
	if st.own == nil {
		var ids struct{ List []jmap.Identity }
		_ = r.Get("i", &ids)
		st.own = map[string]bool{strings.ToLower(a.Username): true}
		for _, i := range ids.List {
			st.own[strings.ToLower(i.Email)] = true
		}
	}
	roles := map[string]string{}
	unread := 0
	for _, m := range boxes.List {
		if m.Role != "" {
			roles[m.ID] = m.Role
		}
		if m.Role == "inbox" {
			unread = m.UnreadEmails
			if !st.primed {
				s.rememberInbox(ctx, a.ID, m.ID)
			}
		}
	}

	var created []jmap.Email
	if st.emailState == "" {
		var g struct {
			State string `json:"state"`
		}
		_ = r.Get("s", &g)
		st.emailState = g.State
	} else {
		var ch jmap.Changes
		switch err := r.Get("c", &ch); {
		case jmap.IsCannotCalculate(err):
			// Too far behind to tell what is new: start again from now.
			st.emailState = ""
		case err != nil:
			return err
		default:
			st.emailState = ch.NewState
			var n struct{ List []jmap.Email }
			_ = r.Get("n", &n)
			created = n.List
			if len(ch.Created)+len(ch.Updated)+len(ch.Destroyed) > 0 && s.index != nil {
				if err := s.index.Changed(ctx, a.ID); err != nil {
					s.log.DebugContext(ctx, "mail: indexer not nudged", "account", a.ID, "err", err)
				}
			}
		}
	}

	pub := func(typ string, data any) {
		if err := s.hub.Publish(ctx, []int64{a.userID}, nil, typ, data); err != nil {
			s.log.WarnContext(ctx, "mail: event not published", "type", typ, "err", err)
		}
	}
	if st.primed {
		pub(EventChanged, changedEvent{Account: a.ID})
	}
	if !st.primed || unread != st.unread {
		st.unread = unread
		_ = s.kv.Do(ctx, s.kv.B().Hset().Key(unreadKey(a.userID)).FieldValue().FieldValue(a.Ref(), fmt.Sprint(unread)).Build()).Error()
		_, total := s.Unread(ctx, a.userID)
		pub(EventUnread, unreadEvent{Account: a.ID, Unread: unread, Total: total})
	}
	st.primed = true
	if fresh := notifiable(created, roles, st.own); len(fresh) > 0 {
		if s.arrived != nil {
			s.arrived(ctx, a.userID, a.ID, fresh)
		}
		ev := newEvent{Account: a.ID, Emails: fresh}
		if len(fresh) > maxNotify {
			ev.Emails, ev.More = fresh[:maxNotify], len(fresh)-maxNotify
		}
		pub(EventNew, ev)
	}
	return nil
}

// notifiable picks the new mail worth telling someone about: not read
// already (in another client), not a draft, not from one of their own
// addresses, and not in Junk, Trash, Sent or Drafts. Whether the folder
// is on screen right now only the tab knows; it decides that.
func notifiable(created []jmap.Email, roles map[string]string, own map[string]bool) []NewMail {
	quiet := map[string]bool{"junk": true, "trash": true, "sent": true, "drafts": true}
	var out []NewMail
	for _, e := range created {
		if e.Keywords["$seen"] || e.Keywords["$draft"] {
			continue
		}
		if len(e.From) > 0 && own[strings.ToLower(e.From[0].Email)] {
			continue
		}
		box, skip := "", len(e.MailboxIDs) == 0
		for id, in := range e.MailboxIDs {
			if !in {
				continue
			}
			if quiet[roles[id]] {
				skip = true
			}
			box = id
		}
		if skip {
			continue
		}
		n := NewMail{ID: e.ID, ThreadID: e.ThreadID, Subject: e.Subject, Preview: e.Preview, Mailbox: box}
		if len(e.From) > 0 {
			f := e.From[0]
			n.From = &f
		}
		out = append(out, n)
	}
	return out
}
