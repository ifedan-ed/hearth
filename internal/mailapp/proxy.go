package mailapp

import (
	"context"
	"encoding/json"
	"io"
	"strconv"

	"hearth/internal/jmap"
)

// The web app's JMAP goes through Hearth: it sends requests, uploads and
// downloads to the account's addresses under /api/v1/mail/accounts/{id},
// and Hearth passes them on with the account's sign-in (or answers them
// itself through the IMAP connector). The browser never holds a token or
// a password, and a request can only ever reach the person's own
// account's server. Which of the sign-in's accounts a request is for
// (the person's own, or a group mailbox: groups.go) is in the request
// itself, as JMAP has it, and the mail server judges it.

// BrowserSession is an account's JMAP session as the web app gets it: the
// server's own document with its URLs pointed at Hearth, and no push URL
// (new mail arrives on Hearth's event stream instead). It is asked of the
// mail server now, never the kept copy: the web app comes here when its
// own copy is out of date (the accounts the sign-in may use changed: a
// group mailbox came or went), and the page itself brings the kept one
// (Boot).
func (s *Service) BrowserSession(ctx context.Context, u User, id int64) (json.RawMessage, error) {
	c, a, err := s.conn(ctx, u, id)
	if err != nil {
		return nil, err
	}
	var sess *jmap.Session
	err = s.checked(ctx, a, func(jmap.Conn) error {
		// With group mailboxes off this is the kept copy, as it always
		// was: nothing asks for a fresher one.
		if r, ok := c.(refresher); ok && s.cfg.GroupMailboxes {
			r.Refresh()
		}
		var err error
		sess, err = c.Session(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return browserSession(sess, a.ID)
}

// accountPath is where an account's JMAP lives in Hearth's API.
func accountPath(id int64) string { return "/api/v1/mail/accounts/" + strconv.FormatInt(id, 10) }

func browserSession(sess *jmap.Session, id int64) (json.RawMessage, error) {
	var doc map[string]any
	if err := json.Unmarshal(sess.Raw, &doc); err != nil {
		return nil, err
	}
	base := accountPath(id)
	doc["apiUrl"] = base + "/jmap"
	doc["uploadUrl"] = base + "/upload/{accountId}"
	doc["downloadUrl"] = base + "/download/{accountId}/{blobId}?name={name}&type={type}"
	doc["eventSourceUrl"] = ""
	return json.Marshal(doc)
}

// API runs a JMAP request of the web app on one of the person's accounts.
func (s *Service) API(ctx context.Context, u User, id int64, request []byte) ([]byte, error) {
	if err := s.refuseHeldDestroy(ctx, u, request); err != nil {
		return nil, err
	}
	a, err := s.Account(ctx, u, id)
	if err != nil {
		return nil, err
	}
	var out []byte
	err = s.checked(ctx, a, func(c jmap.Conn) error {
		if err := s.checkGroupSender(ctx, u, a, c, request); err != nil {
			return err
		}
		var err error
		out, err = c.Do(ctx, request)
		return err
	})
	return out, err
}

// Upload stores a blob in one of the person's accounts.
func (s *Service) Upload(ctx context.Context, u User, id int64, accountID, contentType string, r io.Reader) (jmap.Blob, error) {
	a, err := s.Account(ctx, u, id)
	if err != nil {
		return jmap.Blob{}, err
	}
	var b jmap.Blob
	err = s.checked(ctx, a, func(c jmap.Conn) error {
		if err := s.listed(ctx, c, accountID); err != nil {
			return err
		}
		var err error
		b, err = c.Upload(ctx, accountID, contentType, r)
		return err
	})
	return b, err
}

// Download opens a blob of one of the person's accounts.
func (s *Service) Download(ctx context.Context, u User, id int64, accountID, blobID string) (io.ReadCloser, string, error) {
	a, err := s.Account(ctx, u, id)
	if err != nil {
		return nil, "", err
	}
	var rc io.ReadCloser
	var typ string
	err = s.checked(ctx, a, func(c jmap.Conn) error {
		if err := s.listed(ctx, c, accountID); err != nil {
			return err
		}
		var err error
		rc, typ, err = c.Download(ctx, accountID, blobID)
		return err
	})
	return rc, typ, err
}

// listed refuses a blob request for an account the connection's session
// does not list (a group mailbox the member was removed from) as what it
// is, "no longer available", instead of a failure of the mail server.
// With group mailboxes off the mail server answers every blob request
// itself, as it always did.
func (s *Service) listed(ctx context.Context, c jmap.Conn, accountID string) error {
	if !s.cfg.GroupMailboxes {
		return nil
	}
	sess, err := c.Session(ctx)
	if err != nil {
		return err
	}
	if _, ok := sess.Accounts[accountID]; !ok && accountID != sess.MailAccount() {
		return ErrNoGroupMailbox
	}
	return nil
}

// run is a server-side request on an account (jobs, invitations): the
// account's primary mail account id is filled in as "accountId" of every
// call, so callers need not fetch the session first.
func (s *Service) run(ctx context.Context, a MailAccount, calls ...jmap.Invocation) (*jmap.Response, string, error) {
	var r *jmap.Response
	var acct string
	err := s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		acct = sess.MailAccount()
		for i := range calls {
			var args map[string]any
			if err := json.Unmarshal(calls[i].Args, &args); err != nil {
				return err
			}
			if args == nil {
				args = map[string]any{}
			}
			args["accountId"] = acct
			calls[i] = jmap.Call(calls[i].Name, args, calls[i].ID)
		}
		using := jmap.Using
		if sess.Supports(jmap.CapSieve) {
			using = append(append([]string{}, using...), jmap.CapSieve)
		}
		r, err = jmap.Run(ctx, c, using, calls...)
		return err
	})
	return r, acct, err
}
