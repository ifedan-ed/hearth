// Package jmap is the mail protocol Hearth speaks with every mailbox
// (RFC 8620 core, RFC 8621 mail): the wire types, and Conn, one signed-in
// mail account, whatever server is behind it.
//
// Two kinds of Conn exist. HTTPConn talks JMAP to a JMAP server (Hearth Mail,
// Stalwart, Fastmail). internal/imapjmap answers the same requests itself
// from an IMAP and SMTP server (Gmail, Outlook, Dovecot), so the web app,
// the jobs and the indexer never need to know which kind an account is.
//
// Requests and responses go through as raw JSON wherever Hearth only
// passes them on (the web app's requests): decoding and re-encoding them
// would cost time and could drop properties Hearth does not know.
package jmap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Capabilities Hearth uses.
const (
	CapCore       = "urn:ietf:params:jmap:core"
	CapMail       = "urn:ietf:params:jmap:mail"
	CapSubmission = "urn:ietf:params:jmap:submission"
	CapVacation   = "urn:ietf:params:jmap:vacationresponse"
	CapSieve      = "urn:ietf:params:jmap:sieve"
)

// Using is the capability list for ordinary mail requests.
var Using = []string{CapCore, CapMail, CapSubmission}

// Errors a Conn returns. Everything else is a transport or server error,
// shown to people as "not reachable".
var (
	// ErrUnauthorized: the server refused the sign-in even after a renewal.
	// The account needs signing in again; nothing else will fix it.
	ErrUnauthorized = errors.New("the mail server refused the sign-in")
	// ErrNoPush: the server offers no push; the caller polls instead.
	ErrNoPush = errors.New("the mail server offers no push")
)

// Session is the JMAP session object (RFC 8620 2). Raw keeps the server's
// own JSON so it can be handed on with only its URLs replaced.
type Session struct {
	Capabilities    map[string]json.RawMessage `json:"capabilities"`
	Accounts        map[string]Account         `json:"accounts"`
	PrimaryAccounts map[string]string          `json:"primaryAccounts"`
	Username        string                     `json:"username"`
	APIURL          string                     `json:"apiUrl"`
	DownloadURL     string                     `json:"downloadUrl"`
	UploadURL       string                     `json:"uploadUrl"`
	EventSourceURL  string                     `json:"eventSourceUrl"`
	State           string                     `json:"state"`
	Raw             json.RawMessage            `json:"-"`
}

// Account is one entry of a session's accounts.
type Account struct {
	Name                string                     `json:"name"`
	IsPersonal          bool                       `json:"isPersonal"`
	IsReadOnly          bool                       `json:"isReadOnly"`
	AccountCapabilities map[string]json.RawMessage `json:"accountCapabilities"`
}

// MailAccount is the id of the session's primary mail account.
func (s *Session) MailAccount() string { return s.PrimaryAccounts[CapMail] }

// MailAccounts are the ids of every account of the session that holds
// mail: the person's own (MailAccount) and the others their sign-in may
// use, a group's or a shared mailbox (RFC 8620 1.6.2: one sign-in, several
// accounts).
func (s *Session) MailAccounts() []string {
	out := make([]string, 0, len(s.Accounts))
	for id, a := range s.Accounts {
		if _, ok := a.AccountCapabilities[CapMail]; ok {
			out = append(out, id)
		}
	}
	return out
}

// HoldsMail says whether id is one of the session's accounts with mail.
func (s *Session) HoldsMail(id string) bool {
	a, ok := s.Accounts[id]
	if !ok {
		return false
	}
	_, ok = a.AccountCapabilities[CapMail]
	return ok
}

// Supports says whether the server offers a capability.
func (s *Session) Supports(capability string) bool {
	_, ok := s.Capabilities[capability]
	return ok
}

// ParseSession decodes a session object and keeps its raw JSON.
func ParseSession(raw []byte) (*Session, error) {
	var s Session
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("jmap: bad session: %w", err)
	}
	if s.MailAccount() == "" {
		return nil, errors.New("jmap: the session has no mail account")
	}
	s.Raw = append(json.RawMessage(nil), raw...)
	return &s, nil
}

// Invocation is one method call or response: [name, arguments, call id].
type Invocation struct {
	Name string
	Args json.RawMessage
	ID   string
}

// Call builds an invocation from Go arguments.
func Call(name string, args any, id string) Invocation {
	raw, err := json.Marshal(args)
	if err != nil {
		// Arguments are maps and structs built in code; a failure here is
		// a programming error, not something a caller can handle.
		panic(fmt.Sprintf("jmap: %s arguments: %v", name, err))
	}
	return Invocation{Name: name, Args: raw, ID: id}
}

// MarshalJSON writes the three-element array RFC 8620 3.2 defines.
func (i Invocation) MarshalJSON() ([]byte, error) {
	args := i.Args
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	return json.Marshal([3]any{i.Name, args, i.ID})
}

// UnmarshalJSON reads the three-element array.
func (i *Invocation) UnmarshalJSON(b []byte) error {
	var parts [3]json.RawMessage
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}
	if err := json.Unmarshal(parts[0], &i.Name); err != nil {
		return err
	}
	if err := json.Unmarshal(parts[2], &i.ID); err != nil {
		return err
	}
	i.Args = parts[1]
	return nil
}

// Request is a JMAP request object.
type Request struct {
	Using       []string     `json:"using"`
	MethodCalls []Invocation `json:"methodCalls"`
}

// Response is a JMAP response object.
type Response struct {
	MethodResponses []Invocation `json:"methodResponses"`
	SessionState    string       `json:"sessionState,omitempty"`
}

// MethodError is a method-level error (an "error" response, RFC 8620 3.6.2).
type MethodError struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

func (e *MethodError) Error() string {
	if e.Description != "" {
		return e.Type + ": " + e.Description
	}
	return e.Type
}

// Get decodes the response of call id into out; an error response comes
// back as a *MethodError. When a call produced two responses (an
// EmailSubmission/set with onSuccessUpdateEmail also answers Email/set),
// the first is the one asked for.
func (r *Response) Get(id string, out any) error {
	for _, m := range r.MethodResponses {
		if m.ID != id {
			continue
		}
		if m.Name == "error" {
			var e MethodError
			_ = json.Unmarshal(m.Args, &e)
			return &e
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(m.Args, out)
	}
	return fmt.Errorf("jmap: no response for call %q", id)
}

// StateChange is a push event's payload: account id to type to state.
type StateChange map[string]map[string]string

// Blob is an uploaded blob (RFC 8620 6.1).
type Blob struct {
	AccountID string `json:"accountId"`
	BlobID    string `json:"blobId"`
	Type      string `json:"type"`
	Size      int64  `json:"size"`
}

// Conn is one signed-in mail account. It is safe for concurrent use.
type Conn interface {
	// Session is the account's session. Its URLs are the server's own and
	// are not for callers: requests go through the methods below.
	Session(ctx context.Context) (*Session, error)
	// Do runs one JMAP request (a Request object as JSON) and returns the
	// Response object as JSON.
	Do(ctx context.Context, request []byte) ([]byte, error)
	// Upload stores bytes as a blob of the JMAP account.
	Upload(ctx context.Context, accountID, contentType string, r io.Reader) (Blob, error)
	// Download opens a blob: its bytes and its media type.
	Download(ctx context.Context, accountID, blobID string) (io.ReadCloser, string, error)
	// Watch calls onChange whenever something of the given types changed,
	// until ctx ends or the stream fails (the caller reconnects with
	// backoff). ErrNoPush means the account cannot be followed this way.
	Watch(ctx context.Context, types []string, onChange func(StateChange)) error
	// Close releases connections the Conn holds.
	Close() error
}

// Run sends calls on c and decodes the response.
func Run(ctx context.Context, c Conn, using []string, calls ...Invocation) (*Response, error) {
	body, err := json.Marshal(Request{Using: using, MethodCalls: calls})
	if err != nil {
		return nil, err
	}
	raw, err := c.Do(ctx, body)
	if err != nil {
		return nil, err
	}
	var r Response
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("jmap: bad response: %w", err)
	}
	return &r, nil
}

// SetError is one entry of notCreated, notUpdated or notDestroyed.
type SetError struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

// SetResult is the part of a /set response callers check.
type SetResult struct {
	NewState     string                     `json:"newState"`
	Created      map[string]json.RawMessage `json:"created"`
	Updated      map[string]json.RawMessage `json:"updated"`
	Destroyed    []string                   `json:"destroyed"`
	NotCreated   map[string]SetError        `json:"notCreated"`
	NotUpdated   map[string]SetError        `json:"notUpdated"`
	NotDestroyed map[string]SetError        `json:"notDestroyed"`
}

// Err is the first refusal in the result, or nil when everything was done.
func (s SetResult) Err() error {
	for _, m := range []map[string]SetError{s.NotCreated, s.NotUpdated, s.NotDestroyed} {
		for id, e := range m {
			msg := e.Description
			if msg == "" {
				msg = e.Type
			}
			return fmt.Errorf("the mail server refused %s: %s", id, msg)
		}
	}
	return nil
}

// CreatedID is the server id of the object created under key.
func (s SetResult) CreatedID(key string) string {
	var v struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(s.Created[key], &v)
	return v.ID
}

// Ref is a result reference (RFC 8620 3.7), the value of a "#name" argument.
type Ref struct {
	ResultOf string `json:"resultOf"`
	Name     string `json:"name"`
	Path     string `json:"path"`
}

// Address as JMAP has it.
type Address struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// Mailbox is the part of a Mailbox object Hearth's server side reads.
type Mailbox struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ParentID     string `json:"parentId,omitempty"`
	Role         string `json:"role,omitempty"`
	TotalEmails  int    `json:"totalEmails"`
	UnreadEmails int    `json:"unreadEmails"`
}

// Identity is a sending identity.
type Identity struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	ReplyTo       []Address `json:"replyTo,omitempty"`
	TextSignature string    `json:"textSignature,omitempty"`
	HTMLSignature string    `json:"htmlSignature,omitempty"`
}

// BodyPart is a body part reference of an Email.
type BodyPart struct {
	PartID      string `json:"partId,omitempty"`
	BlobID      string `json:"blobId,omitempty"`
	Size        int64  `json:"size"`
	Name        string `json:"name,omitempty"`
	Type        string `json:"type"`
	Disposition string `json:"disposition,omitempty"`
	Cid         string `json:"cid,omitempty"`
}

// BodyValue is a decoded text part.
type BodyValue struct {
	Value       string `json:"value"`
	IsTruncated bool   `json:"isTruncated,omitempty"`
}

// Email is the part of an Email object Hearth's server side reads (the
// web app reads whatever it asks for).
type Email struct {
	ID         string          `json:"id"`
	BlobID     string          `json:"blobId,omitempty"`
	ThreadID   string          `json:"threadId"`
	MailboxIDs map[string]bool `json:"mailboxIds"`
	Keywords   map[string]bool `json:"keywords"`
	From       []Address       `json:"from"`
	To         []Address       `json:"to"`
	Cc         []Address       `json:"cc"`
	Bcc        []Address       `json:"bcc"`
	ReplyTo    []Address       `json:"replyTo"`
	Subject    string          `json:"subject"`
	// HasAttachment is the server's own judgement (RFC 8621 4.1.4).
	HasAttachment bool                 `json:"hasAttachment,omitempty"`
	ReceivedAt    string               `json:"receivedAt"`
	SentAt        string               `json:"sentAt,omitempty"`
	Preview       string               `json:"preview"`
	MessageID     []string             `json:"messageId"`
	InReplyTo     []string             `json:"inReplyTo"`
	References    []string             `json:"references"`
	TextBody      []BodyPart           `json:"textBody"`
	HTMLBody      []BodyPart           `json:"htmlBody"`
	Attachments   []BodyPart           `json:"attachments"`
	BodyValues    map[string]BodyValue `json:"bodyValues"`
}

// Text is the email's text: its text parts joined, and whether that is
// HTML (RFC 8621 puts the HTML part in textBody when a message has no
// plain alternative). Without body values the server's preview is all the
// text there is. A plain part that is really an HTML document (some
// senders label their HTML text/plain) counts as HTML too.
func (e Email) Text() (string, bool) {
	var parts []string
	html := false
	for _, p := range e.TextBody {
		if v, ok := e.BodyValues[p.PartID]; ok && strings.TrimSpace(v.Value) != "" {
			parts = append(parts, v.Value)
			if strings.EqualFold(p.Type, "text/html") || LooksLikeHTML(v.Value) {
				html = true
			}
		}
	}
	if len(parts) == 0 {
		return e.Preview, false
	}
	return strings.Join(parts, "\n\n"), html
}

// Files are the email's files: what the server lists as attachments, and
// the pictures and documents a sender put between two paragraphs, which
// RFC 8621 counts to the body instead (an iPhone sends photos so). Each
// part once, in order; the HTML body must have been asked for to have
// those of a message with both bodies.
func (e Email) Files() []BodyPart {
	var out []BodyPart
	seen := map[string]bool{}
	for _, list := range [][]BodyPart{e.TextBody, e.HTMLBody, e.Attachments} {
		for _, p := range list {
			key := p.PartID + "|" + p.BlobID
			if seen[key] {
				continue
			}
			seen[key] = true
			if p.BlobID != "" && (p.Disposition == "attachment" || p.Name != "" || !strings.HasPrefix(strings.ToLower(p.Type), "text/")) {
				out = append(out, p)
			}
		}
	}
	return out
}

// htmlDocument finds a document's start: a doctype or <html> at the
// beginning, or an <html ...> ... </html> pair anywhere.
var (
	htmlStart    = regexp.MustCompile(`(?i)^\s*(?:<!doctype\s+html|<html[\s>])`)
	htmlDocument = regexp.MustCompile(`(?is)<html[\s>].*</html\s*>`)
)

// LooksLikeHTML says whether a "text/plain" body is really an HTML
// document, the same test as the web app's (web/src/screens/mail/core/
// html.ts looksLikeHtml). Text that merely mentions a tag stays text.
func LooksLikeHTML(text string) bool {
	return htmlStart.MatchString(text) || htmlDocument.MatchString(text)
}

// Changes is an Email/changes or Mailbox/changes answer.
type Changes struct {
	OldState       string   `json:"oldState"`
	NewState       string   `json:"newState"`
	HasMoreChanges bool     `json:"hasMoreChanges"`
	Created        []string `json:"created"`
	Updated        []string `json:"updated"`
	Destroyed      []string `json:"destroyed"`
}

// IsCannotCalculate says whether err is the server saying a state is too
// old to compute changes from: the caller starts over from a full listing.
func IsCannotCalculate(err error) bool {
	var me *MethodError
	return errors.As(err, &me) && me.Type == "cannotCalculateChanges"
}
