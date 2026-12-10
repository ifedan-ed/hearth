package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/kv"
	"hearth/internal/pim"
)

// Group mailboxes: a mailbox that belongs to a group and is used by its
// members, each with their own sign-in (Hearth Mail's group accounts;
// docs/mail-integration.md, "Group mailboxes").
//
// One model: a connection and an account within it. A mail_accounts row
// is a connection, one sign-in at a mail server. Its JMAP session lists
// the accounts that sign-in may use: the person's own (the session's
// primary mail account) and, for a member, each group mailbox. So a group
// mailbox is never a row, a password or a token of its own in Hearth:
// it is reached through the member's connection, by its JMAP account id,
// for as long as the mail server lists it in that session. Membership is
// the mail server's alone to judge, at every request; Hearth keeps no
// list of who may open what.
//
// What reaches a group mailbox: the web app's JMAP, uploads and downloads
// (proxy.go: the account id travels in the request, as JMAP has it),
// attachments from and into Files (files.go) and the push of its changes
// (watch.go). What does not, on purpose: everything Hearth does by
// itself with a person's mail stays on their own mailbox, through run
// (the watcher's unread count and notifications, timed work, invitations,
// the content index and the Copilot's tools): TestGroupMailboxesStayOut
// holds that.
//
// The whole of it is behind MAIL_GROUP_MAILBOXES.

// ErrNoGroupMailbox: the connection's sign-in may not (or no longer) use
// this account, or group mailboxes are switched off.
var ErrNoGroupMailbox = fault.New(404, "no_group_mailbox", "This mailbox is no longer available")

// GroupMailboxes says whether Mail shows group mailboxes (the setting).
func (s *Service) GroupMailboxes() bool { return s.cfg.GroupMailboxes }

// accountIn is the JMAP account a request on a connection is for: the
// person's own when shared is empty, else that other account of the
// connection's session, a group mailbox. Asked of the kept session: the
// mail server judges every request itself, this only refuses early what
// it would refuse anyway, and names a mailbox that is gone as such.
func (s *Service) accountIn(sess *jmap.Session, shared string) (string, error) {
	own := sess.MailAccount()
	if shared == "" || shared == own {
		return own, nil
	}
	if !s.cfg.GroupMailboxes || !sess.HoldsMail(shared) {
		return "", ErrNoGroupMailbox
	}
	return shared, nil
}

// ErrForeignSender refuses a message made in a group mailbox that does
// not name the member, exactly, as its Sender.
var ErrForeignSender = fault.New(403, "foreign_sender", "A message can only name you as its sender")

// ErrAmbiguousRequest refuses a JMAP request that Hearth and the mail
// server could read differently (jmap.ErrAmbiguousRequest): a key
// repeated, or "methodCalls" in other letter case. No client sends one.
var ErrAmbiguousRequest = fault.New(400, "ambiguous_request", "Not a JMAP request")

// checkGroupSender refuses a JMAP request of the web app's proxy (API)
// that makes a message in a group mailbox without naming the member who
// makes it, exactly, as its Sender (groupSenderRefusal). Hearth Mail
// takes any Sender from a member and checks none, so without this a
// member could send as the group in another member's name through
// Hearth, or as nobody. Only with group mailboxes on: off, the proxy
// passes every request on as it always did.
func (s *Service) checkGroupSender(ctx context.Context, u User, a MailAccount, c jmap.Conn, request []byte) error {
	if !s.cfg.GroupMailboxes {
		return nil
	}
	sess, err := c.Session(ctx)
	if err != nil {
		return err
	}
	return groupSenderRefusal(request, sess.MailAccount(), u.Name, addressOf(a.Username, a.settings))
}

// groupSenderRefusal is checkGroupSender's rule on one request. own is
// the connection's own JMAP account (its primary mail account): a
// message made there is the person's own mail and is not looked into.
// In any other account (a group mailbox):
//   - every message created (Email/set) must carry a Sender that is
//     exactly one address: email the member's own (letter case aside)
//     and name the member's name in Hearth; a Sender that is missing
//     names nobody;
//   - it must set no header itself (a "header:..." property, at the top
//     or in any body part, or "headers"): a raw header can be a Sender of
//     another form (header:Sender:asAddresses and the like), and a raw
//     value can carry a header line of its own. The web app sets none;
//   - no message may arrive by Email/copy or Email/import, whose
//     headers are whatever the copied or uploaded message has: copied
//     from the member's own mailbox, where nothing is checked, or
//     uploaded whole. The web app uses neither.
//
// The request is read as the mail server reads it (jmap.MethodCalls: a
// repeated key or a "methodCalls" in other letter case is refused, so
// Hearth cannot be shown one message and the server another), and in a
// group mailbox's call anything Hearth cannot read is refused rather
// than passed on: arguments that are not an object, a result reference
// ("#..."), a create entry that is not an object.
//
// Hearth Mail's audit log names the true sender of every message sent
// as a group; mail programs reach it directly and are not checked here.
func groupSenderRefusal(request []byte, own, name, email string) error {
	calls, err := jmap.MethodCalls(request)
	if errors.Is(err, jmap.ErrAmbiguousRequest) {
		return ErrAmbiguousRequest
	}
	if err != nil {
		return nil // not a request: the mail server refuses it
	}
	for _, c := range calls {
		var method string
		if len(c) < 2 || json.Unmarshal(c[0], &method) != nil {
			continue // not a call: the mail server refuses it
		}
		if method != "Email/set" && method != "Email/copy" && method != "Email/import" {
			continue
		}
		var args map[string]json.RawMessage
		if json.Unmarshal(c[1], &args) != nil {
			return ErrForeignSender // its account cannot be told
		}
		var account string
		if raw, ok := args["accountId"]; ok && json.Unmarshal(raw, &account) != nil {
			return ErrForeignSender
		}
		if _, ok := args["#accountId"]; ok {
			return ErrForeignSender // its account is another call's answer
		}
		if method == "Email/set" && (account == "" || account == own) {
			// Her own mailbox (no accountId: the mail server answers
			// accountNotFound).
			continue
		}
		if method != "Email/set" {
			if account != own {
				return ErrForeignSender
			}
			continue
		}
		for k := range args {
			if strings.HasPrefix(k, "#") {
				return ErrForeignSender
			}
		}
		raw, ok := args["create"]
		if !ok || string(raw) == "null" {
			continue // updates and destroys: no header can change
		}
		var creates map[string]json.RawMessage
		if json.Unmarshal(raw, &creates) != nil {
			return ErrForeignSender
		}
		for _, entry := range creates {
			var m map[string]any
			if json.Unmarshal(entry, &m) != nil || m == nil {
				return ErrForeignSender
			}
			if !senderIs(m["sender"], name, email) || setsHeaders(m) {
				return ErrForeignSender
			}
		}
	}
	return nil
}

// senderIs says whether a created message's sender property is exactly
// one address, the member's (name, email).
func senderIs(v any, name, email string) bool {
	list, ok := v.([]any)
	if !ok || len(list) != 1 {
		return false
	}
	addr, ok := list[0].(map[string]any)
	if !ok {
		return false
	}
	got, _ := addr["email"].(string)
	gotName := "" // null or missing: no name
	if n := addr["name"]; n != nil {
		text, isText := n.(string)
		if !isText {
			return false
		}
		gotName = text
	}
	// A to Z folded alone (pim.FoldAddress): no Unicode lookalike of her
	// address (the Kelvin sign for "k") passes as hers.
	return pim.FoldAddress(got) == pim.FoldAddress(email) && gotName == name
}

// setsHeaders says whether a created message, or any of its body parts
// at any depth, sets a header directly ("header:..." or "headers").
func setsHeaders(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, inner := range t {
			key := strings.ToLower(k)
			if strings.HasPrefix(key, "header:") || key == "headers" {
				return true
			}
			if setsHeaders(inner) {
				return true
			}
		}
	case []any:
		for _, inner := range t {
			if setsHeaders(inner) {
				return true
			}
		}
	}
	return false
}

// InGroupMailbox says whether jmapAccount is a group mailbox of the
// person's account (another account of its kept session than their own).
// No request is made: unknown is false.
func (s *Service) InGroupMailbox(ctx context.Context, u User, id int64, jmapAccount string) bool {
	if !s.cfg.GroupMailboxes || jmapAccount == "" {
		return false
	}
	c, _, err := s.conn(ctx, u, id)
	if err != nil {
		return false
	}
	sess, err := c.Session(ctx)
	return err == nil && jmapAccount != sess.MailAccount() && sess.HoldsMail(jmapAccount)
}

// announceGroups tells the person's open Mail screens to look at each
// group mailbox of the account's sign-in (EventChanged with shared), as
// a push of the group's changes would. The follower does it after a push
// stream (re)opens (watch.go): what changed in a group mailbox while
// there was no stream, or while the server was setting up its
// subscription (Hearth Mail ends a member's streams when their groups
// change), would otherwise never be announced. A screen fetches the
// changes since its own state, so nothing new costs it one small request.
func (s *Service) announceGroups(ctx context.Context, a MailAccount) {
	c, err := s.connFor(ctx, a)
	if err != nil {
		return
	}
	sess, err := c.Session(ctx)
	if err != nil {
		return
	}
	own := sess.MailAccount()
	for id := range sess.Accounts {
		if id == own || !sess.HoldsMail(id) {
			continue
		}
		if err := s.hub.Publish(ctx, []int64{a.userID}, nil, EventChanged, changedEvent{Account: a.ID, Shared: id}); err != nil {
			s.log.WarnContext(ctx, "mail: event not published", "type", EventChanged, "err", err)
		}
	}
}

// refresher is a connection whose kept session can be dropped
// (jmap.HTTPConn); the IMAP connector's session never changes.
type refresher interface{ Refresh() }

// groupsChannel carries, between Hearth's instances, the mailboxes
// whose group mailboxes changed: "<instance> <id>,<id>,...". A mailbox's
// kept session and push stream live on whichever instance holds them
// (conns.go, watch.go's lease), which need not be the one that changed
// the members; each instance listens (listenGroups, from Run) and acts
// on its own copies, as the Copilot's stop channel does.
const groupsChannel = kv.Prefix + "mail:groups"

// MembersChanged tells Hearth that the group mailboxes of the mailboxes
// at these addresses changed (Administration, Mailboxes set a group's
// members): on every instance each one's kept session is dropped and its
// push stream starts again (a stream is subscribed to the accounts the
// sign-in had when it opened), and its owner's open Mail screens read
// their mailbox list again. Without it the same happens at the
// mailbox's next request, when the mail server's answer carries a new
// session state; this makes it immediate for changes made in Hearth.
func (s *Service) MembersChanged(ctx context.Context, addresses []string) {
	if !s.cfg.GroupMailboxes || len(addresses) == 0 {
		return
	}
	lower := make([]string, len(addresses))
	for i, a := range addresses {
		lower[i] = strings.ToLower(a)
	}
	rows, err := store.New(s.pool).MailAccountsByUsername(ctx, lower)
	if err != nil {
		s.log.WarnContext(ctx, "mail: group members changed, the mailboxes were not found", "err", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		s.groupsChangedHere(r.ID)
		ids[i] = strconv.FormatInt(r.ID, 10)
	}
	// The other instances first, so a screen told below finds every
	// instance's copies dropped or being dropped.
	if s.kv != nil {
		msg := s.self + " " + strings.Join(ids, ",")
		if err := s.kv.Do(context.WithoutCancel(ctx), s.kv.B().Publish().Channel(groupsChannel).Message(msg).Build()).Error(); err != nil {
			s.log.WarnContext(ctx, "mail: group members changed, the other instances were not told", "err", err)
		}
	}
	told := map[int64]bool{}
	for _, r := range rows {
		if !told[r.UserID] {
			told[r.UserID] = true
			s.announceAccounts(ctx, r.UserID)
		}
	}
}

// groupsChangedHere drops this instance's kept session of a mailbox and
// starts its push stream again if this instance holds it.
func (s *Service) groupsChangedHere(id int64) {
	s.mu.Lock()
	e, open := s.conns[id]
	s.mu.Unlock()
	if open {
		if c, ok := e.conn.(refresher); ok {
			c.Refresh()
		}
	}
	s.restartWatch(id)
}

// listenGroups acts on the group changes other instances publish, until
// ctx ends, subscribing again after a lost connection.
func (s *Service) listenGroups(ctx context.Context) {
	for ctx.Err() == nil {
		err := s.kv.Receive(ctx, s.kv.B().Subscribe().Channel(groupsChannel).Build(), func(m valkey.PubSubMessage) {
			from, list, _ := strings.Cut(m.Message, " ")
			if from == s.self {
				return
			}
			for _, field := range strings.Split(list, ",") {
				if id, err := strconv.ParseInt(field, 10, 64); err == nil {
					s.groupsChangedHere(id)
				}
			}
		})
		if ctx.Err() != nil {
			return
		}
		s.log.Warn("mail: group change channel lost; subscribing again", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}
