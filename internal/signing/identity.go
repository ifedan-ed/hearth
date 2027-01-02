package signing

// Who is signing: the identity check the sender chose for each signer.
//
//   - link: holding the link mailed to them (or shown to a Hearth account
//     in its inbox). The weakest check, and the usual one elsewhere.
//   - email_code: a six-digit code mailed to their address and typed on
//     the page. Passing binds the check to that browser (a cookie scoped
//     to the link), so a forwarded link alone does not open the document.
//   - account: signed in to Hearth as the signer's account; the way they
//     signed in (password, authenticator code, passkey) is recorded.
//
// SMS or WhatsApp codes would be one more method beside email_code
// (codeChannel below is the seam), but Hearth has no such channel, so none
// is offered (docs/signing-legal.md).
//
// Every attempt is in the audit trail: codes sent, wrong codes, the check
// passed. Guessing is held back by Hearth's one count of wrong tries
// (internal/auth/tries), per signer and per network.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
)

// The identity checks a sender can choose.
const (
	VerifyLink      = "link"
	VerifyEmailCode = "email_code"
	VerifyAccount   = "account"
)

// How long a mailed code works, and how soon another may be asked for.
const (
	codeLife  = 10 * time.Minute
	codeSpace = 30 * time.Second
)

// Refusals of the identity checks.
var (
	ErrVerifyFirst = fault.New(403, "verify_first", "Confirm who you are first")
	ErrCodeExpired = fault.Invalid("code_expired", "This code has expired. Ask for a new one.")
	ErrCodeWrong   = fault.Invalid("code_wrong", "That code is not right")
	ErrCodeTooSoon = fault.New(429, "code_too_soon", "A code was sent a moment ago. Wait a little before asking again.")
	ErrNoMail      = fault.Invalid("no_mail", "Mail is not set up on this server, so codes cannot be sent")
)

// Visitor is who opened a signing link, as the request carried it: the
// Hearth account signed in (none: UserID 0) and how it signed in, and the
// browser's proof of an earlier code check (its cookie).
type Visitor struct {
	UserID   int64
	Username string
	// SessionMethod is how the session signed in (internal/auth/session).
	SessionMethod string
	// AccountTOTP: the account has an authenticator app set up.
	AccountTOTP bool
	Proof       string
}

// verified reports whether the visitor has passed the signer's check.
func (ls *LinkSigner) verified() bool {
	sg := ls.signer
	switch sg.VerifyMethod {
	case VerifyLink:
		return true
	case VerifyEmailCode:
		if ls.visitor.Proof == "" || len(sg.BrowserHash) == 0 {
			return false
		}
		sum := sha256.Sum256([]byte(ls.visitor.Proof))
		return hmac.Equal(sum[:], sg.BrowserHash)
	case VerifyAccount:
		return sg.UserID != nil && ls.visitor.UserID == *sg.UserID
	}
	return false
}

// sessionWords names a way of signing in for the record.
func sessionWords(method string) string {
	switch method {
	case "password":
		return "password"
	case "password+totp":
		return "password and authenticator code"
	case "password+backup_code":
		return "password and backup code"
	case "password+passkey":
		return "password and passkey"
	case "passkey":
		return "passkey"
	}
	return method
}

// accountDetail is what the record says of an account check.
func (v Visitor) accountDetail() string {
	twoFA := "no authenticator app on the account"
	if v.AccountTOTP {
		twoFA = "authenticator app on the account"
	}
	return fmt.Sprintf("Signed in to Hearth as %s (%s; %s)", v.Username, sessionWords(v.SessionMethod), twoFA)
}

// maskEmail hides most of an address for the screens and the record:
// "jane@example.org" becomes "j***@example.org".
func maskEmail(a string) string {
	at := strings.LastIndexByte(a, '@')
	if at < 1 {
		return a
	}
	_, n := utf8.DecodeRuneInString(a)
	return a[:n] + "***" + a[at:]
}

// noteVerified records the first pass of a link or account check (a
// code check records itself as it passes).
func (s *Service) noteVerified(ctx context.Context, ls *LinkSigner, c Client) error {
	sg := ls.signer
	if sg.VerifiedAt != nil || !ls.verified() || sg.VerifyMethod == VerifyEmailCode {
		return nil
	}
	detail := ls.visitor.accountDetail()
	if sg.VerifyMethod == VerifyLink {
		detail = "Opened the signing link"
		if sg.Email != "" {
			detail += " mailed to " + maskEmail(sg.Email)
		}
	}
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	now := s.now()
	n, err := q.MarkSignerVerified(ctx, store.MarkSignerVerifiedParams{ID: sg.ID, VerifiedAt: &now, VerifyDetail: detail})
	if err != nil || n == 0 {
		return err
	}
	id := sg.ID
	if err := s.appendEvent(ctx, q, sg.RequestID, entry{signer: &id, kind: evVerified, actor: who(sg), client: c, detail: detail}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	ls.signer.VerifiedAt, ls.signer.VerifyDetail = &now, detail
	return nil
}

// codeChannel delivers a one-time code. Email is the one Hearth has; an
// SMS or WhatsApp sender would be another.
type codeChannel interface {
	// send delivers code to dest for the request named name.
	send(ctx context.Context, dest, name, code string) error
}

// emailCodes sends codes by mail, at once (the signer is waiting for it;
// the scheduler's retry would come too late to help).
type emailCodes struct {
	m Mailer
	// site is Hearth's address, for the mail's footer.
	site string
}

// send mails the code, naming the document without its extension
// ("Code to sign Service agreement").
func (e emailCodes) send(ctx context.Context, dest, name, code string) error {
	return e.m.Send(ctx, hmail.SigningCode(dest, code, bareName(name), codeLife, e.site))
}

// bareName is a document's name without a document extension
// ("Service agreement.pdf": "Service agreement"). Only known ones go: a
// name such as "Terms v2.1" keeps its dot.
func bareName(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return name
	}
	switch strings.ToLower(name[i:]) {
	case ".pdf", ".docx", ".doc", ".odt", ".rtf", ".txt":
		return name[:i]
	}
	return name
}

// codeKey is the key codes are hashed under: derived from the master key,
// so a copy of the database alone cannot test guesses offline.
func (s *Service) codeHash(signer int64, code string) []byte {
	k := hmac.New(sha256.New, s.d.MasterKey)
	k.Write([]byte("hearth signing code key"))
	m := hmac.New(sha256.New, k.Sum(nil))
	m.Write([]byte(strconv.FormatInt(signer, 10) + ":" + code))
	return m.Sum(nil)
}

// SendCode mails the link's signer a new code.
func (s *Service) SendCode(ctx context.Context, ls *LinkSigner, c Client) error {
	sg := ls.signer
	if sg.VerifyMethod != VerifyEmailCode {
		return fault.Invalid("no_code", "This signing link does not use a code")
	}
	if !s.mailOn() {
		return ErrNoMail
	}
	r, err := s.q.GetSignRequest(ctx, sg.RequestID)
	if err != nil {
		return err
	}
	if r.Status != "active" && r.Status != "completed" {
		return ErrClosed
	}
	last, err := s.q.LatestSignCode(ctx, sg.ID)
	if err == nil && s.now().Sub(last.SentAt) < codeSpace {
		return ErrCodeTooSoon
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	now := s.now()
	if _, err := s.q.AddSignCode(ctx, store.AddSignCodeParams{SignerID: sg.ID, CodeHash: s.codeHash(sg.ID, code), Destination: sg.Email,
		SentAt: now, ExpiresAt: now.Add(codeLife)}); err != nil {
		return err
	}
	if err := (emailCodes{s.d.Mailer, s.d.Origin}).send(ctx, sg.Email, r.Name, code); err != nil {
		s.d.Log.WarnContext(ctx, "signing: a code was not sent", "err", err)
		return fault.New(503, "code_not_sent", "The code could not be sent. Try again in a moment.")
	}
	id := sg.ID
	return s.recordEvent(ctx, sg.RequestID, entry{signer: &id, kind: evCodeSent, actor: "Hearth", client: c, detail: "Email code to " + maskEmail(sg.Email)})
}

// CheckCode checks a typed code; passing returns the proof the browser
// keeps (a cookie) so later requests from it count as verified.
func (s *Service) CheckCode(ctx context.Context, ls *LinkSigner, code string, c Client) (string, error) {
	sg := ls.signer
	if sg.VerifyMethod != VerifyEmailCode {
		return "", fault.Invalid("no_code", "This signing link does not use a code")
	}
	ip, _ := netip.ParseAddr(c.IP)
	try, err := s.d.Tries.Begin(ctx, tries.SignCode, strconv.FormatInt(sg.ID, 10), "", ip)
	if err != nil {
		return "", err
	}
	last, err := s.q.LatestSignCode(ctx, sg.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		try.Void(ctx)
		return "", ErrCodeExpired
	}
	if err != nil {
		try.Void(ctx)
		return "", err
	}
	if last.UsedAt != nil || !s.now().Before(last.ExpiresAt) {
		try.Void(ctx)
		return "", ErrCodeExpired
	}
	id := sg.ID
	code = strings.TrimSpace(strings.ReplaceAll(code, " ", ""))
	if !hmac.Equal(s.codeHash(sg.ID, code), last.CodeHash) {
		_ = s.q.FailSignCode(ctx, last.ID)
		_ = s.recordEvent(ctx, sg.RequestID, entry{signer: &id, kind: evVerifyFailed, actor: who(sg), client: c, detail: "Wrong email code"})
		return "", try.Wrong(ctx, ErrCodeWrong)
	}
	proofRaw := make([]byte, 32)
	if _, err := rand.Read(proofRaw); err != nil {
		return "", err
	}
	proof := base64.RawURLEncoding.EncodeToString(proofRaw)
	sum := sha256.Sum256([]byte(proof))
	now := s.now()
	detail := "Email code to " + maskEmail(sg.Email)
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	if err := q.UseSignCode(ctx, store.UseSignCodeParams{ID: last.ID, UsedAt: &now}); err != nil {
		return "", err
	}
	verifiedAt := sg.VerifiedAt
	if verifiedAt == nil {
		verifiedAt = &now
	}
	if err := q.SetSignerVerified(ctx, store.SetSignerVerifiedParams{ID: sg.ID, VerifiedAt: verifiedAt, VerifyDetail: detail, BrowserHash: sum[:]}); err != nil {
		return "", err
	}
	if err := s.appendEvent(ctx, q, sg.RequestID, entry{signer: &id, kind: evVerified, actor: who(sg), client: c, detail: detail}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	try.Right(ctx)
	return proof, nil
}

// WithProof is the visitor with a browser proof just earned (the answer to
// a passed code check is made as the next request will see it).
func (ls *LinkSigner) WithProof(proof string) Visitor {
	v := ls.visitor
	v.Proof = proof
	return v
}
