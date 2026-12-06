package mailchannel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"hearth/internal/auth"
	"hearth/internal/fault"
)

// A mail program's sign-in (docs/mail-integration.md, section 6): IMAP,
// SMTP, POP3, ManageSieve, ActiveSync and the rest sign in to Hearth
// Mail with a Hearth app password of the Mail scope. Hearth Mail does
// not hold it; it asks here, and remembers a yes for five minutes by a
// hash. Hearth remembers nothing: a revoked password is refused at the
// next question.

// Signin is what the channel asks of sign-in (internal/auth): the one
// check of an app password, with its counting of wrong tries and its
// audit entry.
type Signin interface {
	MailSignin(ctx context.Context, c auth.Client, login string, ownerID, mailboxID int64, secret, protocol string) error
}

// maxAuthBody bounds a sign-in question: a login, a password, two words.
const maxAuthBody = 8 << 10

// authRequest is the question, as the contract writes it.
type authRequest struct {
	Login    string `json:"login"`
	Secret   string `json:"secret"`
	Protocol string `json:"protocol"`
	RemoteIP string `json:"remoteIp"`
}

// auth answers POST /internal/mail/auth: 200 with the mailbox's address
// when the secret is a Mail app password of the mailbox's owner; 401
// "invalid" for everything else a client could have typed (an unknown
// login, a wrong password, the account's own password, a password made
// for files), one answer for all; 429 "locked" with Retry-After while
// Hearth's count of wrong tries holds this password or network back.
func (s *server) auth(w http.ResponseWriter, r *http.Request) {
	var in authRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAuthBody)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "bad_request")
		return
	}
	// The program's own address: wrong tries are counted against its
	// network, and the audit entry names it. Hearth Mail always knows it.
	ip, err := netip.ParseAddr(in.RemoteIP)
	if err != nil || in.Login == "" || in.Secret == "" || !slices.Contains(auth.MailProtocols, in.Protocol) {
		fail(w, http.StatusBadRequest, "bad_request")
		return
	}
	owner, err := s.d.Mail.SigninOwner(r.Context(), in.Login)
	if err != nil {
		s.broken(w, r, "finding the mailbox's owner", err)
		return
	}
	// A login that is nobody's mailbox is still judged (owner 0 matches
	// no password), so it is counted and answered as any wrong try. The
	// log says which it was: to the mail program both read as a wrong
	// password, and an admin looking for why a mailbox is refused must be
	// able to tell "no owner in Hearth" from "wrong password".
	if owner.UserID == 0 {
		s.d.Log.InfoContext(r.Context(), "mail channel: a sign-in to a mailbox that has no owner in Hearth", "login", in.Login, "protocol", in.Protocol)
	}
	mailbox := owner.Address
	err = s.d.Signin.MailSignin(r.Context(), auth.Client{IP: ip.Unmap(), UserAgent: "Mail program (" + in.Protocol + ")"}, in.Login, owner.UserID, owner.MailboxID, in.Secret, in.Protocol)
	var f *fault.Error
	switch {
	case err == nil:
		answer(w, http.StatusOK, struct {
			Account string   `json:"account"`
			Scopes  []string `json:"scopes"`
		}{Account: mailbox, Scopes: []string{auth.ScopeMail}})
	case errors.As(err, &f) && f.Status == http.StatusTooManyRequests:
		// Whole seconds, rounded up: a client told to wait 0 would ask
		// again at once.
		w.Header().Set("Retry-After", strconv.FormatInt(int64((f.RetryAfter+time.Second-1)/time.Second), 10))
		fail(w, http.StatusTooManyRequests, "locked")
	case errors.As(err, &f) && f.Status == http.StatusServiceUnavailable:
		// Wrong tries cannot be counted now (Valkey away): no answer,
		// which Hearth Mail treats as a temporary failure, never a yes.
		fail(w, http.StatusServiceUnavailable, "unavailable")
	case errors.As(err, &f) && f.Status < 500:
		// Wrong, or the account is disabled: nothing more is told.
		fail(w, http.StatusUnauthorized, "invalid")
	default:
		s.broken(w, r, "the sign-in check", err)
	}
}
