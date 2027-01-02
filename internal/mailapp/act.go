package mailapp

import (
	"context"
	"encoding/json"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/jmap"
)

// What the Copilot does to mail once the person has confirmed it (its
// tools in internal/copilot/tools/mail): send a message (new, a reply,
// a forward) and sort messages (move, archive, trash, mark). Every call
// goes through the person's own connection to the account (run), so a
// mailbox that is not theirs cannot be named, and the mail server's own
// rules apply. The proposal the person confirms is built from the reads
// here (SenderOf, Original, Headlines, Mailboxes), so it shows exactly
// what the action will use.

// Outgoing is a message to send, plain text.
type Outgoing struct {
	To, Cc, Bcc []jmap.Address
	Subject     string
	Text        string
	// InReplyTo and References thread a reply (message ids, without the
	// angle brackets, as JMAP gives them).
	InReplyTo, References []string
	// Attach are blobs already on the account: a forwarded message's
	// attachments, or files from Files (AttachFile).
	Attach []jmap.BodyPart
}

// Sender is who a message goes out as: the identity with the person's
// own address (else the account's first), and every address that is
// theirs on that account (a reply to all leaves those out).
type Sender struct {
	Identity jmap.Identity
	Own      map[string]bool
}

var (
	errNoIdentity = fault.New(409, "no_identity", "This mailbox has no sending identity")
	errNoSent     = fault.New(409, "no_sent", "This mailbox has no Drafts or Sent folder")
)

// refused turns the mail server's refusal of one item into a reason the
// person (and the Copilot) can be told, instead of a server failure.
func refused(err error) error {
	if err == nil {
		return nil
	}
	return fault.New(502, "mail_refused", err.Error())
}

// SenderOf is the identity a message from this account goes out as.
func (s *Service) SenderOf(ctx context.Context, u User, account int64) (Sender, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return Sender{}, err
	}
	r, _, err := s.run(ctx, a, jmap.Call("Identity/get", map[string]any{}, "i"))
	if err != nil {
		return Sender{}, err
	}
	var ids struct{ List []jmap.Identity }
	if err := r.Get("i", &ids); err != nil {
		return Sender{}, err
	}
	out := Sender{Own: map[string]bool{strings.ToLower(a.Username): true}}
	for _, i := range ids.List {
		out.Own[strings.ToLower(i.Email)] = true
	}
	from := ownIdentity(ids.List, a, u)
	if from == nil {
		return Sender{}, errNoIdentity
	}
	out.Identity = *from
	return out, nil
}

// ownIdentity is the identity the person writes from in this account, nil
// when it has none. The mailbox's own address first, then the person's
// address, then the server's first: an account's identities include its
// aliases and its groups' addresses (the server makes one for each), in no
// order that says which is the person's.
func ownIdentity(list []jmap.Identity, a MailAccount, u User) *jmap.Identity {
	rank := func(i jmap.Identity) int {
		switch {
		case strings.EqualFold(i.Email, a.Username):
			return 2
		case u.Email != "" && strings.EqualFold(i.Email, u.Email):
			return 1
		}
		return 0
	}
	var best *jmap.Identity
	for i := range list {
		if best == nil || rank(list[i]) > rank(*best) {
			best = &list[i]
		}
	}
	return best
}

// SendMail sends a message from the account in one request to the mail
// server: it is created in Drafts and submitted, and the server moves it
// to Sent once it accepted it (RFC 8621, onSuccessUpdateEmail), so a
// refused message stays in Drafts rather than vanishing. Blind copies go
// in the envelope only, never in a header anyone receives. It returns
// the sent message's id.
func (s *Service) SendMail(ctx context.Context, u User, account int64, o Outgoing) (string, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return "", err
	}
	from, err := s.SenderOf(ctx, u, account)
	if err != nil {
		return "", err
	}
	r, _, err := s.run(ctx, a, jmap.Call("Mailbox/get", map[string]any{"properties": mailboxProps}, "m"))
	if err != nil {
		return "", err
	}
	var boxes struct{ List []jmap.Mailbox }
	if err := r.Get("m", &boxes); err != nil {
		return "", err
	}
	roles := roleIDs(boxes.List)
	if roles["drafts"] == "" || roles["sent"] == "" {
		return "", errNoSent
	}
	email := map[string]any{
		"mailboxIds": map[string]bool{roles["drafts"]: true},
		"keywords":   map[string]bool{"$seen": true, "$draft": true},
		"from":       []jmap.Address{{Name: from.Identity.Name, Email: from.Identity.Email}},
		"to":         o.To,
		"subject":    o.Subject,
		"bodyValues": map[string]any{"text": map[string]string{"value": o.Text}},
		"textBody":   []map[string]string{{"partId": "text", "type": "text/plain"}},
	}
	if len(o.Cc) > 0 {
		email["cc"] = o.Cc
	}
	if len(o.InReplyTo) > 0 {
		email["inReplyTo"] = o.InReplyTo
	}
	if len(o.References) > 0 {
		email["references"] = o.References
	}
	if len(o.Attach) > 0 {
		parts := make([]map[string]any, len(o.Attach))
		for i, p := range o.Attach {
			parts[i] = map[string]any{"blobId": p.BlobID, "type": p.Type, "name": p.Name, "disposition": "attachment"}
		}
		email["attachments"] = parts
	}
	sub := map[string]any{"identityId": from.Identity.ID, "emailId": "#draft"}
	if len(o.Bcc) > 0 {
		var rcpt []map[string]string
		for _, list := range [][]jmap.Address{o.To, o.Cc, o.Bcc} {
			for _, x := range list {
				rcpt = append(rcpt, map[string]string{"email": x.Email})
			}
		}
		sub["envelope"] = map[string]any{"mailFrom": map[string]string{"email": from.Identity.Email}, "rcptTo": rcpt}
	}
	r, _, err = s.run(ctx, a,
		jmap.Call("Email/set", map[string]any{"create": map[string]any{"draft": email}}, "e"),
		jmap.Call("EmailSubmission/set", map[string]any{
			"create":               map[string]any{"sub": sub},
			"onSuccessUpdateEmail": map[string]any{"#sub": map[string]any{"mailboxIds/" + roles["drafts"]: nil, "mailboxIds/" + roles["sent"]: true, "keywords/$draft": nil}},
		}, "s"))
	if err != nil {
		return "", err
	}
	var made, sent jmap.SetResult
	if err := r.Get("e", &made); err != nil {
		return "", err
	}
	if err := made.Err(); err != nil {
		return "", refused(err)
	}
	if err := r.Get("s", &sent); err != nil {
		return "", err
	}
	if err := sent.Err(); err != nil {
		return "", refused(err)
	}
	var id struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(made.Created["draft"], &id)
	return id.ID, nil
}

// Original is a message as a reply or a forward needs it: who wrote it
// and to whom, its ids for threading, its text and its attachments.
type Original struct {
	Account    int64
	EmailID    string
	Subject    string
	From       []jmap.Address
	ReplyTo    []jmap.Address
	To, Cc     []jmap.Address
	MessageID  []string
	References []string
	ReceivedAt string
	Text       string
	HTML       bool
	// Attachments are its attached files, as blobs on the same account
	// (a forward attaches them again without downloading them).
	Attachments []jmap.BodyPart
}

// Original reads one message of the person's for a reply or a forward.
func (s *Service) Original(ctx context.Context, u User, account int64, emailID string) (Original, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return Original{}, err
	}
	r, _, err := s.run(ctx, a, jmap.Call("Email/get", map[string]any{
		"ids": []string{emailID},
		"properties": []string{"id", "subject", "from", "replyTo", "to", "cc", "messageId", "references", "receivedAt",
			"preview", "textBody", "attachments", "bodyValues"},
		// Whole, with no limit on a part: what is cut here is missing from
		// the message that is sent.
		"fetchTextBodyValues": true,
	}, "g"))
	if err != nil {
		return Original{}, err
	}
	var g struct{ List []jmap.Email }
	if err := r.Get("g", &g); err != nil {
		return Original{}, err
	}
	if len(g.List) == 0 {
		return Original{}, errNoMail
	}
	e := g.List[0]
	text, html := e.Text()
	return Original{Account: account, EmailID: e.ID, Subject: e.Subject, From: e.From, ReplyTo: e.ReplyTo, To: e.To, Cc: e.Cc,
		MessageID: e.MessageID, References: e.References, ReceivedAt: e.ReceivedAt, Text: text, HTML: html, Attachments: e.Attachments}, nil
}

// Mailboxes are the account's folders, with their roles.
func (s *Service) Mailboxes(ctx context.Context, u User, account int64) ([]jmap.Mailbox, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return nil, err
	}
	r, _, err := s.run(ctx, a, jmap.Call("Mailbox/get", map[string]any{"properties": mailboxProps}, "m"))
	if err != nil {
		return nil, err
	}
	var boxes struct{ List []jmap.Mailbox }
	if err := r.Get("m", &boxes); err != nil {
		return nil, err
	}
	return boxes.List, nil
}

// Headlines are messages' subjects, senders, times and folders, in the
// order asked; ids not in the account are left out.
func (s *Service) Headlines(ctx context.Context, u User, account int64, ids []string) ([]jmap.Email, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return nil, err
	}
	r, _, err := s.run(ctx, a, jmap.Call("Email/get", map[string]any{"ids": ids,
		"properties": []string{"id", "subject", "from", "receivedAt", "mailboxIds", "keywords"}}, "g"))
	if err != nil {
		return nil, err
	}
	var g struct{ List []jmap.Email }
	if err := r.Get("g", &g); err != nil {
		return nil, err
	}
	return g.List, nil
}

// Sorting ops: where messages go or how they are marked.
const (
	SortMove    = "move"
	SortArchive = "archive"
	SortTrash   = "trash"
	SortRead    = "read"
	SortUnread  = "unread"
	SortFlag    = "flag"
	SortUnflag  = "unflag"
)

// SortOps are the ops Organise takes.
var SortOps = []string{SortMove, SortArchive, SortTrash, SortRead, SortUnread, SortFlag, SortUnflag}

// Organise moves or marks messages of one account in one request: move
// to the folder named by its id (to), archive or trash to the folders
// with those roles, or set and clear the read and flagged marks. A
// message the server will not change is reported by its id.
func (s *Service) Organise(ctx context.Context, u User, account int64, ids []string, op, to string) error {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return err
	}
	var patch map[string]any
	switch op {
	case SortMove, SortArchive, SortTrash:
		if op != SortMove {
			boxes, err := s.Mailboxes(ctx, u, account)
			if err != nil {
				return err
			}
			if to = roleIDs(boxes)[op]; to == "" {
				return fault.New(409, "no_"+op, "This mailbox has no "+map[string]string{SortArchive: "Archive", SortTrash: "Trash"}[op]+" folder")
			}
		}
		if to == "" {
			return fault.Invalid("no_folder", "Name the folder to move to")
		}
		patch = map[string]any{"mailboxIds": map[string]bool{to: true}}
	case SortRead, SortUnread:
		patch = map[string]any{"keywords/$seen": keyword(op == SortRead)}
	case SortFlag, SortUnflag:
		patch = map[string]any{"keywords/$flagged": keyword(op == SortFlag)}
	default:
		return fault.Invalid("bad_op", "Unknown way to sort mail: "+op)
	}
	update := map[string]any{}
	for _, id := range ids {
		update[id] = patch
	}
	r, _, err := s.run(ctx, a, jmap.Call("Email/set", map[string]any{"update": update}, "u"))
	if err != nil {
		return err
	}
	var set jmap.SetResult
	if err := r.Get("u", &set); err != nil {
		return err
	}
	return refused(set.Err())
}

// keyword is a keyword patch's value: true sets it, null clears it.
func keyword(on bool) any {
	if on {
		return true
	}
	return nil
}
