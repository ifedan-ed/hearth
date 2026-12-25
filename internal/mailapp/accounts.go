package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/secretbox"
)

// Kinds and sign-ins of an account (mail_accounts.kind, .auth).
const (
	KindJMAP = "jmap"
	KindIMAP = "imap"

	AuthOAuth    = "oauth"
	AuthPassword = "password"
	AuthToken    = "token"
)

// MailAccount is one mailbox as its owner's account list shows it.
type MailAccount struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind" enum:"jmap,imap"`
	Auth     string `json:"auth" enum:"oauth,password,token"`
	Server   string `json:"server"`
	Username string `json:"username"`
	// Provider is google or microsoft for their OAuth sign-in over IMAP.
	Provider string `json:"provider,omitempty"`
	// Error is why it does not work now; NeedsSignIn: only signing in
	// again fixes it.
	Error       string `json:"error"`
	NeedsSignIn bool   `json:"needsSignIn"`
	// Colour is one of Colours: the mailbox's mark in lists and the sidebar.
	Colour string `json:"colour" enum:"blue,orange,violet,green,pink,teal,amber,slate"`
	// Native: the person's own address on Hearth Mail, listed first, the
	// default sender of new mail; only an admin removes it.
	Native bool `json:"native"`
	// Owned: a mailbox of the organisation's mail server assigned to the
	// person, connected by Hearth itself (the native one is): they cannot
	// remove it, only hide it.
	Owned bool `json:"owned"`
	// Hidden: the person took it out of their lists; it stays connected.
	Hidden bool `json:"hidden"`

	userID   int64
	settings Settings
	// sealed is the sign-in as the row holds it, to tell a connection
	// opened with an older one (conns.go staleConn).
	sealed []byte
}

// Settings are how to reach an account, apart from its secret
// (mail_accounts.settings).
type Settings struct {
	// SessionURL is a JMAP account's session (<base>/.well-known/jmap).
	SessionURL string `json:"sessionUrl,omitempty"`
	// OAuth is the client and endpoints of an OAuth account.
	OAuth *OAuthClient `json:"oauth,omitempty"`
	// IMAP is an IMAP account's servers and identity.
	IMAP *IMAPSettings `json:"imap,omitempty"`
}

// OAuthClient is how Hearth renews an OAuth account's access.
type OAuthClient struct {
	Issuer             string `json:"issuer"`
	ClientID           string `json:"clientId"`
	TokenEndpoint      string `json:"tokenEndpoint"`
	RevocationEndpoint string `json:"revocationEndpoint,omitempty"`
	// Provider is google or microsoft (their client secret comes from the
	// settings, never the database); empty for a mail server's own OAuth.
	Provider string `json:"provider,omitempty"`
}

// IMAPSettings are an IMAP and SMTP account's servers and identity.
type IMAPSettings struct {
	Host         string `json:"host" maxLength:"253"`
	Port         int    `json:"port" minimum:"1" maximum:"65535"`
	Security     string `json:"security" enum:"tls,starttls,none"`
	Username     string `json:"username" maxLength:"254"`
	SMTPHost     string `json:"smtpHost" maxLength:"253"`
	SMTPPort     int    `json:"smtpPort" minimum:"1" maximum:"65535"`
	SMTPSecurity string `json:"smtpSecurity" enum:"tls,starttls,none"`
	// SMTPUsername defaults to Username when empty.
	SMTPUsername string `json:"smtpUsername,omitempty" maxLength:"254"`
	// SieveHost and SievePort: ManageSieve for rules and out of office
	// (Dovecot); empty when the server has none.
	SieveHost string `json:"sieveHost,omitempty" maxLength:"253"`
	SievePort int    `json:"sievePort,omitempty" minimum:"0" maximum:"65535"`
	// Name and Email are the identity mail is sent as.
	Name  string `json:"name" maxLength:"128"`
	Email string `json:"email" maxLength:"254"`
	// FilesSent: the server keeps a copy of sent mail itself (Gmail), so
	// Hearth must not file a second one.
	FilesSent bool `json:"filesSent,omitempty"`
}

// fromRow turns a database row into an Account.
func fromRow(r store.MailAccount) MailAccount {
	a := MailAccount{ID: r.ID, Kind: r.Kind, Auth: r.Auth, Server: r.Server, Username: r.Username, Error: r.Error,
		NeedsSignIn: r.NeedsSignin, Colour: r.Colour, Native: r.Native, Owned: r.Owned || r.Native, Hidden: r.Hidden, userID: r.UserID, sealed: r.Secret}
	_ = json.Unmarshal(r.Settings, &a.settings)
	if a.settings.OAuth != nil {
		a.Provider = a.settings.OAuth.Provider
	}
	return a
}

// Ref is the account id as the web app's references carry it.
func (a MailAccount) Ref() string { return strconv.FormatInt(a.ID, 10) }

// Accounts lists a person's mailboxes in their order.
func (s *Service) Accounts(ctx context.Context, u User) ([]MailAccount, error) {
	rows, err := store.New(s.pool).MailAccounts(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]MailAccount, len(rows))
	for i, r := range rows {
		out[i] = fromRow(r)
	}
	return out, nil
}

// Account is one of a person's mailboxes; anyone else's is not found.
func (s *Service) Account(ctx context.Context, u User, id int64) (MailAccount, error) {
	r, err := store.New(s.pool).MailAccount(ctx, store.MailAccountParams{ID: id, UserID: u.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return MailAccount{}, ErrNoAccount
	}
	if err != nil {
		return MailAccount{}, err
	}
	return fromRow(r), nil
}

// accountByID is an account whoever owns it (the jobs and the watcher,
// which act for the owner).
func (s *Service) accountByID(ctx context.Context, id int64) (MailAccount, error) {
	r, err := store.New(s.pool).MailAccountByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return MailAccount{}, ErrNoAccount
	}
	if err != nil {
		return MailAccount{}, err
	}
	return fromRow(r), nil
}

// sealContext binds a sealed secret to its row: a value copied into
// another account's row does not open there.
func sealContext(id int64) string { return "mail-account:" + strconv.FormatInt(id, 10) }

// save adds the account, or renews the same login on the same server
// (signing in again), sealing the secret to the row. It returns the
// account and whether it was new. A mailbox the person's mail policy
// does not allow is refused here, whichever way it was added (native:
// the person's own Hearth Mail mailbox, which every policy allows).
func (s *Service) save(ctx context.Context, u User, kind, auth, server, username string, st Settings, sec Secret, native bool) (MailAccount, error) {
	if !native {
		ok, err := s.allows(ctx, u.ID, addressOf(username, st))
		if err != nil {
			return MailAccount{}, err
		}
		if !ok {
			return MailAccount{}, ErrMailPolicy
		}
	}
	settings, err := json.Marshal(st)
	if err != nil {
		return MailAccount{}, err
	}
	var out MailAccount
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		colour, err := s.nextColour(ctx, q, u.ID)
		if err != nil {
			return err
		}
		row, err := q.UpsertMailAccount(ctx, store.UpsertMailAccountParams{UserID: u.ID, Kind: kind, Auth: auth, Server: server,
			Username: username, Settings: settings, Secret: []byte{0}, Colour: colour})
		if err != nil {
			return err
		}
		sealed, err := s.seal(row.ID, sec)
		if err != nil {
			return err
		}
		if err := q.SetMailSecret(ctx, store.SetMailSecretParams{ID: row.ID, Secret: sealed}); err != nil {
			return err
		}
		out = fromRow(row)
		return nil
	})
	if err != nil {
		return MailAccount{}, err
	}
	// A renewed account starts from fresh connections, and is followed now.
	s.dropConn(out.ID)
	select {
	case s.poke <- struct{}{}:
	default:
	}
	if s.index != nil {
		// Its mail is read into the search index from now, not from the
		// index's next sweep.
		if err := s.index.Reload(ctx); err != nil {
			s.log.WarnContext(ctx, "mail: the search index was not told of the mailbox", "account", out.ID, "err", err)
		}
	}
	s.announceAccounts(ctx, u.ID)
	return out, nil
}

// Remove disconnects a mailbox: its OAuth grant revoked at the server
// (best effort), its timed work and search vectors deleted, and the row.
// Nothing on the mail server is touched.
func (s *Service) Remove(ctx context.Context, u User, id int64) error {
	a, err := s.Account(ctx, u, id)
	if err != nil {
		return err
	}
	if a.Native || a.Owned {
		return ErrNativeMailbox
	}
	return s.remove(ctx, u, a)
}

// remove is Remove's work once who may remove it is settled (the person
// for an additional mailbox, an admin for the native one and for one
// assigned to the person).
func (s *Service) remove(ctx context.Context, u User, a MailAccount) error {
	id := a.ID
	if a.Auth == AuthOAuth {
		if sec, err := s.secretOf(ctx, a.ID); err == nil {
			s.revoke(ctx, a, sec)
		}
	}
	q := store.New(s.pool)
	if a.Native {
		if _, err := q.DeleteNativeMailAccount(ctx, u.ID); errors.Is(err, pgx.ErrNoRows) {
			return ErrNoAccount
		} else if err != nil {
			return err
		}
	} else if a.Owned {
		ids, err := q.DeleteOwnedMailAccount(ctx, store.DeleteOwnedMailAccountParams{UserID: u.ID, Address: strings.ToLower(a.Username)})
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return ErrNoAccount
		}
	} else {
		n, err := q.DeleteMailAccount(ctx, store.DeleteMailAccountParams{ID: id, UserID: u.ID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNoAccount
		}
	}
	s.dropConn(id)
	s.forgetJobs(ctx, id)
	if s.index != nil {
		if err := s.index.ForgetAccount(ctx, id); err != nil {
			s.log.WarnContext(ctx, "mail: a removed account not taken out of the search index", "account", id, "err", err)
		}
	}
	_ = s.kv.Do(ctx, s.kv.B().Hdel().Key(unreadKey(u.ID)).Field(a.Ref()).Build()).Error()
	s.announceAccounts(ctx, u.ID)
	return nil
}

// MailboxRemoved tells Hearth that the mailbox at this address was
// removed from Hearth Mail (Administration, Mailboxes): every person's
// connected mailbox with that login is marked signed out at once, its
// connection closed, so nothing of Hearth's signs in to it again.
//
// Without it the push follower and the indexer go on signing in to the
// removed mailbox. Each try is a wrong password to the mail server, and
// once Hearth's own lockout holds the login (the channel counts the
// tries, all from Hearth's address) the server answers "try again" (503)
// rather than "refused", so Hearth never reaches "Sign in again" and
// keeps going; the server counts every try against Hearth's address and
// bans it, and then nobody's mail through Hearth works (seen in the full
// run's mail part, 2026-12-06: 93 tries in 7 minutes from one removed
// mailbox). The login is matched alone, whatever the account's server:
// an address on Hearth Mail's own domain is not a login elsewhere.
func (s *Service) MailboxRemoved(ctx context.Context, address string) {
	rows, err := store.New(s.pool).MailAccountsByUsername(ctx, []string{strings.ToLower(address)})
	if err != nil {
		s.log.WarnContext(ctx, "mail: a removed mailbox's accounts were not found", "err", err)
		return
	}
	for _, r := range rows {
		s.setState(ctx, fromRow(r), "Removed from the mail server", true)
		s.dropConn(r.ID)
	}
}

// setState records why an account does not work (empty: it works again)
// and tells its owner's tabs when that changed.
func (s *Service) setState(ctx context.Context, a MailAccount, errText string, needsSignIn bool) {
	if a.Error == errText && a.NeedsSignIn == needsSignIn {
		return
	}
	if err := store.New(s.pool).SetMailAccountState(ctx, store.SetMailAccountStateParams{ID: a.ID, Error: errText, NeedsSignin: needsSignIn}); err != nil {
		s.log.WarnContext(ctx, "mail: account state not saved", "account", a.ID, "err", err)
		return
	}
	s.announceAccounts(ctx, a.userID)
}

// stateOf words a connection error for the account list.
func stateOf(err error) (string, bool) {
	switch {
	case err == nil:
		return "", false
	case errors.Is(err, jmap.ErrUnauthorized), errors.Is(err, ErrNeedsSignIn):
		return "Signed out", true
	default:
		if f, ok := fault.As(err); ok {
			return f.Message, false
		}
		return "Not reachable", false
	}
}

// Prefs are a person's mail settings.
type Prefs struct {
	View     string `json:"view"`
	Semantic bool   `json:"semantic"`
	// ComposeFont and ComposeSize: what new text is written in (one of
	// ComposeFonts, ComposeSizes).
	ComposeFont string `json:"composeFont"`
	ComposeSize int16  `json:"composeSize"`
	// OtherContacts: people written to are kept as Other contacts
	// (others.go).
	OtherContacts bool `json:"otherContacts"`
	// Invitations: which invitations arriving by mail are put in Hearth
	// Calendar unanswered (arrivals.go): known, always or never.
	Invitations string `json:"invitations" enum:"known,always,never"`
}

// Prefs reads them (defaults when never set).
func (s *Service) Prefs(ctx context.Context, u User) (Prefs, error) {
	p, err := store.New(s.pool).MailPrefs(ctx, u.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The table's defaults (migrations 70, 84 and 208), for a person
		// who never set any: mail is searched, Other contacts kept, and
		// invitations from people they know put in Calendar.
		return Prefs{Semantic: true, ComposeFont: "sans", ComposeSize: 11, OtherContacts: true, Invitations: InvitationsKnown}, nil
	}
	return Prefs{View: p.View, Semantic: p.Semantic, ComposeFont: p.ComposeFont, ComposeSize: p.ComposeSize,
		OtherContacts: p.OtherContacts, Invitations: p.Invitations}, err
}

// SetView remembers the view to open first ("all", an account id, or "").
func (s *Service) SetView(ctx context.Context, u User, view string) error {
	if view != "" && view != "all" {
		if _, err := strconv.ParseInt(view, 10, 64); err != nil {
			return fault.New(400, "bad_view", "Unknown view")
		}
	}
	return store.New(s.pool).SetMailView(ctx, store.SetMailViewParams{UserID: u.ID, View: view})
}

// SetSemantic switches the search of a person's mail (the content
// index holding it) on or off; off removes all of it from the index at
// once.
func (s *Service) SetSemantic(ctx context.Context, u User, on bool) error {
	if err := store.New(s.pool).SetMailSemantic(ctx, store.SetMailSemanticParams{UserID: u.ID, Semantic: on}); err != nil {
		return err
	}
	if s.index == nil {
		return nil
	}
	if !on {
		return s.index.ForgetUser(ctx, u.ID)
	}
	return s.index.Reload(ctx)
}

// SemanticAccounts lists the accounts of people with search by meaning
// on, for the indexer.
func (s *Service) SemanticAccounts(ctx context.Context) ([]struct{ UserID, AccountID int64 }, error) {
	rows, err := store.New(s.pool).SemanticMailAccounts(ctx)
	out := make([]struct{ UserID, AccountID int64 }, len(rows))
	for i, r := range rows {
		out[i].UserID, out[i].AccountID = r.UserID, r.ID
	}
	return out, err
}

// accountEvent is what tabs hear when the account list changed.
type accountEvent struct {
	At time.Time `json:"at"`
}

// announceAccounts tells a person's tabs to reload their account list.
func (s *Service) announceAccounts(ctx context.Context, userID int64) {
	if err := s.hub.Publish(context.WithoutCancel(ctx), []int64{userID}, nil, EventAccounts, accountEvent{At: time.Now()}); err != nil {
		s.log.WarnContext(ctx, "mail: account change not announced", "err", err)
	}
}

// parseRef reads an account id from a reference.
func parseRef(ref string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(ref), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("bad account %q", ref)
	}
	return id, nil
}

// SealedColumns is the mail account secret sealed with the master key
// (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "mail_accounts", Column: "secret", Fields: []string{"id"}, Context: secretbox.ByID(sealContext)},
}
