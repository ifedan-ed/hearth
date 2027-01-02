// Package passwords is Hearth's side of Passwords (roadmap phase 8;
// docs/decisions.md, "Passwords"): each member's account on Hearth's
// Vaultwarden, made at first use; the person's Passwords settings; the
// sealed copy of their vault key behind "Unlock with Hearth's sign-in";
// and the relay that passes the browser's vault calls to Vaultwarden with
// the person's own token.
//
// Hearth never sees a vault in the clear. The browser encrypts and
// decrypts (web/src/screens/passwords/bw); what reaches this package is
// cipher strings, the authentication hash Bitwarden's protocol sends a
// server at registration, and, only while the person keeps "Unlock with
// Hearth's sign-in" on, their user key, which is sealed with the
// master key before it is stored.
package passwords

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/secretbox"
	"hearth/internal/vaultwarden"
)

// Deps is what the service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	KV   valkey.Client
	// Box seals the API keys, tokens and user keys with the master key.
	Box *secretbox.Box
	// VW is Hearth's Vaultwarden.
	VW *vaultwarden.Client
	// EmailDomain makes each account's sign-in name,
	// <username>@<EmailDomain> (VAULTWARDEN_EMAIL_DOMAIN).
	EmailDomain string
	// PublicURL is where Bitwarden's apps reach the same Vaultwarden
	// (VAULTWARDEN_PUBLIC_URL); empty when it is not on the internet.
	PublicURL string
	// Tries counts wrong vault passwords on the calls that check one
	// (sign-in's count of wrong tries, internal/auth/tries).
	Tries *tries.Counter
	// TwoFactor tells whether an account has a second factor set up
	// (auth.Service), for "Require two-factor for unlock with Hearth's
	// sign-in".
	TwoFactor TwoFactor
	Log       *slog.Logger
}

// TwoFactor is what Passwords asks of Hearth's sign-in.
type TwoFactor interface {
	HasSecondFactor(ctx context.Context, userID int64) (bool, error)
}

// Service is Passwords on the server.
type Service struct{ d Deps }

// New makes the Service.
func New(d Deps) *Service { return &Service{d: d} }

// Person is who a call is for.
type Person struct {
	ID       int64
	Username string
	// DisplayName is the account's name on Vaultwarden when it is made
	// (what an organisation's member list shows); empty: the username.
	DisplayName string
	// SecondFactor: the session making the call passed a second factor
	// (session.Session.SecondFactor), which "Require two-factor for
	// unlock with Hearth's sign-in" asks before the vault key is released.
	SecondFactor bool
}

// Settings are a person's Passwords settings, each one explicit.
type Settings struct {
	// UnlockWithSignin: the vault opens with Hearth's sign-in (the user
	// key kept sealed with the master key). Off: the vault password only.
	UnlockWithSignin bool `json:"unlockWithSignin"`
	// UnlockNeedsTwoFactor: the sealed user key is released only to a
	// session that passed a second factor (TOTP, a passkey or a backup
	// code). Off by default: the account owner's choice (Maintainer,
	// 2026-11-24).
	UnlockNeedsTwoFactor bool `json:"unlockNeedsTwoFactor"`
	// AutoLockMinutes: minutes without use before the vault locks itself.
	AutoLockMinutes int `json:"autoLockMinutes" enum:"1,5,15,30,60,240"`
	// ClipboardSeconds: seconds before a copied value is cleared from the
	// clipboard; 0 leaves it there.
	ClipboardSeconds int `json:"clipboardSeconds" enum:"0,10,20,30,60,120"`
}

// The values the settings take (the migration's CHECKs say the same).
var (
	autoLockChoices  = []int{1, 5, 15, 30, 60, 240}
	clipboardChoices = []int{0, 10, 20, 30, 60, 120}
)

// State is what the Passwords screen needs before it can unlock.
type State struct {
	// HasVault: the person's account exists on Vaultwarden.
	HasVault bool `json:"hasVault"`
	// VaultDeleted: there was one, and the person deleted it in a Bitwarden
	// app; they may set up Passwords anew.
	VaultDeleted bool `json:"vaultDeleted"`
	// Email: the account's sign-in name (for Bitwarden's apps, and the
	// salt of its key derivation); for a person without a vault, the name
	// it would get.
	Email string `json:"email"`
	// PublicURL: the server address for Bitwarden's apps; empty when
	// Vaultwarden is reachable only through Hearth.
	PublicURL string `json:"publicUrl"`
	// SigninKeyKept: the sealed user key is stored (so the vault can open
	// with Hearth's sign-in).
	SigninKeyKept bool `json:"signinKeyKept"`
	// TwoFactorSetUp: the Hearth account has a second factor (TOTP or a
	// passkey), so "Require two-factor" can be turned on.
	TwoFactorSetUp bool `json:"twoFactorSetUp"`
	// SessionTwoFactor: this sign-in passed a second factor, so the key
	// is released here even with "Require two-factor" on.
	SessionTwoFactor bool     `json:"sessionTwoFactor"`
	Settings         Settings `json:"settings"`
}

// UserKeyLen is a Bitwarden user key of the first account encryption: 32
// bytes for AES-256 and 32 for HMAC-SHA256.
const UserKeyLen = 64

// validUserKey reports whether k can be a user key: UserKeyLen bytes, or,
// of the second account encryption, a COSE key padded to be longer (69 bytes
// as Bitwarden's apps make them; its fields may grow).
func validUserKey(k []byte) bool { return len(k) >= UserKeyLen && len(k) <= 96 }

// The refusals the screen acts on.
var (
	ErrNoVault  = fault.New(409, "no_vault", "Set up Passwords first")
	ErrHasVault = fault.Conflict("has_vault", "Passwords is already set up")
	ErrNoKey    = fault.New(409, "no_signin_key", "Unlock with your vault password")
	// ErrNeedsTwoFactor: "Require two-factor" is on and this sign-in did
	// not pass one; the vault password still opens the vault.
	ErrNeedsTwoFactor = fault.New(403, "needs_two_factor", "This sign-in did not use two-factor. Unlock with your vault password")
	// ErrNoTwoFactor: "Require two-factor" asked for an account without a
	// second factor, which would leave only the vault password.
	ErrNoTwoFactor = fault.New(409, "no_two_factor", "Set up two-factor in Settings, Security first")
)

func userKeyContext(id int64) string { return "passwords:user-key:" + strconv.FormatInt(id, 10) }
func apiKeyContext(id int64) string  { return "passwords:api-key:" + strconv.FormatInt(id, 10) }

// emailFor is the sign-in name a new account gets. Hearth usernames are
// already safe as an address's local part (letters, digits, . _ -), and
// lower case, as Vaultwarden keeps addresses.
func (s *Service) emailFor(username string) string {
	return strings.ToLower(username) + "@" + s.d.EmailDomain
}

func (s *Service) account(ctx context.Context, userID int64) (*store.PasswordAccount, error) {
	a, err := store.New(s.d.Pool).GetPasswordAccount(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// State is the person's Passwords state.
func (s *Service) State(ctx context.Context, p Person) (State, error) {
	a, err := s.account(ctx, p.ID)
	if err != nil {
		return State{}, err
	}
	if a == nil || s.deleted(ctx, a) {
		return s.stateOf(ctx, p, State{VaultDeleted: a != nil, Email: s.emailFor(p.Username),
			Settings: Settings{UnlockWithSignin: true, AutoLockMinutes: 15, ClipboardSeconds: 30}})
	}
	return s.stateOf(ctx, p, accountState(a))
}

// deleted reports that Vaultwarden says the account is gone. One that is
// down, slow or answers anything else has said nothing: the vault is taken
// to be there.
func (s *Service) deleted(ctx context.Context, a *store.PasswordAccount) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	there, err := s.d.VW.HasUser(ctx, a.VwID)
	return err == nil && !there
}

// accountState is the stored part of a person's state.
func accountState(a *store.PasswordAccount) State {
	return State{HasVault: true, Email: a.Email, SigninKeyKept: len(a.UserKeySealed) > 0,
		Settings: Settings{UnlockWithSignin: a.UnlockWithSignin, UnlockNeedsTwoFactor: a.UnlockNeedsTwoFactor,
			AutoLockMinutes: int(a.AutoLockMinutes), ClipboardSeconds: int(a.ClipboardSeconds)}}
}

// stateOf completes a state with what is not stored here: the public
// address, and the sign-in's and the account's second factor.
func (s *Service) stateOf(ctx context.Context, p Person, st State) (State, error) {
	has, err := s.d.TwoFactor.HasSecondFactor(ctx, p.ID)
	if err != nil {
		return State{}, err
	}
	st.PublicURL, st.TwoFactorSetUp, st.SessionTwoFactor = s.d.PublicURL, has, p.SecondFactor
	return st, nil
}

// NewVault is what the browser made for a new account (see
// vaultwarden.Registration), with the first choice of the setting and,
// when it is on, the user key to keep sealed.
type NewVault struct {
	AuthHash          string
	WrappedUserKey    string
	PublicKey         string
	WrappedPrivateKey string
	KDF               vaultwarden.KDF
	UnlockWithSignin  bool
	UserKey           []byte
}

// cipherString is the shape of a Bitwarden type 2 cipher string
// ("2.<iv>|<data>|<mac>", base64), which every wrapped key must have.
// The field lengths are capped by the API layer's maxLength.
var cipherString = regexp.MustCompile(`^2\.[A-Za-z0-9+/=]{24}\|[A-Za-z0-9+/=]+\|[A-Za-z0-9+/=]{44}$`)
var base64Text = regexp.MustCompile(`^[A-Za-z0-9+/=]{16,}$`)

func (n NewVault) check() error {
	switch {
	case !base64Text.MatchString(n.AuthHash) || !base64Text.MatchString(n.PublicKey):
		return fault.Invalid("bad_keys", "The vault's keys are not well formed")
	case !cipherString.MatchString(n.WrappedUserKey) || !cipherString.MatchString(n.WrappedPrivateKey):
		return fault.Invalid("bad_keys", "The vault's keys are not well formed")
	case n.UnlockWithSignin != validUserKey(n.UserKey) || (!n.UnlockWithSignin && len(n.UserKey) != 0):
		return fault.Invalid("bad_user_key", "The vault key is missing or not well formed")
	}
	return checkKDF(n.KDF)
}

// checkKDF refuses settings weaker than Bitwarden's own minimums (PBKDF2
// at least 600,000 iterations; Argon2id at least 3 passes, 64 MiB, 4
// lanes) or too costly to unlock in a browser.
func checkKDF(k vaultwarden.KDF) error {
	bad := fault.Invalid("bad_kdf", "Key derivation settings out of range")
	switch k.Type {
	case 0:
		if k.Iterations < 600_000 || k.Iterations > 2_000_000 || k.Memory != nil || k.Parallelism != nil {
			return bad
		}
	case 1:
		if k.Iterations < 3 || k.Iterations > 10 || k.Memory == nil || *k.Memory < 64 || *k.Memory > 1024 ||
			k.Parallelism == nil || *k.Parallelism < 4 || *k.Parallelism > 16 {
			return bad
		}
	default:
		return bad
	}
	return nil
}

// Create makes the person's vault account on Vaultwarden and records it.
// A failure after Vaultwarden made the account (Hearth's own write) is
// cleaned up by deleting that account, so trying again starts clean.
func (s *Service) Create(ctx context.Context, p Person, ip netip.Addr, n NewVault) (State, error) {
	if err := n.check(); err != nil {
		return State{}, err
	}
	// One set-up at a time: a second tab's would take the account the first
	// is making for one left half-made, and delete it.
	busy := kv.Prefix + "pw:create:" + strconv.FormatInt(p.ID, 10)
	if err := s.d.KV.Do(ctx, s.d.KV.B().Set().Key(busy).Value("1").Nx().Ex(time.Minute).Build()).Error(); valkey.IsValkeyNil(err) {
		return State{}, ErrHasVault
	} else if err != nil {
		return State{}, err
	}
	defer func() { _ = s.d.KV.Do(context.WithoutCancel(ctx), s.d.KV.B().Del().Key(busy).Build()).Error() }()
	if a, err := s.account(ctx, p.ID); err != nil {
		return State{}, err
	} else if a != nil {
		there, err := s.d.VW.HasUser(ctx, a.VwID)
		if err != nil {
			return State{}, err
		}
		if there {
			return State{}, ErrHasVault
		}
		// The person deleted it in a Bitwarden app: they start anew.
		s.forgetToken(ctx, p.ID)
		if err := store.New(s.d.Pool).DeletePasswordAccount(ctx, p.ID); err != nil {
			return State{}, err
		}
	}
	email := s.emailFor(p.Username)
	// An account left on Vaultwarden by an earlier attempt that failed
	// before Hearth recorded it (never one Hearth knows: checked above).
	if id, err := s.d.VW.UserByEmail(ctx, email); err == nil && id != "" {
		if err := s.d.VW.DeleteUser(ctx, id); err != nil {
			return State{}, fmt.Errorf("remove a half-made vault account: %w", err)
		}
	} else if err != nil && !vaultwarden.IsStatus(err, 404) {
		return State{}, err
	}

	var device pgtype.UUID
	if _, err := rand.Read(device.Bytes[:]); err != nil {
		return State{}, err
	}
	device.Bytes[6] = device.Bytes[6]&0x0f | 0x40 // a version 4 UUID
	device.Bytes[8] = device.Bytes[8]&0x3f | 0x80
	device.Valid = true

	acct, err := s.d.VW.Register(ctx, vaultwarden.Registration{
		Email: email, Name: nameOf(p), AuthHash: n.AuthHash, WrappedUserKey: n.WrappedUserKey,
		PublicKey: n.PublicKey, WrappedPrivateKey: n.WrappedPrivateKey, KDF: n.KDF,
	}, vaultwarden.Device{ID: uuidText(device), Name: "Hearth", ClientIP: ipText(ip)})
	if err != nil {
		return State{}, fmt.Errorf("make the vault account: %w", err)
	}
	apiKey, err := s.d.Box.Seal([]byte(acct.APIKey), apiKeyContext(p.ID))
	if err != nil {
		return State{}, err
	}
	var userKey []byte
	if n.UnlockWithSignin {
		if userKey, err = s.d.Box.Seal(n.UserKey, userKeyContext(p.ID)); err != nil {
			return State{}, err
		}
	}
	var row store.PasswordAccount
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		row, err = q.CreatePasswordAccount(ctx, store.CreatePasswordAccountParams{
			UserID: p.ID, Email: email, VwID: acct.ID, ApiKeySealed: apiKey, DeviceID: device,
			UnlockWithSignin: n.UnlockWithSignin, UserKeySealed: userKey,
		})
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: p.ID, Name: p.Username}, audit.PasswordsAccountMade,
			audit.UserTarget(p.ID, p.Username), map[string]any{"vault": email, "signinUnlock": n.UnlockWithSignin})
	})
	if err != nil {
		if derr := s.d.VW.DeleteUser(context.WithoutCancel(ctx), acct.ID); derr != nil {
			s.d.Log.Error("passwords: a vault account made but not recorded could not be removed", "user", p.ID, "err", derr)
		}
		return State{}, err
	}
	return s.stateOf(ctx, p, accountState(&row))
}

func nameOf(p Person) string {
	if n := strings.TrimSpace(p.DisplayName); n != "" {
		// Vaultwarden takes at most 50 characters.
		if r := []rune(n); len(r) > 50 {
			return string(r[:50])
		}
		return n
	}
	return p.Username
}

func uuidText(u pgtype.UUID) string {
	b := u.Bytes
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// SetSettings changes the person's settings. Turning "Unlock with Hearth's
// sign-in" on needs the user key from the unlocked vault; turning it off
// deletes the sealed copy in the same write. "Require two-factor" is
// guarded both ways (twoFactorChange).
func (s *Service) SetSettings(ctx context.Context, p Person, set Settings, userKey []byte) (State, error) {
	if !contains(autoLockChoices, set.AutoLockMinutes) || !contains(clipboardChoices, set.ClipboardSeconds) {
		return State{}, fault.Invalid("bad_settings", "Choose one of the offered values")
	}
	a, err := s.account(ctx, p.ID)
	if err != nil {
		return State{}, err
	}
	if a == nil {
		return State{}, ErrNoVault
	}
	if err := s.twoFactorChange(ctx, p, a, set.UnlockNeedsTwoFactor, userKey); err != nil {
		return State{}, err
	}
	sealed := a.UserKeySealed
	switch {
	case !set.UnlockWithSignin:
		if len(userKey) != 0 {
			return State{}, fault.Invalid("bad_user_key", "No vault key is kept with this setting off")
		}
		sealed = nil
	case validUserKey(userKey):
		if sealed, err = s.d.Box.Seal(userKey, userKeyContext(p.ID)); err != nil {
			return State{}, err
		}
	case len(userKey) != 0:
		return State{}, fault.Invalid("bad_user_key", "Not a vault key")
	case len(sealed) == 0:
		return State{}, fault.Invalid("bad_user_key", "Unlock the vault to turn this on")
	}
	var row store.PasswordAccount
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		row, err = q.SetPasswordSettings(ctx, store.SetPasswordSettingsParams{UserID: p.ID, UnlockWithSignin: set.UnlockWithSignin,
			UserKeySealed: sealed, AutoLockMinutes: int32(set.AutoLockMinutes), ClipboardSeconds: int32(set.ClipboardSeconds),
			UnlockNeedsTwoFactor: set.UnlockNeedsTwoFactor})
		if err != nil {
			return err
		}
		actor, target := audit.Actor{ID: p.ID, Name: p.Username}, audit.UserTarget(p.ID, p.Username)
		if set.UnlockWithSignin != a.UnlockWithSignin {
			if err := audit.Record(ctx, q, actor, pick(set.UnlockWithSignin, audit.PasswordsSigninOn, audit.PasswordsSigninOff), target, nil); err != nil {
				return err
			}
		}
		if set.UnlockNeedsTwoFactor != a.UnlockNeedsTwoFactor {
			return audit.Record(ctx, q, actor, pick(set.UnlockNeedsTwoFactor, audit.PasswordsTwoFactorOn, audit.PasswordsTwoFactorOff), target, nil)
		}
		return nil
	})
	if err != nil {
		return State{}, err
	}
	return s.stateOf(ctx, p, accountState(&row))
}

func pick(on bool, ifOn, ifOff string) string {
	if on {
		return ifOn
	}
	return ifOff
}

// twoFactorChange guards "Require two-factor for unlock with Hearth's
// sign-in". On: only for an account that has a second factor, so nobody
// is left with a requirement they cannot meet. Off, while a sealed key is
// kept: only from a sign-in that passed a second factor, or with the
// vault's own key (proof the vault was opened with its password).
// Otherwise a session signed in with the password alone (one from before
// two-factor was set up, say) could drop the requirement and then take
// the key.
func (s *Service) twoFactorChange(ctx context.Context, p Person, a *store.PasswordAccount, want bool, userKey []byte) error {
	switch {
	case want == a.UnlockNeedsTwoFactor:
		return nil
	case want:
		has, err := s.d.TwoFactor.HasSecondFactor(ctx, p.ID)
		if err != nil {
			return err
		}
		if !has {
			return ErrNoTwoFactor
		}
		return nil
	case p.SecondFactor || len(a.UserKeySealed) == 0:
		return nil
	}
	kept, err := s.d.Box.Open(a.UserKeySealed, userKeyContext(p.ID))
	if err != nil {
		return fmt.Errorf("passwords: open the sealed vault key of %d: %w", p.ID, err)
	}
	if !validUserKey(userKey) || subtle.ConstantTimeCompare(kept, userKey) != 1 {
		return ErrNeedsTwoFactor
	}
	return nil
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// SigninKey opens the person's sealed user key for their browser (the
// vault opened with Hearth's sign-in), recording it in the audit log. The
// caller has checked the session is a member's, complete with every
// factor the account had when it signed in (httpapi's Member access).
// With "Require two-factor" on, the sign-in must also have passed a
// second factor: this is the one place the key is released, so the rule
// is enforced here.
func (s *Service) SigninKey(ctx context.Context, p Person) ([]byte, error) {
	a, err := s.account(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, ErrNoVault
	}
	if !a.UnlockWithSignin || len(a.UserKeySealed) == 0 {
		return nil, ErrNoKey
	}
	if a.UnlockNeedsTwoFactor && !p.SecondFactor {
		return nil, ErrNeedsTwoFactor
	}
	key, err := s.d.Box.Open(a.UserKeySealed, userKeyContext(p.ID))
	if err != nil {
		return nil, fmt.Errorf("passwords: open the sealed vault key of %d: %w", p.ID, err)
	}
	if err := audit.Record(ctx, store.New(s.d.Pool), audit.Actor{ID: p.ID, Name: p.Username}, audit.PasswordsUnlock,
		audit.UserTarget(p.ID, p.Username), nil); err != nil {
		return nil, err
	}
	return key, nil
}

// Holder is a person who has a vault, with its sign-in name: whom an
// organisation can add.
type Holder struct {
	UserID int64  `json:"userId"`
	Email  string `json:"email"`
}

// Holders are those of these people who have a vault.
func (s *Service) Holders(ctx context.Context, ids []int64) ([]Holder, error) {
	rows, err := store.New(s.d.Pool).PasswordAccountsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Holder, len(rows))
	for i, r := range rows {
		out[i] = Holder{UserID: r.UserID, Email: r.Email}
	}
	return out, nil
}

// SealedColumns are a vault account's keys sealed with the master key
// (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "password_accounts", Column: "api_key_sealed", Fields: []string{"user_id"}, Context: secretbox.ByID(apiKeyContext)},
	{Table: "password_accounts", Column: "user_key_sealed", Fields: []string{"user_id"}, Context: secretbox.ByID(userKeyContext)},
}
