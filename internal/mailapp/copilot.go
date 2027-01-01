package mailapp

import (
	"context"
	"encoding/json"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/index/mailsrc"
	"hearth/internal/jmap"
)

// What the Copilot (internal/copilot) does with mail, as the person: read
// one message and save a draft. Both go through the person's own
// connections (run), so a mailbox that is not theirs cannot be named.

// MailText is one message as the Copilot reads it.
type MailText struct {
	Account    int64          `json:"account"`
	EmailID    string         `json:"emailId"`
	Subject    string         `json:"subject"`
	From       []jmap.Address `json:"from"`
	To         []jmap.Address `json:"to"`
	Cc         []jmap.Address `json:"cc"`
	ReceivedAt string         `json:"receivedAt"`
	// Text is the body; HTML says it is HTML (no plain part was sent).
	Text string `json:"text"`
	HTML bool   `json:"html"`
	// Attachments are the attached files' names.
	Attachments []string `json:"attachments"`
	// ReplyTo is where replies go, when the sender named it.
	ReplyTo []jmap.Address `json:"replyTo,omitempty"`
	// MessageID and References thread a reply to it (Draft.InReplyTo).
	MessageID  []string `json:"-"`
	References []string `json:"-"`
	// ListID: a mailing list's (List-Id): a reply to a list is rarely
	// one to draft.
	ListID string `json:"-"`
}

var errNoMail = fault.New(404, "not_found", "That message is not in your mail")

// ReadMail is one message of one of the person's mailboxes, its body
// fetched up to 200 KB.
func (s *Service) ReadMail(ctx context.Context, u User, account int64, emailID string) (MailText, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return MailText{}, err
	}
	r, _, err := s.run(ctx, a, jmap.Call("Email/get", map[string]any{
		"ids": []string{emailID},
		"properties": []string{"id", "subject", "from", "to", "cc", "replyTo", "receivedAt", "preview", "textBody", "htmlBody", "attachments", "bodyValues",
			"messageId", "references", "header:List-Id:asText"},
		// Text parts only: an HTML-only message's HTML is in textBody.
		"fetchTextBodyValues": true, "maxBodyValueBytes": 200000,
	}, "g"))
	if err != nil {
		return MailText{}, err
	}
	var g struct{ List []jmap.Email }
	if err := r.Get("g", &g); err != nil {
		return MailText{}, err
	}
	if len(g.List) == 0 {
		return MailText{}, errNoMail
	}
	e := g.List[0]
	text, html := e.Text()
	out := MailText{Account: account, EmailID: e.ID, Subject: e.Subject, From: e.From, To: e.To, Cc: e.Cc, ReceivedAt: e.ReceivedAt,
		Text: text, HTML: html, Attachments: fileNames(e), MessageID: e.MessageID, References: e.References, ListID: listIDOf(r)}
	if len(e.ReplyTo) > 0 {
		out.ReplyTo = e.ReplyTo
	}
	if out.Attachments == nil {
		out.Attachments = []string{}
	}
	return out, nil
}

// MailFiles are the files of one of the person's messages with the text
// the index read of them (none when their mail is not indexed).
func (s *Service) MailFiles(ctx context.Context, u User, account int64, emailID string) ([]mailsrc.FileText, error) {
	if _, err := s.Account(ctx, u, account); err != nil {
		return nil, err
	}
	if s.index == nil {
		return nil, nil
	}
	return s.index.FilesText(ctx, u.ID, account, emailID)
}

// Draft is a message to save in Drafts, plain text. InReplyTo and
// References (the replied-to message's ids) thread it as a reply.
type Draft struct {
	To         []jmap.Address
	Cc         []jmap.Address
	Subject    string
	Text       string
	InReplyTo  []string
	References []string
}

// listIDOf is the List-Id header the Email/get "g" asked for ("" when
// none).
func listIDOf(r *jmap.Response) string {
	var g struct {
		List []map[string]json.RawMessage
	}
	if r.Get("g", &g) != nil || len(g.List) == 0 {
		return ""
	}
	var v string
	_ = json.Unmarshal(g.List[0]["header:List-Id:asText"], &v)
	return strings.TrimSpace(v)
}

// SaveDraft puts a draft in the mailbox's Drafts folder, from the
// identity with the person's address (else the mailbox's first), and
// returns its id. Nothing is sent.
func (s *Service) SaveDraft(ctx context.Context, u User, account int64, d Draft) (string, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return "", err
	}
	r, _, err := s.run(ctx, a,
		jmap.Call("Mailbox/get", map[string]any{"properties": mailboxProps}, "m"),
		jmap.Call("Identity/get", map[string]any{}, "i"))
	if err != nil {
		return "", err
	}
	var boxes struct{ List []jmap.Mailbox }
	var ids struct{ List []jmap.Identity }
	if err := r.Get("m", &boxes); err != nil {
		return "", err
	}
	if err := r.Get("i", &ids); err != nil {
		return "", err
	}
	drafts := roleIDs(boxes.List)["drafts"]
	if drafts == "" {
		return "", fault.New(409, "no_drafts", "This mailbox has no Drafts folder")
	}
	var from *jmap.Identity
	for i := range ids.List {
		if from == nil || strings.EqualFold(ids.List[i].Email, u.Email) {
			from = &ids.List[i]
		}
	}
	email := map[string]any{
		"mailboxIds": map[string]bool{drafts: true},
		"keywords":   map[string]bool{"$seen": true, "$draft": true},
		"to":         d.To,
		"subject":    d.Subject,
		"bodyValues": map[string]any{"text": map[string]string{"value": d.Text}},
		"textBody":   []map[string]string{{"partId": "text", "type": "text/plain"}},
	}
	if from != nil {
		email["from"] = []jmap.Address{{Name: from.Name, Email: from.Email}}
	}
	if len(d.Cc) > 0 {
		email["cc"] = d.Cc
	}
	if len(d.InReplyTo) > 0 {
		email["inReplyTo"] = d.InReplyTo
		email["references"] = append(append([]string(nil), d.References...), d.InReplyTo...)
	}
	r, _, err = s.run(ctx, a, jmap.Call("Email/set", map[string]any{"create": map[string]any{"draft": email}}, "s"))
	if err != nil {
		return "", err
	}
	var set jmap.SetResult
	if err := r.Get("s", &set); err != nil {
		return "", err
	}
	if err := set.Err(); err != nil {
		return "", err
	}
	var made struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(set.Created["draft"], &made)
	return made.ID, nil
}
