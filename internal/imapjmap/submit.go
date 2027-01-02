package imapjmap

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"hearth/internal/jmap"
)

// EmailSubmission/set over SMTP. Submissions go out at once: send later
// is Hearth's scheduler, which submits at the chosen second, so no hold
// (FUTURERELEASE) is offered. A submission is "final" as soon as the SMTP
// server took it; there is nothing to undo or look up later, so
// EmailSubmission/get and /query answer empty.

type submissionCreate struct {
	IdentityID string `json:"identityId"`
	EmailID    string `json:"emailId"`
	Envelope   *struct {
		MailFrom struct {
			Email string `json:"email"`
		} `json:"mailFrom"`
		RcptTo []struct {
			Email string `json:"email"`
		} `json:"rcptTo"`
	} `json:"envelope"`
}

func (c *Conn) submissionSet(ctx context.Context, x *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		Create                map[string]submissionCreate           `json:"create"`
		Update                map[string]json.RawMessage            `json:"update"`
		Destroy               []string                              `json:"destroy"`
		OnSuccessUpdateEmail  map[string]map[string]json.RawMessage `json:"onSuccessUpdateEmail"`
		OnSuccessDestroyEmail []string                              `json:"onSuccessDestroyEmail"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	if err := c.listFolders(ctx, false); err != nil {
		return reply{}, err
	}
	created := map[string]map[string]any{}
	notCreated := map[string]any{}
	notUpdated := map[string]any{}
	for id := range args.Update {
		notUpdated[id] = setErr("cannotUnsend", "a message sent over SMTP cannot be taken back")
	}
	notDestroyed := map[string]any{}
	for _, id := range args.Destroy {
		notDestroyed[id] = setErr("notFound", "")
	}
	sentEmail := map[string]string{} // submission key -> email id
	for key, s := range args.Create {
		emailID, ok := x.id(s.EmailID)
		if !ok {
			notCreated[key] = setErr("invalidProperties", "unknown emailId")
			continue
		}
		idn, ok := c.identity(s.IdentityID)
		if !ok {
			notCreated[key] = setErr("invalidProperties", "unknown identityId")
			continue
		}
		ref, ok := parseEmailID(emailID)
		m, err := c.find(ctx, emailID)
		if err != nil {
			return reply{}, err
		}
		if !ok || m == nil {
			notCreated[key] = setErr("invalidProperties", "the message is not here")
			continue
		}
		data, _, err := c.messageBlob(ctx, ref, "")
		if err != nil {
			return reply{}, err
		}
		from := idn.Email
		var rcpts []string
		if s.Envelope != nil {
			if s.Envelope.MailFrom.Email != "" {
				from = s.Envelope.MailFrom.Email
			}
			for _, r := range s.Envelope.RcptTo {
				rcpts = append(rcpts, r.Email)
			}
		} else {
			rcpts = recipients(m)
		}
		if len(rcpts) == 0 {
			notCreated[key] = setErr("noRecipients", "")
			continue
		}
		if err := c.sendSMTP(ctx, from, rcpts, withoutBcc(data)); err != nil {
			var se *smtp.SMTPError
			if errors.As(err, &se) {
				notCreated[key] = setErr("forbiddenToSend", se.Message)
				continue
			}
			return reply{}, err
		}
		var b [8]byte
		_, _ = rand.Read(b[:])
		subID := "S" + hex.EncodeToString(b[:])
		created[key] = map[string]any{"id": subID, "sendAt": utc(time.Now()), "undoStatus": "final", "threadId": nil}
		sentEmail[key] = emailID
	}
	x.record(created)
	out := reply{name: "EmailSubmission/set", args: map[string]any{"accountId": c.account, "oldState": "1", "newState": "1",
		"created": created, "notCreated": notCreated, "updated": map[string]any{}, "notUpdated": notUpdated,
		"destroyed": []string{}, "notDestroyed": notDestroyed}}
	// onSuccess...: the implicit Email/set (RFC 8621 7.5).
	follow := setArgs{Update: map[string]map[string]json.RawMessage{}}
	for k, p := range args.OnSuccessUpdateEmail {
		emailID, ok := sentEmail[strings.TrimPrefix(k, "#")]
		if !strings.HasPrefix(k, "#") {
			emailID, ok = k, true
		}
		if !ok {
			continue
		}
		if c.cfg.SentByServer && c.movesToSent(emailID, p) {
			// The server keeps its own copy of what it sent: the draft goes,
			// so Sent holds the message once.
			follow.Destroy = append(follow.Destroy, emailID)
			continue
		}
		follow.Update[emailID] = p
	}
	for _, k := range args.OnSuccessDestroyEmail {
		if id, ok := sentEmail[strings.TrimPrefix(k, "#")]; ok {
			follow.Destroy = append(follow.Destroy, id)
		}
	}
	if len(follow.Update) > 0 || len(follow.Destroy) > 0 {
		old := stateString(c.tag, c.acct.seq)
		res, err := c.applySet(ctx, x, follow)
		if err != nil {
			// The mail has gone; only its filing in Sent failed (the IMAP
			// connection was lost meanwhile). An error here would say it was
			// not sent, and the person, or the job of a scheduled message,
			// would send it again.
			return out, nil
		}
		out.extra = []jmap.Invocation{jmap.Call("Email/set", c.setAnswer(old, res), "")}
	}
	return out, nil
}

// movesToSent says whether a patch files the message in Sent.
func (c *Conn) movesToSent(emailID string, p map[string]json.RawMessage) bool {
	sent := c.acct.folderByRole("sent")
	if sent == nil {
		return false
	}
	v, ok := p["mailboxIds/"+sent.id]
	return ok && string(v) == "true"
}

// recipients is everyone the message is addressed to, once.
func recipients(m *message) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]jmap.Address{m.to, m.cc, m.bcc} {
		for _, a := range list {
			k := strings.ToLower(a.Email)
			if k != "" && !seen[k] {
				seen[k] = true
				out = append(out, a.Email)
			}
		}
	}
	return out
}

// sendSMTP hands one message to the submission server.
func (c *Conn) sendSMTP(ctx context.Context, from string, to []string, data []byte) error {
	s := c.cfg.SMTP
	raw, err := c.cfg.dial(ctx, s.addr())
	if err != nil {
		return fmt.Errorf("the SMTP server is not reachable: %w", err)
	}
	_ = raw.SetDeadline(time.Now().Add(c.cfg.Timeout + time.Duration(len(data)/(64<<10))*time.Second))
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Now()) })
	defer stop()
	tc := c.cfg.tlsFor(s.Host)
	var cl *smtp.Client
	switch s.Security {
	case TLS:
		cl = smtp.NewClient(tls.Client(raw, tc))
	case StartTLS:
		cl, err = smtp.NewClientStartTLS(raw, tc)
		if err != nil {
			raw.Close()
			return fmt.Errorf("the SMTP server's TLS failed: %w", err)
		}
	default:
		cl = smtp.NewClient(raw)
	}
	defer cl.Close()
	if err := cl.Hello("hearth"); err != nil {
		return err
	}
	if err := c.smtpAuth(ctx, cl); err != nil {
		return err
	}
	if err := cl.SendMail(from, to, bytes.NewReader(data)); err != nil {
		return err
	}
	// The message is the server's now; a failed QUIT changes nothing (some
	// servers just hang up). Reported as a failure, it was sent again.
	_ = cl.Quit()
	return nil
}

func (c *Conn) smtpAuth(ctx context.Context, cl *smtp.Client) error {
	a := c.cfg.SMTP.Auth
	if a.Token != nil {
		var refusal error
		for attempt := 0; attempt < 2; attempt++ {
			tok, err := a.Token(ctx, attempt > 0)
			if err != nil {
				return err
			}
			refusal = smtpSignInError(cl.Auth(xoauth2(a.Username, tok)))
			if !errors.Is(refusal, jmap.ErrUnauthorized) {
				return refusal
			}
		}
		return refusal
	}
	var mech sasl.Client
	if ok, _ := cl.Extension("AUTH"); ok && !cl.SupportsAuth("PLAIN") && cl.SupportsAuth("LOGIN") {
		mech = sasl.NewLoginClient(a.Username, a.Password)
	} else {
		mech = sasl.NewPlainClient("", a.Username, a.Password)
	}
	return smtpSignInError(cl.Auth(mech))
}

// smtpSignInError is signInError for SMTP, where a refusal for good is a
// code from 500. Any other keeps only its words: as an SMTPError it would
// read as a refusal of the message.
func smtpSignInError(err error) error {
	var se *smtp.SMTPError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &se) && se.Code >= 500:
		return fmt.Errorf("%w: %v", jmap.ErrUnauthorized, err)
	}
	return fmt.Errorf("the SMTP server could not sign in just now: %v", err)
}

func (c *Conn) submissionGet(_ context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		IDs []string `json:"ids"`
	}
	_ = decode(raw, &args)
	nf := args.IDs
	if nf == nil {
		nf = []string{}
	}
	return reply{name: "EmailSubmission/get", args: map[string]any{"accountId": c.account, "state": "1", "list": []any{}, "notFound": nf}}, nil
}

func (c *Conn) submissionQuery(context.Context, *exchange, json.RawMessage) (reply, error) {
	return reply{name: "EmailSubmission/query", args: map[string]any{"accountId": c.account, "queryState": "1", "canCalculateChanges": false,
		"position": 0, "ids": []string{}, "total": 0}}, nil
}
