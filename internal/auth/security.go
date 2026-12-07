package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/totp"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/qrsvg"
)

// lowerB32 writes random codes people type: lower-case base32 has no 0/1/8
// to confuse with o/l/b.
var lowerB32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func randomCode(bytes int) string {
	b := make([]byte, bytes)
	_, _ = rand.Read(b)
	return lowerB32.EncodeToString(b)
}

// group splits s with dashes every n characters, for reading aloud.
func group(s string, n int) string {
	var parts []string
	for len(s) > n {
		parts = append(parts, s[:n])
		s = s[n:]
	}
	return strings.Join(append(parts, s), "-")
}

// normalizeCode accepts a code as typed: any case, with or without dashes
// and spaces.
func normalizeCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(code)))
}

// ---------------------------------------------------------------- TOTP --

// TOTPSetup is what the person scans or types into their app.
type TOTPSetup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
	// QR is an SVG image of URI.
	QR string `json:"qr"`
}

// BeginTOTP makes a new secret, kept aside until ConfirmTOTP proves the app
// has it: setting up a second factor nobody can produce would lock the
// person out.
func (s *Service) BeginTOTP(ctx context.Context, userID int64) (TOTPSetup, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return TOTPSetup{}, err
	}
	secret, err := totp.NewSecret()
	if err != nil {
		return TOTPSetup{}, err
	}
	sealed, err := s.box.Seal(secret, totpContext(userID))
	if err != nil {
		return TOTPSetup{}, err
	}
	if err := store.New(s.pool).SetTOTPPending(ctx, store.SetTOTPPendingParams{ID: userID, TotpPendingEnc: sealed}); err != nil {
		return TOTPSetup{}, err
	}
	uri := totp.URI(secret, Issuer, row.Username)
	svg, err := qrsvg.Draw(uri)
	if err != nil {
		return TOTPSetup{}, err
	}
	return TOTPSetup{Secret: group(totp.Encode(secret), 4), URI: uri, QR: svg}, nil
}

// ConfirmTOTP turns TOTP on once a code from the new secret is right. On a
// first second factor it also makes backup codes and returns them.
func (s *Service) ConfirmTOTP(ctx context.Context, userID int64, code string) ([]string, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row.TotpPendingEnc == nil {
		return nil, fault.Conflict("totp_not_started", "Start again")
	}
	secret, err := s.box.Open(row.TotpPendingEnc, totpContext(userID))
	if err != nil {
		return nil, err
	}
	step, ok := totp.Check(secret, code, now())
	if !ok {
		return nil, errWrongTwo
	}
	var codes []string
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.EnableTOTP(ctx, store.EnableTOTPParams{ID: userID, TotpLastStep: step}); err != nil {
			return err
		}
		if codes, err = s.ensureBackupCodes(ctx, q, userID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actorOf(row), audit.TOTPEnabled, target(row), nil)
	})
	if err != nil {
		return nil, err
	}
	s.NotifySecurity(ctx, userID, "Two-factor authentication with an app was turned on")
	return codes, nil
}

// DisableTOTP turns TOTP off.
func (s *Service) DisableTOTP(ctx context.Context, userID int64) error {
	row, err := s.user(ctx, userID)
	if err != nil {
		return err
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.DisableTOTP(ctx, userID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actorOf(row), audit.TOTPDisabled, target(row), nil)
	})
	if err == nil {
		s.NotifySecurity(ctx, userID, "Two-factor authentication with an app was turned off")
	}
	return err
}

// -------------------------------------------------------- backup codes --

// Backup codes are second factors kept for the day the phone is lost.
// Ten of them, each 80 random bits shown as xxxx-xxxx-xxxx-xxxx, kept
// only as an HMAC-SHA-256 under a key derived from the master key, with
// the account's id in the message (backup_codes.version 2): a copy of
// the database alone neither shows a code nor lets one be searched for,
// and the same code on two accounts has two hashes.
//
// Codes made before 2026-12-04 were 50 bits kept as a bare SHA-256
// (version 1), which a database copy gave up to an offline search in
// hours. They keep working until used or replaced: the row's version
// says which rule it was made by, and a typed code is checked against a
// row only by that rule (UseBackupCode).
const (
	backupCodeCount = 10
	// backupCodeBytes random bytes make a code: 10 bytes, 16 letters.
	backupCodeBytes = 10
)

// backupHashV1 is the hash of the codes made before 2026-12-04.
func backupHashV1(code string) []byte {
	sum := sha256.Sum256([]byte(normalizeCode(code)))
	return sum[:]
}

// backupHash is a code's hash as it is kept now (version 2).
func (s *Service) backupHash(userID int64, code string) []byte {
	m := hmac.New(sha256.New, s.backupKey)
	var id [8]byte
	binary.BigEndian.PutUint64(id[:], uint64(userID))
	m.Write(id[:])
	m.Write([]byte(normalizeCode(code)))
	return m.Sum(nil)
}

// useBackupCode uses up the account's unused code that was typed, if it
// is one: true when it was.
func (s *Service) useBackupCode(ctx context.Context, userID int64, code string) (bool, error) {
	n, err := store.New(s.pool).UseBackupCode(ctx, store.UseBackupCodeParams{UserID: userID, HashV1: backupHashV1(code), HashV2: s.backupHash(userID, code)})
	return n > 0, err
}

// BackupCodeStatus is how many backup codes are left.
type BackupCodeStatus struct {
	Unused int64 `json:"unused"`
	Total  int64 `json:"total"`
}

// BackupCodes reports how many codes are left.
func (s *Service) BackupCodes(ctx context.Context, userID int64) (BackupCodeStatus, error) {
	c, err := store.New(s.pool).CountBackupCodes(ctx, userID)
	return BackupCodeStatus{Unused: c.Unused, Total: c.Total}, err
}

// ensureBackupCodes makes codes when the account has none yet.
func (s *Service) ensureBackupCodes(ctx context.Context, q *store.Queries, userID int64) ([]string, error) {
	c, err := q.CountBackupCodes(ctx, userID)
	if err != nil || c.Total > 0 {
		return nil, err
	}
	return s.replaceBackupCodes(ctx, q, userID)
}

// replaceBackupCodes throws away old codes (of either version) and makes
// ten new ones.
func (s *Service) replaceBackupCodes(ctx context.Context, q *store.Queries, userID int64) ([]string, error) {
	if err := q.DeleteBackupCodes(ctx, userID); err != nil {
		return nil, err
	}
	codes := make([]string, backupCodeCount)
	for i := range codes {
		raw := randomCode(backupCodeBytes)
		codes[i] = group(raw, 4)
		if err := q.InsertBackupCode(ctx, store.InsertBackupCodeParams{UserID: userID, CodeHash: s.backupHash(userID, raw)}); err != nil {
			return nil, err
		}
	}
	return codes, nil
}

// RegenerateBackupCodes replaces the codes and returns the new ones, shown
// once.
func (s *Service) RegenerateBackupCodes(ctx context.Context, userID int64) ([]string, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return nil, err
	}
	var codes []string
	err = s.inTx(ctx, func(q *store.Queries) error {
		if codes, err = s.replaceBackupCodes(ctx, q, userID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actorOf(row), audit.BackupCodesMade, target(row), nil)
	})
	return codes, err
}

// ------------------------------------------------------- app passwords --

// AppPassword is one device's password, as listed (never the secret).
type AppPassword struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Scope is what it opens (scope.go): dav (files, calendars and
	// contacts) or mail (a mail program, with calendars and contacts).
	Scope string `json:"scope" enum:"dav,mail"`
	// Mailbox is the address of the one mailbox a Mail password opens;
	// empty for one that opens every mailbox the person owns.
	Mailbox    string     `json:"mailbox,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	LastUsedIP string     `json:"lastUsedIp"`
}

// appPasswordOf is a stored app password as it is listed.
func appPasswordOf(r store.AppPassword) AppPassword {
	return AppPassword{ID: r.ID, Name: r.Name, Scope: r.Scope, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, LastUsedIP: r.LastUsedIp}
}

// ListAppPasswords lists a person's app passwords.
func (s *Service) ListAppPasswords(ctx context.Context, userID int64) ([]AppPassword, error) {
	rows, err := store.New(s.pool).ListAppPasswords(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]AppPassword, len(rows))
	for i, r := range rows {
		out[i] = AppPassword{ID: r.ID, Name: r.Name, Scope: r.Scope, Mailbox: r.Mailbox, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, LastUsedIP: r.LastUsedIp}
	}
	return out, nil
}

// GetAppPassword is one of a person's app passwords (fault.NotFound when
// it is gone or someone else's): the native app shows from it whether the
// password it made for the system's accounts still works.
func (s *Service) GetAppPassword(ctx context.Context, userID, id int64) (AppPassword, error) {
	r, err := store.New(s.pool).GetAppPassword(ctx, store.GetAppPasswordParams{ID: id, UserID: userID})
	if db.NotFound(err) {
		return AppPassword{}, fault.NotFound
	}
	if err != nil {
		return AppPassword{}, err
	}
	return appPasswordOf(r), nil
}

// CreateAppPassword makes an app password for a device and returns it with
// its secret, which is shown this once: 125 random bits as five groups of
// five letters and digits, easy to type into a phone. scope is what it
// opens (ScopeDAV or ScopeMail, scope.go), fixed for its life.
func (s *Service) CreateAppPassword(ctx context.Context, userID int64, name, scope string) (AppPassword, string, error) {
	return s.createAppPassword(ctx, userID, name, scope, "", false)
}

// CreateDeviceAppPassword makes the password of a device's own accounts
// (a phone profile, Android's system account), named for the device
// (DavAccountName). It is not listed under App passwords and cannot be
// revoked there one by one: Settings shows the device's profile with
// one Remove (RevokeDeviceAppPassword), so a person tidying their list
// never breaks a phone (decisions.md, 2026-12-07).
func (s *Service) CreateDeviceAppPassword(ctx context.Context, userID int64, device, scope string) (AppPassword, string, error) {
	return s.createAppPassword(ctx, userID, DavAccountName(device), scope, "", true)
}

// ListDeviceAppPasswords is the person's devices' own passwords, one per
// profile or account, newest first.
func (s *Service) ListDeviceAppPasswords(ctx context.Context, userID int64) ([]AppPassword, error) {
	rows, err := store.New(s.pool).ListDeviceAppPasswords(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]AppPassword, len(rows))
	for i, r := range rows {
		out[i] = appPasswordOf(r)
	}
	return out, nil
}

// errNotOwnMailbox refuses a Mail password for a mailbox that is not one
// assigned to the person.
var errNotOwnMailbox = fault.Invalid("mailbox", "Choose one of your mailboxes")

// CreateAppPasswordFor is CreateAppPassword for one mailbox: with mailbox
// (the address of a mailbox assigned to the person) the Mail password
// opens that mailbox only, for a mail program that should reach no other;
// with none it opens every mailbox they own. Only a Mail password can be
// bound.
func (s *Service) CreateAppPasswordFor(ctx context.Context, userID int64, name, scope, mailbox string) (AppPassword, string, error) {
	return s.createAppPassword(ctx, userID, name, scope, mailbox, false)
}

// createAppPassword makes an app password: listed, or a device's own.
func (s *Service) createAppPassword(ctx context.Context, userID int64, name, scope, mailbox string, device bool) (AppPassword, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 {
		return AppPassword{}, "", fault.Invalid("name", "Use 1 to 64 characters")
	}
	if scope != ScopeDAV && scope != ScopeMail {
		return AppPassword{}, "", errScope
	}
	row, err := s.user(ctx, userID)
	if err != nil {
		return AppPassword{}, "", err
	}
	secret := group(randomCode(16)[:25], 5)
	var out AppPassword
	err = s.inTx(ctx, func(q *store.Queries) error {
		var mailboxID *int64
		details := map[string]any{"name": name, "scope": scope}
		if mailbox = strings.ToLower(strings.TrimSpace(mailbox)); mailbox != "" {
			if scope != ScopeMail {
				return errNotOwnMailbox
			}
			m, err := q.ProvisionedByAddress(ctx, mailbox)
			if db.NotFound(err) || err == nil && (m.UserID == nil || *m.UserID != userID || m.DeleteAt != nil) {
				return errNotOwnMailbox
			}
			if err != nil {
				return err
			}
			mailboxID, details["mailbox"] = &m.ID, mailbox
		}
		ap, err := q.CreateAppPassword(ctx, store.CreateAppPasswordParams{UserID: userID, Name: name, TokenHash: appPasswordHash(secret), Scope: scope, MailboxID: mailboxID, Device: device})
		if err != nil {
			return err
		}
		out = appPasswordOf(ap)
		out.Mailbox = mailbox
		details["id"] = ap.ID // profiles' passwords share a name; the id tells them apart
		return audit.Record(ctx, q, actorOf(row), audit.AppPasswordMade, target(row), details)
	})
	if err != nil {
		return AppPassword{}, "", err
	}
	s.NotifySecurity(ctx, userID, "New app password: "+name)
	return out, secret, nil
}

// RevokeAppPassword deletes one of a person's listed app passwords; a
// device's own is not found here (RevokeDeviceAppPassword).
func (s *Service) RevokeAppPassword(ctx context.Context, userID, id int64) error {
	return s.revokeAppPassword(ctx, userID, id, false)
}

// RevokeDeviceAppPassword removes a device's profile or account: its one
// password (the profile's mailbox passwords on the mail server follow in
// mailprov's sweep). A listed app password is not found here.
func (s *Service) RevokeDeviceAppPassword(ctx context.Context, userID, id int64) error {
	return s.revokeAppPassword(ctx, userID, id, true)
}

func (s *Service) revokeAppPassword(ctx context.Context, userID, id int64, device bool) error {
	row, err := s.user(ctx, userID)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(q *store.Queries) error {
		name, err := q.DeleteAppPassword(ctx, store.DeleteAppPasswordParams{ID: id, UserID: userID, Device: device})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		// The id as well as the name: a phone profile's passwords all share
		// one name, and only the id tells which one went.
		return audit.Record(ctx, q, actorOf(row), audit.AppPasswordGone, target(row), map[string]any{"name": name, "id": id})
	})
}

// ------------------------------------------------------------ sessions --

// SessionInfo is one browser session as the person sees it.
type SessionInfo struct {
	ID        string    `json:"id"`
	Current   bool      `json:"current"`
	CreatedAt time.Time `json:"createdAt"`
	LastSeen  time.Time `json:"lastSeen"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"userAgent"`
	Method    string    `json:"method"`
	// App: a phone app's sign-in, which lasts while it is used.
	App bool `json:"app"`
	// Client, Device and From: an app's sign-in handed off by the Hearth
	// app (handoff.go): which app ("talk"), the device's name, and the id
	// of the session it came from, which ends it when it ends.
	Client string `json:"client,omitempty"`
	Device string `json:"device,omitempty"`
	From   string `json:"from,omitempty"`
}

// ListSessions lists a person's signed-in browsers.
func (s *Service) ListSessions(ctx context.Context, current *session.Session) ([]SessionInfo, error) {
	all, err := s.sessions.List(ctx, current.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]SessionInfo, 0, len(all))
	for _, x := range all {
		if x.State != session.Full {
			continue
		}
		info := SessionInfo{ID: x.ID, Current: x.ID == current.ID, CreatedAt: x.CreatedAt, LastSeen: x.LastSeen,
			IP: x.IP, UserAgent: x.UserAgent, Method: x.Method, App: x.App}
		if x.App && x.Parent != "" {
			info.Client, info.Device, info.From = x.Client, x.Device, x.Parent
		}
		out = append(out, info)
	}
	return out, nil
}

// RevokeSession ends one of a person's other sessions; id "others" ends
// all but the current one.
func (s *Service) RevokeSession(ctx context.Context, current *session.Session, id string) error {
	row, err := s.user(ctx, current.UserID)
	if err != nil {
		return err
	}
	if id == "others" {
		// "Sign out everywhere" ends the sync devices too (docs/sync-api.md
		// 3.3); they are connected again through the browser.
		if err := s.EndSyncDevices(ctx, row.ID); err != nil {
			return err
		}
		if err := s.EndSessions(ctx, row.ID, current.ID); err != nil {
			return err
		}
		return s.record(ctx, actorOf(row), audit.SessionRevoked, target(row), map[string]any{"which": "all others"})
	}
	if id == current.ID {
		return fault.Conflict("current_session", "Sign out instead")
	}
	sess, err := s.sessions.Find(ctx, row.ID, id)
	if err != nil {
		return err
	}
	if sess == nil {
		return fault.NotFound
	}
	if err := s.sessions.Delete(ctx, sess); err != nil {
		return err
	}
	_ = s.hub.Publish(ctx, []int64{row.ID}, []string{sess.ID}, events.SessionEnded, nil)
	return s.record(ctx, actorOf(row), audit.SessionRevoked, target(row), map[string]any{"ua": sess.UserAgent, "ip": sess.IP})
}
