package mailprov

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
)

// Ending a person's mail sign-ins at once (docs/mail-integration.md,
// section 6; Hearth Mail's POST /api/hearth/end-sign-ins).
//
// Hearth Mail asks Hearth about a mail program's app password and reuses
// a yes for five minutes. On 2026-12-10 a deleted person's phone password
// still opened their mailbox over IMAP for three and a half minutes for
// that reason. Now, when one of a person's app passwords is revoked or
// the person is disabled, deleted, wiped or signed out everywhere
// (auth.OnMailSigninsEnd), Hearth tells Hearth Mail for each of their
// mailboxes: it forgets those yeses, drops the mailbox's cached HTTP
// sign-ins and ends its push sessions (IMAP IDLE, ActiveSync Ping), so
// every mail program of the mailbox asks Hearth again on its next
// sign-in, and a revoked password is refused. The mailbox passwords made
// for phone profiles on other domains go with the profile's own at the
// same time (Kick); a disabled person's mailboxes are shut on the mail
// server itself (access.go).

// endSigninsTimeout bounds the whole round for one person: it runs after
// the change is saved, inside the request that made it.
const endSigninsTimeout = 5 * time.Second

// EndSignins tells Hearth Mail that the mailbox whose own address is
// account must have its app-password sign-ins checked again at once. An
// address that is no account there is no fault.
func (c *Client) EndSignins(ctx context.Context, account string) error {
	body, err := json.Marshal(map[string]string{"account": account})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/hearth/end-sign-ins", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	c.requests.Add(1)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	switch res.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusUnauthorized:
		return errors.New("mailprov: the mail server refused the provisioning key for ending sign-ins")
	default:
		return fmt.Errorf("%w: ending sign-ins HTTP %d", ErrUnavailable, res.StatusCode)
	}
}

// A lookup by former owner cannot find a mailbox that has moved. Name
// that mailbox directly. The request ending must not cancel revocation.
const kindEndSignins = "mail.end-sign-ins"

type pendingSignout struct {
	Account string    `json:"account"`
	Until   time.Time `json:"until"`
}

func (s *Service) endOwnershipSignins(ctx context.Context, address string) {
	if s.d.Client == nil || !s.d.Channel {
		return
	}
	until := time.Now().Add(5 * time.Minute)
	ctx = context.WithoutCancel(ctx)
	attempt, cancel := context.WithTimeout(ctx, endSigninsTimeout)
	err := s.d.Client.EndSignins(attempt, address)
	cancel()
	if err == nil {
		return
	}
	// The change is already committed. Retry a failed notification
	// only while the server may still remember a previous sign-in.
	s.d.Log.WarnContext(ctx, "mailprov: ending sign-ins after a mailbox change failed", "err", err)
	if s.d.Jobs != nil {
		queue, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		if _, err := s.d.Jobs.Enqueue(queue, kindEndSignins, "", pendingSignout{address, until}, time.Now()); err != nil {
			s.d.Log.ErrorContext(ctx, "mailprov: sign-out retry was not queued", "err", err)
		}
	}
}

func (s *Service) retrySignout(ctx context.Context, payload json.RawMessage) error {
	var change pendingSignout
	if err := json.Unmarshal(payload, &change); err != nil {
		return jobs.Permanent(err)
	}
	if change.Account == "" || !time.Now().Before(change.Until) {
		return nil
	}
	if s.d.Client == nil {
		return ErrUnavailable
	}
	return s.d.Client.EndSignins(ctx, change.Account)
}

// EndSignins ends the mail sign-ins of every mailbox the person owns (an
// auth.OnMailSigninsEnd listener: it runs after the change is saved and
// never fails it). A mailbox the mail server could not be told about is
// logged; its programs are refused once Hearth Mail's five minutes run
// out, as before.
func (s *Service) EndSignins(ctx context.Context, userID int64) {
	if s.d.Client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, endSigninsTimeout)
	defer cancel()
	s.Kick(ctx)
	boxes, err := store.New(s.d.Pool).OwnMailboxesOf(ctx, userID)
	if err != nil {
		s.d.Log.WarnContext(ctx, "mailprov: the person's mailboxes were not read to end their sign-ins", "user", userID, "err", err)
		return
	}
	for _, box := range boxes {
		if err := s.d.Client.EndSignins(ctx, box); err != nil {
			s.d.Log.WarnContext(ctx, "mailprov: Hearth Mail was not told to end a mailbox's sign-ins", "user", userID, "mailbox", box, "err", err)
		}
	}
}
