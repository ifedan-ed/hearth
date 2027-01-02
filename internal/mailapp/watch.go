package mailapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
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
	// fetches the changes (data: {account}; with shared, the JMAP account
	// id of a group mailbox of that account's sign-in, the change is in
	// that group mailbox).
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
	// checkRetry is the first pause before a refused check is tried
	// again; it doubles while the refusals go on, up to checkRetryMax.
	checkRetry    = time.Second
	checkRetryMax = 30 * time.Second
	// maxNotify: more new mails than this at once are announced as a count.
	maxNotify = 20
	// notifyWithin: mail received longer ago than this is no news. After a
	// long stop the watcher catches up on everything, and a week's mail
	// would be announced at once.
	notifyWithin = 24 * time.Hour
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
	// Shared is the group mailbox the change is in (its JMAP account id
	// within the account's session); empty: the person's own mailbox.
	Shared string `json:"shared,omitempty"`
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
	if s.cfg.GroupMailboxes && s.kv != nil {
		// Changes of group members made on another instance (groups.go).
		followers.Add(1)
		go func() {
			defer followers.Done()
			s.listenGroups(ctx)
		}()
	}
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
// checks: where it stands in the mailbox (watchmark.go; saved is the place
// last kept), the last unread count, and the account's own addresses (mail
// from them is not "new").
type watchState struct {
	mark, saved watchMark
	loaded      bool // mark was read from the database
	unread      int
	own         map[string]bool
	primed      bool
	// more: the server had more changes than one check reads. The next
	// check follows at once; left to the next push, new mail after a
	// thousand messages marked read elsewhere was announced only once
	// several more had come.
	more bool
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
	// retry is the pause before a failed check is tried again; zero while
	// the last check went through.
	var retry time.Duration
	// The push stream that is open now: the session state it was opened
	// at and how to end it, so it can be opened again when the accounts
	// the sign-in may use changed (group mailboxes; a stream is subscribed
	// to the accounts of the moment it opened).
	var stream struct {
		sync.Mutex
		state string
		stop  context.CancelFunc
	}
	// The first check (it catches up on what arrived since the mailbox was
	// last watched; for one never watched it records where Email/changes
	// starts) runs now, before anything follows the account: run after the
	// debounce, it could start from a state that already holds mail that
	// arrived in those milliseconds, and that mail would never be announced.
	if a, err := s.accountByID(ctx, id); err == nil && !a.NeedsSignIn {
		// A mailbox followed for the first time (after a deploy, newly
		// connected, signed in again) has its sent mail read once for
		// Other contacts (senthistory.go); a mailbox that had it: nothing.
		s.queueSentHistory(ctx, id)
		if err := s.check(ctx, a, st); err != nil && ctx.Err() == nil {
			s.log.DebugContext(ctx, "mail: first check failed", "account", id, "err", err)
			retry = checkRetry
		}
	}
	// catchUp: a stream was (re)opened, and the next check announces the
	// group mailboxes too (announceGroups).
	var catchUp atomic.Bool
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
		//
		// A check the mail server refuses (most often its limit on
		// requests at once per mailbox, which the person's other mail
		// apps and Hearth's own indexing share) is tried again after a
		// pause that grows while it keeps failing. The push stream told
		// of the change once and will not again: without the retry the
		// new mail went unannounced, the unread count stayed where it
		// was and open Mail screens did not fetch it, until some later
		// change in the mailbox.
		for {
			var again <-chan time.Time
			if retry > 0 {
				again = time.After(retry)
			}
			select {
			case <-ctx.Done():
				return
			case <-kick:
			case <-again:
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
			// After a (re)open, the group mailboxes' changes made while
			// there was no stream, or while its subscription was being set
			// up on the server, reach nobody by push: the screens are told
			// to look (they read from their own state). Run here, one pause
			// after the open, when the subscription is in place.
			if s.cfg.GroupMailboxes && catchUp.Swap(false) {
				s.announceGroups(ctx, a)
			}
			if err := s.check(ctx, a, st); errors.Is(err, ErrMailPolicy) {
				cancel() // the policy ended it while it was followed
				return
			} else if errors.Is(err, ErrNeedsSignIn) {
				// Signed out: no retry can succeed; the push stream ends
				// on the same refusal and the follower stops there.
				retry = 0
			} else if err != nil && ctx.Err() == nil {
				retry = min(max(retry*2, checkRetry), checkRetryMax)
				s.log.DebugContext(ctx, "mail: check failed", "account", id, "err", err, "retry", retry)
			} else {
				retry = 0
				if st.more {
					nudge()
				}
				s.log.DebugContext(ctx, "mail: checked", "account", id, "state", st.mark.state)
				// The check's answer carried the session's state: when it
				// is no longer the stream's, the stream starts again.
				// (Only with group mailboxes on: the setting is asked
				// first, so off nothing more is read.)
				if s.cfg.GroupMailboxes {
					if now := s.sessionState(ctx, a); now != "" {
						stream.Lock()
						if stream.stop != nil && stream.state != now {
							stream.stop()
						}
						stream.Unlock()
					}
				}
			}
		}
	}()

	backoff := time.Second
	for ctx.Err() == nil {
		a, err := s.accountByID(ctx, id)
		if err != nil || a.NeedsSignIn {
			return
		}
		catchUp.Store(true)
		nudge() // catch up on whatever happened while there was no stream
		var c jmap.Conn
		err = s.checked(ctx, a, func(conn jmap.Conn) error { c = conn; return nil })
		if err == nil {
			started := time.Now()
			s.log.DebugContext(ctx, "mail: following", "account", id)
			wctx, stop := context.WithCancel(ctx)
			stream.Lock()
			// The session's state the stream opened with, for the check
			// that restarts it when the accounts change (group mailboxes
			// only: off, nothing more is read than before).
			stream.state, stream.stop = "", stop
			if s.cfg.GroupMailboxes {
				stream.state = s.sessionState(ctx, a)
			}
			stream.Unlock()
			s.setWatch(id, stop)
			err = c.Watch(wctx, []string{"Email", "Mailbox"}, s.route(wctx, a, c, nudge))
			again := wctx.Err() != nil && ctx.Err() == nil
			stream.Lock()
			stream.stop = nil
			stream.Unlock()
			s.setWatch(id, nil)
			stop()
			s.log.DebugContext(ctx, "mail: stream ended", "account", id, "err", err, "again", again)
			// Hearth Mail ends a person's streams when their groups change,
			// so that the client comes back with the groups of now. The
			// kept session may be from before the change (read while the
			// server caught up), and route judges the next stream's events
			// by it: it is read again with the stream.
			if s.cfg.GroupMailboxes && ctx.Err() == nil {
				if r, ok := c.(refresher); ok {
					r.Refresh()
				}
			}
			if again {
				// Ended here to be opened again with the sign-in's
				// accounts of now: at once, it is no failure.
				backoff = time.Second
				continue
			}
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

// route is what a push event of an account's stream leads to. A change
// in the person's own mailbox is checked here (nudge: counts, new-mail
// notices, the index). A change in a group mailbox of the same sign-in
// is only passed on to the person's open Mail screens, which fetch it
// themselves if that mailbox is loaded there: Hearth does nothing by
// itself in a group mailbox (groups.go). Without group mailboxes every
// event is the person's own, as it always was.
func (s *Service) route(ctx context.Context, a MailAccount, c jmap.Conn, nudge func()) func(jmap.StateChange) {
	return func(ch jmap.StateChange) {
		if ch == nil || !s.cfg.GroupMailboxes {
			nudge()
			return
		}
		// The kept session: a stream opened before a member was removed
		// goes on naming the group, and is not passed on once the session
		// no longer lists it.
		sess, err := c.Session(ctx)
		if err != nil {
			nudge()
			return
		}
		for id := range ch {
			switch {
			case id == sess.MailAccount():
				nudge()
			case sess.HoldsMail(id):
				if err := s.hub.Publish(ctx, []int64{a.userID}, nil, EventChanged, changedEvent{Account: a.ID, Shared: id}); err != nil {
					s.log.WarnContext(ctx, "mail: event not published", "type", EventChanged, "err", err)
				}
			}
		}
	}
}

// sessionState is the state of the account's kept session ("" when it
// cannot be read now).
func (s *Service) sessionState(ctx context.Context, a MailAccount) string {
	c, err := s.connFor(ctx, a)
	if err != nil {
		return ""
	}
	sess, err := c.Session(ctx)
	if err != nil {
		return ""
	}
	return sess.State
}

// setWatch keeps how to end an account's open push stream (nil: none is
// open), for restartWatch.
func (s *Service) setWatch(id int64, stop context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if stop == nil {
		delete(s.watches, id)
		return
	}
	s.watches[id] = stop
}

// restartWatch ends an account's push stream, if this instance holds it:
// its follower opens it again at once, subscribed to the accounts the
// sign-in may use now.
func (s *Service) restartWatch(id int64) {
	s.mu.Lock()
	stop := s.watches[id]
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// check brings the account's counts up to date and announces what
// changed: always "mail" (open mail screens fetch the changes), the
// unread count when it moved, and new mail worth a notification.
func (s *Service) check(ctx context.Context, a MailAccount, st *watchState) error {
	if !st.loaded {
		m, err := s.loadMark(ctx, a.ID)
		if err != nil {
			return err
		}
		st.mark, st.saved, st.loaded = m, m, true
	}
	calls := []jmap.Invocation{jmap.Call("Mailbox/get", map[string]any{"properties": []string{"id", "name", "role", "parentId", "unreadEmails", "totalEmails"}}, "m")}
	if st.own == nil {
		calls = append(calls, jmap.Call("Identity/get", map[string]any{"properties": []string{"email"}}, "i"))
	}
	if st.mark.state != "" {
		calls = append(calls,
			jmap.Call("Email/changes", map[string]any{"sinceState": st.mark.state, "maxChanges": 500}, "c"),
			jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "c", Name: "Email/changes", Path: "/created"},
				"properties": arrivedProps}, "n"),
			// Mail moved into Sent since (Hearth's composer writes a draft
			// and moves it there when sent): its recipients, for Other
			// contacts (arrivals.go). Addresses only, never a body.
			jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "c", Name: "Email/changes", Path: "/updated"},
				"properties": []string{"id", "mailboxIds", "to", "cc", "bcc", "receivedAt"}}, "u"))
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
	unread, inbox := 0, ""
	for _, m := range boxes.List {
		if m.Role != "" {
			roles[m.ID] = m.Role
		}
		if m.Role == "inbox" {
			unread, inbox = m.UnreadEmails, m.ID
			if !st.primed {
				s.rememberInbox(ctx, a.ID, m.ID)
			}
		}
	}

	var created, updated []jmap.Email
	st.more = false
	if st.mark.state == "" {
		var g struct {
			State string `json:"state"`
		}
		_ = r.Get("s", &g)
		st.mark.state = g.State
	} else {
		var ch jmap.Changes
		switch err := r.Get("c", &ch); {
		case stateLost(err) && inbox == "":
			st.mark.state = "" // nothing to look through: start again from now
		case stateLost(err):
			var state string
			if created, state, err = s.missed(ctx, a, st.mark, inbox); err != nil {
				return err
			}
			st.mark.state = state
		case err != nil:
			return err
		default:
			var n, u struct{ List []jmap.Email }
			// Not read: the place stays, and the next check reads them.
			if err := r.Get("n", &n); err != nil {
				return err
			}
			st.more = ch.HasMoreChanges && ch.NewState != st.mark.state
			st.mark.state = ch.NewState
			created = n.List
			// A server that cannot answer this leaves Other contacts to
			// the mail created in Sent; nothing else depends on it.
			_ = r.Get("u", &u)
			updated = u.List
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
	s.noteArrivals(ctx, a, roles, created, updated, st.own)
	if len(created) > 0 {
		s.queueSaves(ctx, a, created, roles, st.own)
	}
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
	st.mark.noteNewest(created, roles)
	s.saveMark(ctx, a.ID, st)
	return nil
}

// notifiable picks the new mail worth telling someone about: not read
// already (in another client), not old (notifyWithin: caught up on after a
// stop, or moved here from elsewhere), not a draft, not from one of their own
// addresses, and not in Junk, Trash, Sent or Drafts. Whether the folder
// is on screen right now only the tab knows; it decides that.
func notifiable(created []jmap.Email, roles map[string]string, own map[string]bool) []NewMail {
	quiet := map[string]bool{"junk": true, "trash": true, "sent": true, "drafts": true}
	since := jmapTime(time.Now().Add(-notifyWithin))
	var out []NewMail
	for _, e := range created {
		if e.ReceivedAt != "" && e.ReceivedAt < since {
			continue
		}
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
