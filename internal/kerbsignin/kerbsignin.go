// Package kerbsignin is Kerberos sign-in (docs/roadmap.md, "Phase 0
// follow-up", step 3; docs/decisions.md, "Kerberos sign-in"): a browser
// on a computer joined to an Active Directory, FreeIPA or MIT realm signs
// in without a password, by HTTP Negotiate (SPNEGO), checked with the
// realm's keytab. The protocol is internal/kerberos; this package is the
// rest:
//
//   - the settings Administration, Sign-in saves (on or off, the realm,
//     Hearth's service principal, the keytab sealed with the master key,
//     how a principal finds its account, what happens to a principal
//     with no account, whether a ticket counts as both factors, whether
//     the sign-in page tries it by itself), kept a few seconds per
//     process with the keytab opened;
//   - a token's check: smart lockout's network count for tokens that fail
//     the keytab, the replay check shared by every instance (Valkey), the
//     principal matched to an account (made when the admins allow it);
//   - the session, made by internal/auth's SignInKerberos with the same
//     rules as a password's.
//
// Off until an admin saves the settings and switches it on: a Hearth
// without it signs in exactly as before, and its route answers 404.
package kerbsignin

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kerberos"
	"hearth/internal/kv"
	"hearth/internal/secretbox"
	"hearth/internal/signinways"
	"hearth/internal/users"
)

// How a principal finds its account.
const (
	// MappingUsername: the principal's name is the account's username
	// (any case): alice@CORP.EXAMPLE is the account "alice".
	MappingUsername = "username"
	// MappingEmail: the principal's name before the realm's mail domain
	// is the account's whole address (any case): with the mail domain
	// corp.example, alice@CORP.EXAMPLE is the member whose address is
	// alice@corp.example, never an alice@ at another domain. The domain is
	// one explicit setting (MailDomain), required with this mapping.
	MappingEmail = "email"
)

// What a principal with no account gets.
const (
	// UnknownRefuse: nothing; the sign-in page says there is no account.
	UnknownRefuse = "refuse"
	// UnknownCreate: an account named as the principal, when creating
	// accounts from the sign-in page is Open (Administration, Sign-in,
	// Accounts). Only with MappingUsername: an account made under the
	// email mapping would have no address for the next sign-in to find.
	UnknownCreate = "create"
)

// KerberosSettings are the settings as Administration, Sign-in shows them: never
// the keytab, only whether there is one.
type KerberosSettings struct {
	Enabled bool `json:"enabled"`
	// Realm is the realm whose users sign in, as written in tickets
	// (upper case for Active Directory and FreeIPA).
	Realm string `json:"realm" maxLength:"255"`
	// SPN is Hearth's service principal: HTTP/<the host browsers
	// open>@<REALM>.
	SPN       string `json:"spn" maxLength:"512"`
	HasKeytab bool   `json:"hasKeytab" readOnly:"true"`
	Mapping   string `json:"mapping" enum:"username,email"`
	// MailDomain is the realm's people's mail domain for the email
	// mapping ("" with the username mapping).
	MailDomain string `json:"mailDomain,omitempty" maxLength:"253"`
	Unknown    string `json:"unknown" enum:"refuse,create"`
	// Strong: a ticket counts as both factors (smart cards, Windows Hello
	// for Business). Off: the account's second step is still asked.
	Strong bool `json:"strong"`
	// Silent: the sign-in page tries Kerberos as it opens; off, it waits
	// for the button.
	Silent    bool      `json:"silent"`
	UpdatedAt time.Time `json:"updatedAt,omitzero" readOnly:"true"`
}

// KerberosInput is what Administration, Sign-in saves: KerberosSettings with a new keytab
// (the file's bytes in base64; "" keeps the stored one) or none.
type KerberosInput struct {
	KerberosSettings
	Keytab      string `json:"keytab,omitempty" maxLength:"87400" doc:"The keytab file, base64"`
	ClearKeytab bool   `json:"clearKeytab,omitempty"`
}

// KeytabStatus is what Administration shows of the keytab: whether it opens,
// its keys (never their values), and whether one is Hearth's service
// principal's. Problem says what is wrong, for the admin.
type KeytabStatus struct {
	Loads    bool                 `json:"loads"`
	HoldsSPN bool                 `json:"holdsSpn"`
	Keys     []kerberos.KeytabKey `json:"keys"`
	Problem  string               `json:"problem,omitempty"`
}

// Defaults are the settings of a Hearth whose admins never saved any.
func Defaults() KerberosSettings {
	return KerberosSettings{Mapping: MappingUsername, Unknown: UnknownRefuse}
}

// Deps is what the Service is built on.
type Deps struct {
	Pool  *pgxpool.Pool
	KV    valkey.Client
	Box   *secretbox.Box
	Auth  *auth.Service
	Users *users.Service
	// Ways is the admins' Accounts settings (internal/signinways): an
	// unknown principal gets an account only while creating accounts is
	// Open.
	Ways func(ctx context.Context) (signinways.Ways, error)
	Log  *slog.Logger
	// Off: a copy for looking back: never on, whatever the settings say.
	Off bool
}

// Service is Kerberos sign-in.
type Service struct {
	d Deps

	mu  sync.Mutex
	cur *active
	at  time.Time
}

// active is the saved settings with the keytab opened, as one process
// keeps them for keepFor. acc is nil when the keytab does not open or
// holds no key of the service principal (problem says why).
type active struct {
	row     store.KerberosSetting
	acc     *kerberos.Acceptor
	status  KeytabStatus
	problem error
}

// keepFor is how long a process trusts its copy: every signed-out page
// asks whether Kerberos is on, and a change reaches every process within
// it.
const keepFor = 5 * time.Second

// keytabContext binds the sealed keytab to its column.
const keytabContext = "kerberos:keytab"

// SealedColumns are Kerberos sign-in's secrets sealed with the master
// key: the keytab (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "kerberos_settings", Column: "keytab_enc", Context: secretbox.Fixed(keytabContext)},
}

// New makes the Service.
func New(d Deps) *Service { return &Service{d: d} }

// load is the active settings (nil: none saved), read again after
// keepFor. The opened keytab is kept while the settings it came from are
// unchanged, so the keytab is parsed once per save, not per read.
func (s *Service) load(ctx context.Context) (*active, error) {
	s.mu.Lock()
	if !s.at.IsZero() && time.Since(s.at) < keepFor {
		a := s.cur
		s.mu.Unlock()
		return a, nil
	}
	prev := s.cur
	s.mu.Unlock()
	rows, err := store.New(s.d.Pool).KerberosSettings(ctx)
	if err != nil {
		return nil, err
	}
	var a *active
	if len(rows) == 1 {
		if prev != nil && prev.row.UpdatedAt.Equal(rows[0].UpdatedAt) {
			a = prev
		} else {
			a = s.open(rows[0])
		}
	}
	s.mu.Lock()
	s.cur, s.at = a, time.Now()
	s.mu.Unlock()
	return a, nil
}

// open unseals and parses a saved row's keytab and makes its acceptor.
// A keytab that fails is not an error here: the settings still show, with
// the problem, and sign-in refuses until it is fixed.
func (s *Service) open(row store.KerberosSetting) *active {
	a := &active{row: row, status: KeytabStatus{Keys: []kerberos.KeytabKey{}}}
	if len(row.KeytabEnc) == 0 {
		a.problem = errors.New("no keytab uploaded")
		a.status.Problem = "No keytab uploaded"
		return a
	}
	raw, err := s.d.Box.Open(row.KeytabEnc, keytabContext)
	if err != nil {
		a.problem = err
		a.status.Problem = "The keytab could not be unsealed with this server's master key"
		return a
	}
	kt, err := kerberos.ReadKeytab(raw)
	if err != nil {
		a.problem = err
		a.status.Problem = "Not a keytab file"
		return a
	}
	a.status.Loads, a.status.Keys = true, kerberos.Entries(kt)
	spn, err := kerberos.ParseSPN(row.Spn)
	if err != nil {
		a.problem = err
		a.status.Problem = "The service principal is not service/host@REALM"
		return a
	}
	a.status.HoldsSPN = kerberos.Holds(kt, spn)
	if a.acc, err = kerberos.NewAcceptor(kt, spn); err != nil {
		a.problem = err
		a.status.Problem = "The keytab has no key for " + spn.String()
	}
	return a
}

// forget drops this process's copy (after a save here).
func (s *Service) forget() {
	s.mu.Lock()
	s.cur, s.at = nil, time.Time{}
	s.mu.Unlock()
}

// on is the active settings when Kerberos is switched on and its keytab
// works, else nil.
func (s *Service) on(ctx context.Context) *active {
	if s.d.Off {
		return nil
	}
	a, err := s.load(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, "kerberos: settings not read", "err", err)
		return nil
	}
	if a == nil || !a.row.Enabled || a.acc == nil {
		return nil
	}
	return a
}

// Offer is what the signed-out page offers: Kerberos on (its button),
// and whether to try it as the page opens. Zero when off.
type Offer struct {
	On     bool
	Silent bool
}

// Offered is the sign-in page's offer, from the copy each process keeps:
// no statement on a signed-out page.
func (s *Service) Offered(ctx context.Context) Offer {
	if a := s.on(ctx); a != nil {
		return Offer{On: true, Silent: a.row.Silent}
	}
	return Offer{}
}

// Get is the settings and the keytab's status for Administration,
// Sign-in (the defaults when none are saved).
func (s *Service) Get(ctx context.Context) (KerberosSettings, KeytabStatus, error) {
	a, err := s.load(ctx)
	if err != nil {
		return KerberosSettings{}, KeytabStatus{}, err
	}
	if a == nil {
		return Defaults(), KeytabStatus{Keys: []kerberos.KeytabKey{}, Problem: "No keytab uploaded"}, nil
	}
	r := a.row
	return KerberosSettings{Enabled: r.Enabled, Realm: r.Realm, SPN: r.Spn, HasKeytab: len(r.KeytabEnc) > 0, Mapping: r.Mapping, Unknown: r.Unknown,
		MailDomain: r.MailDomain, Strong: r.Strong, Silent: r.Silent, UpdatedAt: r.UpdatedAt}, a.status, nil
}

// realmRule is a realm as Active Directory, FreeIPA and MIT write them:
// letters, digits, dots and hyphens.
var realmRule = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,253}[A-Za-z0-9])?$`)

// domainRule is a mail domain: labels of letters, digits and hyphens,
// joined by dots, at least two (corp.example).
var domainRule = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var (
	errRealmField  = fault.Invalid("realm", "A realm is letters, digits, dots and hyphens, as CORP.EXAMPLE.ORG")
	errSPNField    = fault.Invalid("spn", "The service principal is HTTP/host@REALM")
	errSPNRealm    = fault.Invalid("spn", "The service principal's realm is not the realm")
	errKeytabField = fault.Invalid("keytab", "Not a keytab file")
	errKeytabSPN   = fault.Invalid("keytab", "The keytab has no key for the service principal")
	errNeedKeytab  = fault.Invalid("keytab", "Upload the keytab before switching Kerberos on")
	errCreateEmail = fault.Invalid("unknown", "Accounts can be made only when the principal's name is the username")
	errMailDomain  = fault.Invalid("mailDomain", "Give the mail domain of the realm's people, as corp.example")
)

// Save stores the settings for everyone (an admin, with a fresh
// confirmation). A keytab sent is checked before it is kept: it must
// parse, and, switched on, hold a key of the service principal, so a
// wrong file never becomes a button that always fails. The keytab is
// sealed; the audit entry lists the fields and the keytab's principals,
// never its keys.
func (s *Service) Save(ctx context.Context, actor audit.Actor, in KerberosInput) (KerberosSettings, KeytabStatus, error) {
	in.Realm, in.SPN = strings.TrimSpace(in.Realm), strings.TrimSpace(in.SPN)
	if in.Mapping != MappingUsername && in.Mapping != MappingEmail {
		return KerberosSettings{}, KeytabStatus{}, fault.Invalid("mapping", "Choose how a principal finds its account")
	}
	if in.Unknown != UnknownRefuse && in.Unknown != UnknownCreate {
		return KerberosSettings{}, KeytabStatus{}, fault.Invalid("unknown", "Choose what a principal with no account gets")
	}
	if in.Unknown == UnknownCreate && in.Mapping != MappingUsername {
		return KerberosSettings{}, KeytabStatus{}, errCreateEmail
	}
	// The mail domain belongs to the email mapping alone: required and
	// checked there, kept empty with the username mapping.
	in.MailDomain = strings.ToLower(strings.TrimSpace(in.MailDomain))
	switch {
	case in.Mapping != MappingEmail:
		in.MailDomain = ""
	case len(in.MailDomain) > 253 || !domainRule.MatchString(in.MailDomain):
		return KerberosSettings{}, KeytabStatus{}, errMailDomain
	}
	if in.Realm != "" && !realmRule.MatchString(in.Realm) {
		return KerberosSettings{}, KeytabStatus{}, errRealmField
	}
	var spn kerberos.SPN
	if in.SPN != "" {
		var err error
		if spn, err = kerberos.ParseSPN(in.SPN); err != nil {
			return KerberosSettings{}, KeytabStatus{}, errSPNField
		}
		if spn.Realm != in.Realm {
			return KerberosSettings{}, KeytabStatus{}, errSPNRealm
		}
	}
	q := store.New(s.d.Pool)
	old, err := q.KerberosSettings(ctx)
	if err != nil {
		return KerberosSettings{}, KeytabStatus{}, err
	}
	sealed, raw, err := s.keytabFor(in, old)
	if err != nil {
		return KerberosSettings{}, KeytabStatus{}, err
	}
	var principals []string
	if raw != nil {
		kt, err := kerberos.ReadKeytab(raw)
		if err != nil {
			return KerberosSettings{}, KeytabStatus{}, errKeytabField
		}
		for _, e := range kerberos.Entries(kt) {
			principals = append(principals, e.Principal)
		}
		if in.Enabled && !kerberos.Holds(kt, spn) {
			return KerberosSettings{}, KeytabStatus{}, errKeytabSPN
		}
	}
	if in.Enabled && (in.Realm == "" || in.SPN == "") {
		return KerberosSettings{}, KeytabStatus{}, fault.Invalid("fields", "Fill in the realm and the service principal")
	}
	if in.Enabled && raw == nil {
		return KerberosSettings{}, KeytabStatus{}, errNeedKeytab
	}
	p := store.SaveKerberosSettingsParams{Enabled: in.Enabled, Realm: in.Realm, Spn: in.SPN, KeytabEnc: sealed, Mapping: in.Mapping,
		Unknown: in.Unknown, Strong: in.Strong, Silent: in.Silent, MailDomain: in.MailDomain}
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if _, err := q.SaveKerberosSettings(ctx, p); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.KerberosChanged, audit.Target{Type: "kerberos", Name: "Kerberos"}, map[string]any{
			"enabled": in.Enabled, "realm": in.Realm, "spn": in.SPN, "mapping": in.Mapping, "mailDomain": in.MailDomain, "unknown": in.Unknown,
			"strong": in.Strong, "silent": in.Silent, "keytab": len(sealed) > 0, "keytabPrincipals": principals, "newKeytab": in.Keytab != ""})
	})
	if err != nil {
		return KerberosSettings{}, KeytabStatus{}, err
	}
	s.forget()
	return s.Get(ctx)
}

// keytabFor is the keytab a save keeps: the one sent (decoded and sealed),
// none when cleared, else the stored one. raw is the keytab's bytes, to
// check (nil when there is none).
func (s *Service) keytabFor(in KerberosInput, old []store.KerberosSetting) (sealed, raw []byte, err error) {
	switch {
	case in.Keytab != "":
		if raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(in.Keytab)); err != nil || len(raw) > kerberos.MaxKeytab {
			return nil, nil, errKeytabField
		}
		if sealed, err = s.d.Box.Seal(raw, keytabContext); err != nil {
			return nil, nil, err
		}
		return sealed, raw, nil
	case in.ClearKeytab || len(old) == 0 || len(old[0].KeytabEnc) == 0:
		return nil, nil, nil
	}
	if raw, err = s.d.Box.Open(old[0].KeytabEnc, keytabContext); err != nil {
		return nil, nil, err
	}
	return old[0].KeytabEnc, raw, nil
}

// The answers of a sign-in by Kerberos. A token that came and was
// refused is a 403 without a new challenge, so a browser never tries
// again by itself; only the first answer (no token yet) is the 401
// challenge (ErrChallenge).
var (
	// ErrChallenge: no Negotiate token in the request. The route answers
	// 401 with "WWW-Authenticate: Negotiate", which makes the browser
	// send one if it can.
	ErrChallenge = fault.New(401, "kerberos_negotiate", "This computer did not sign in with Kerberos")
	errOff       = fault.New(404, "kerberos_off", "Kerberos sign-in is not set up")
	errNTLM      = fault.New(403, "kerberos_ntlm", "This computer has no Kerberos ticket for this site")
	errSkew      = fault.New(403, "kerberos_clock", "This computer's clock is more than 5 minutes off")
	errExpired   = fault.New(403, "kerberos_expired", "This computer's Kerberos ticket has expired. Sign in to the computer again.")
	errRealm     = fault.New(403, "kerberos_realm", "This computer's sign-in is not one of this organisation's")
	errKey       = fault.New(403, "kerberos_key", "Kerberos sign-in is not set up correctly. Tell your administrator.")
	errRefused   = fault.New(403, "kerberos_refused", "Kerberos sign-in was refused")
	errNoAccount = fault.New(403, "kerberos_no_account", "There is no account for this computer's sign-in")
	errOther     = fault.New(403, "kerberos_other_account", "This computer is signed in as someone else")
	// errNotLinked: an account of the principal's name that Kerberos did
	// not make and nobody linked to the principal (see find).
	errNotLinked = fault.New(403, "kerberos_not_linked", "This account is not linked to this computer's sign-in. Sign in another way and link it in Settings.")
	// errLinkedElsewhere: the principal is linked to another account.
	errLinkedElsewhere = fault.Conflict("kerberos_linked_elsewhere", "This computer's sign-in is linked to another account")
)

// errUncounted marks a refusal that is not somebody guessing (a computer
// with no ticket, a clock off): the try is given back.
var errUncounted = errors.New("kerbsignin: uncounted refusal")

// replayKeep is how long an authenticator's name is kept: as long as a
// replay of it could still pass the clock check.
const replayKeep = 2 * kerberos.MaxSkew

// Outcome is a sign-in that passed: the session's Result and the token to
// send back for mutual authentication (nil: none asked for).
type Outcome struct {
	Result auth.Result
	Reply  []byte
}

// TokenOf reads the Negotiate token from an Authorization header: nil
// without one.
func TokenOf(header string) ([]byte, bool) {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Negotiate") {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
	if err != nil {
		return []byte{}, true // a token, unreadable: refused, and counted
	}
	return b, true
}

// SignIn checks the request's Negotiate header (ErrChallenge without
// one), finds or makes the account, and signs it in with the same rules
// as a password.
func (s *Service) SignIn(ctx context.Context, c auth.Client, header string) (Outcome, error) {
	a := s.on(ctx)
	if a == nil {
		return Outcome{}, errOff
	}
	acc, err := s.check(ctx, a, c, header)
	if err != nil {
		return Outcome{}, err
	}
	uid, err := s.account(ctx, a, acc.Principal)
	if err != nil {
		return Outcome{}, err
	}
	res, err := s.d.Auth.SignInKerberos(ctx, c, uid, a.row.Strong)
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{Result: res, Reply: acc.Reply}, nil
}

// Confirm is a signed-in browser presenting a fresh ticket before a
// security change: it must be the session's own account's. The reply is
// the mutual-authentication token, as SignIn's.
func (s *Service) Confirm(ctx context.Context, c auth.Client, sess *session.Session, header string) ([]byte, error) {
	a := s.on(ctx)
	if a == nil {
		return nil, errOff
	}
	acc, err := s.check(ctx, a, c, header)
	if err != nil {
		return nil, err
	}
	uid, err := s.find(ctx, a, acc.Principal)
	if err != nil {
		return nil, err
	}
	if uid != sess.UserID {
		return nil, errOther
	}
	return acc.Reply, s.d.Auth.ConfirmKerberos(ctx, sess)
}

// check reads and judges the token: counted against the network when it
// fails the keytab (a forgery or garbage), given back when the computer
// merely could not take part (no ticket, a clock off, an expired ticket),
// refused as a replay when any instance saw it before.
func (s *Service) check(ctx context.Context, a *active, c auth.Client, header string) (kerberos.Accepted, error) {
	token, ok := TokenOf(header)
	if !ok {
		return kerberos.Accepted{}, ErrChallenge
	}
	var acc kerberos.Accepted
	var why error
	err := s.d.Auth.Ticket(ctx, c, tries.Kerberos, errRefused, func() (bool, error) {
		var ip net.IP
		if c.IP.IsValid() {
			ip = c.IP.Unmap().AsSlice()
		}
		acc, why = a.acc.Accept(token, ip)
		switch {
		case why == nil:
			fresh, err := s.fresh(ctx, acc.ReplayKey)
			if err != nil {
				return true, err
			}
			if !fresh {
				why = errRefused
			}
			return fresh, nil
		case errors.Is(why, kerberos.ErrRefused):
			return false, nil
		}
		return true, errUncounted
	})
	if errors.Is(err, errUncounted) || (err != nil && why != nil && errors.Is(err, errRefused)) {
		return kerberos.Accepted{}, s.refusal(ctx, why)
	}
	return acc, err
}

// refusal is the answer for a token's refusal, logged by its kind only
// (never the principal: logs carry ids, not names).
func (s *Service) refusal(ctx context.Context, why error) error {
	var out *fault.Error
	switch {
	case errors.Is(why, kerberos.ErrNTLM):
		out = errNTLM
	case errors.Is(why, kerberos.ErrSkew):
		out = errSkew
	case errors.Is(why, kerberos.ErrExpired):
		out = errExpired
	case errors.Is(why, kerberos.ErrRealm):
		out = errRealm
	case errors.Is(why, kerberos.ErrKey):
		// The admins' to fix: a keytab older than the account's key, or
		// a principal that is not the one browsers ask tickets for.
		s.d.Log.WarnContext(ctx, "kerberos: a ticket for a key the keytab does not hold")
		out = errKey
	default:
		out = errRefused
	}
	s.d.Log.InfoContext(ctx, "kerberos: sign-in refused", "reason", out.Code)
	return out
}

// fresh records an authenticator's name for replayKeep and says whether
// it was new: one SET NX, so every instance shares the one list.
func (s *Service) fresh(ctx context.Context, key string) (bool, error) {
	err := s.d.KV.Do(ctx, s.d.KV.B().Set().Key(kv.Prefix+"krb-replay:"+key).Value("1").Nx().Ex(replayKeep).Build()).Error()
	if valkey.IsValkeyNil(err) {
		return false, nil
	}
	return err == nil, err
}

// principalKey is how a principal is kept in kerberos_links: its name in
// lower case (Active Directory's names are not case-sensitive) and its
// realm as written in tickets.
func principalKey(p kerberos.Principal) string { return strings.ToLower(p.Name) + "@" + p.Realm }

// find is the account a principal lands in: errNoAccount when there is
// none, errNotLinked when the username mapping names an account nobody
// bound to the principal.
//
//   - A link (kerberos_links) decides first: Kerberos made the account, or
//     an admin or its person bound it to the principal on purpose.
//   - The email mapping: the member whose whole address is the name at the
//     realm's mail domain. An address is an account's only once it is
//     proven (a member's own change waits for the mailed code; the admins
//     and the directory set them), and only addresses at the
//     organisation's domain count, so nobody can give themselves the
//     address the realm's alice is found by.
//   - The username mapping without a link: refused when an account has the
//     name. Anyone may have made "ceo" through open sign-up before the
//     realm's ceo first signed in; a name alone never hands its account to
//     a ticket (docs/decisions.md, 2026-12-07).
func (s *Service) find(ctx context.Context, a *active, p kerberos.Principal) (int64, error) {
	q := store.New(s.d.Pool)
	link, err := q.KerberosLinkByPrincipal(ctx, principalKey(p))
	if err == nil {
		return link.UserID, nil
	}
	if !db.NotFound(err) {
		return 0, err
	}
	if a.row.Mapping == MappingEmail {
		if a.row.MailDomain == "" {
			return 0, errNoAccount
		}
		rows, err := q.UsersByWholeEmail(ctx, p.Name+"@"+a.row.MailDomain)
		if err != nil {
			return 0, err
		}
		if len(rows) > 1 {
			s.d.Log.WarnContext(ctx, "kerberos: a principal matches the addresses of two accounts", "users", []int64{rows[0].ID, rows[1].ID})
		}
		if len(rows) != 1 {
			return 0, errNoAccount
		}
		return rows[0].ID, nil
	}
	row, err := q.GetUserByUsername(ctx, p.Name)
	switch {
	case db.NotFound(err) || (err == nil && row.Kind != users.KindUser):
		// A guest's name is no account here either: guests are never
		// linked (they sign in with mailed codes only).
		return 0, errNoAccount
	case err != nil:
		return 0, err
	}
	return 0, errNotLinked
}

// account is find, then, for a principal with no account, a new one when
// the admins allow it: UnknownCreate and creating accounts Open. The
// account is named as the principal (lower case) and has no password: the
// ticket is its way in until its owner sets one.
func (s *Service) account(ctx context.Context, a *active, p kerberos.Principal) (int64, error) {
	uid, err := s.find(ctx, a, p)
	if !errors.Is(err, errNoAccount) || a.row.Unknown != UnknownCreate || a.row.Mapping != MappingUsername {
		return uid, err
	}
	ways, err := s.d.Ways(ctx)
	if err != nil {
		return 0, err
	}
	if ways.Signup != signinways.SignupOpen {
		return 0, errNoAccount
	}
	u, err := s.d.Users.CreateExternal(ctx, users.External{Username: strings.ToLower(p.Name), DisplayName: p.Name, Exact: true,
		Actor: &kerberosActor, Link: func(q *store.Queries, id int64) error {
			// Made by Kerberos, so bound to its principal at once: the next
			// sign-in finds it by the link.
			return q.PutKerberosLink(ctx, store.PutKerberosLinkParams{UserID: id, Principal: principalKey(p), LinkedBy: "kerberos"})
		}})
	if errors.Is(err, users.ErrNameUnfit) {
		// The name does not fit the username rule as it is: an account
		// under another name could never be found by it again.
		return 0, errNoAccount
	}
	if err != nil {
		return 0, err
	}
	return u.ID, nil
}

// kerberosActor is who an account made at a first Kerberos sign-in is
// recorded as made by.
var kerberosActor = audit.Actor{Name: "kerberos"}

// Links: an account bound to a Kerberos principal (kerberos_links). See
// find for why an account Kerberos did not make needs one.

// KerberosLink is a principal's link as Settings and Administration show it.
type KerberosLink struct {
	UserID    int64     `json:"userId"`
	Username  string    `json:"username"`
	Principal string    `json:"principal"`
	LinkedBy  string    `json:"linkedBy" enum:"kerberos,admin,self"`
	CreatedAt time.Time `json:"createdAt"`
}

var (
	errPrincipalField = fault.Invalid("principal", "A principal is name@REALM, of this server's realm")
	errLinkGuest      = fault.Invalid("username", "Guests sign in with mailed codes only")
)

// LinkSelf binds the signed-in person's account to the principal of the
// ticket their browser presents (Settings, Security): they proved the
// account by their session (confirmed recently, the route's rule) and the
// principal by the ticket. The reply is the mutual-authentication token.
func (s *Service) LinkSelf(ctx context.Context, c auth.Client, actor audit.Actor, sess *session.Session, header string) ([]byte, error) {
	a := s.on(ctx)
	if a == nil {
		return nil, errOff
	}
	acc, err := s.check(ctx, a, c, header)
	if err != nil {
		return nil, err
	}
	return acc.Reply, s.putLink(ctx, actor, sess.UserID, principalKey(acc.Principal), "self")
}

// UnlinkSelf removes the signed-in person's link (none is no error).
func (s *Service) UnlinkSelf(ctx context.Context, actor audit.Actor, userID int64) error {
	return s.deleteLink(ctx, actor, userID)
}

// OwnLink is the person's link, nil when they have none.
func (s *Service) OwnLink(ctx context.Context, userID int64) (*KerberosLink, error) {
	rows, err := store.New(s.d.Pool).KerberosLinkOf(ctx, userID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	r := rows[0]
	return &KerberosLink{UserID: r.UserID, Principal: r.Principal, LinkedBy: r.LinkedBy, CreatedAt: r.CreatedAt}, nil
}

// Links lists every link, for Administration.
func (s *Service) Links(ctx context.Context) ([]KerberosLink, error) {
	rows, err := store.New(s.d.Pool).KerberosLinks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]KerberosLink, 0, len(rows))
	for _, r := range rows {
		out = append(out, KerberosLink{UserID: r.UserID, Username: r.Username, Principal: r.Principal, LinkedBy: r.LinkedBy, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// AdminLink binds a member's account (by username) to a principal an
// admin types: name@REALM, of the realm Kerberos is set up for (a
// principal of another realm could never sign in). Replaces the account's
// link; refused when the principal is another account's.
func (s *Service) AdminLink(ctx context.Context, actor audit.Actor, username, principal string) error {
	name, realm, ok := strings.Cut(strings.TrimSpace(principal), "@")
	st, _, err := s.Get(ctx)
	if err != nil {
		return err
	}
	if !ok || name == "" || strings.ContainsAny(name, "/@ ") || realm == "" || realm != st.Realm {
		return errPrincipalField
	}
	row, err := store.New(s.d.Pool).GetUserByUsername(ctx, strings.TrimSpace(username))
	if db.NotFound(err) {
		return fault.Invalid("username", "No account has this username")
	}
	if err != nil {
		return err
	}
	if row.Kind != users.KindUser {
		return errLinkGuest
	}
	return s.putLink(ctx, actor, row.ID, principalKey(kerberos.Principal{Name: name, Realm: realm}), "admin")
}

// AdminUnlink removes an account's link.
func (s *Service) AdminUnlink(ctx context.Context, actor audit.Actor, userID int64) error {
	return s.deleteLink(ctx, actor, userID)
}

// putLink writes a link and its audit entry; a principal already bound
// to another account is refused, never moved.
func (s *Service) putLink(ctx context.Context, actor audit.Actor, userID int64, key, by string) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		have, err := q.KerberosLinkByPrincipal(ctx, key)
		switch {
		case err == nil && have.UserID != userID:
			return errLinkedElsewhere
		case err != nil && !db.NotFound(err):
			return err
		}
		row, err := q.GetUser(ctx, userID)
		if err != nil {
			return err
		}
		if row.Kind != users.KindUser {
			return errLinkGuest
		}
		if err := q.PutKerberosLink(ctx, store.PutKerberosLinkParams{UserID: userID, Principal: key, LinkedBy: by}); err != nil {
			if db.IsUniqueViolation(err) {
				return errLinkedElsewhere
			}
			return err
		}
		return audit.Record(ctx, q, actor, audit.KerberosLinked, audit.UserTarget(row.ID, row.Username), map[string]any{"principal": key, "by": by})
	})
}

// deleteLink removes an account's link and records it when there was one.
func (s *Service) deleteLink(ctx context.Context, actor audit.Actor, userID int64) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		n, err := q.DeleteKerberosLink(ctx, userID)
		if err != nil || n == 0 {
			return err
		}
		row, err := q.GetUser(ctx, userID)
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.KerberosUnlinked, audit.UserTarget(row.ID, row.Username), nil)
	})
}
