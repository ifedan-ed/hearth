// Package sso is signing in to Hearth through the organisation's own
// identity provider (docs/plans/organisations.md, O10a and section 16):
// Zitadel, Keycloak, Microsoft Entra, Google Workspace, Okta, AD FS,
// Shibboleth. Hearth is an OpenID Connect client (relying party) or a
// SAML 2.0 service provider only, never a provider for anything else.
//
// The parts, each in its file:
//
//   - sso.go: the settings Administration, Sign-in saves (issuer, client,
//     claims, accounts made at first sign-in or only by invitation, group
//     mapping), kept for a few seconds per process with the live client.
//   - flow.go: the browser's and the native app's round trip (PKCE, state,
//     nonce, the browser bound by a cookie, the app by its own verifier),
//     finding or making the account, linking an existing account by its
//     verified address with the person's password the first time, and the
//     fresh round trip that stands for a password confirmation.
//   - check.go: asking the provider, every few minutes, whether it still
//     knows each linked person (their refresh token), so access ends when
//     the provider disables or deletes someone; and back-channel logout.
//   - saml.go: the same round trip, sign-out and logout for a SAML
//     provider; what happens to the person is flow.go's for both.
//
// The protocols are internal/oidc and internal/saml. Sessions are made by internal/auth's
// signIn (SignInSSO), so the organisation's policies, the session limits
// and the audit apply as for every way in; accounts and groups change
// only through internal/users. Off until an admin saves the provider and
// switches it on: a Hearth without it signs in exactly as before.
package sso

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/oidc"
	"hearth/internal/saml"
	"hearth/internal/secretbox"
	"hearth/internal/users"
)

// Accounts: what a first sign-in by somebody without an account does.
const (
	// AccountsCreate: an account is made (a member, never an admin).
	AccountsCreate = "create"
	// AccountsInvite: only somebody with an open invitation to the
	// provider's verified address gets one; others are refused.
	AccountsInvite = "invite"
)

// CallbackPath is Hearth's redirect URI, registered at the provider.
const CallbackPath = "/api/v1/auth/sso/callback"

// LogoutPath is the back-channel logout URI, registered at the provider
// when it offers back-channel logout.
const LogoutPath = "/api/v1/auth/sso/logout"

// GroupMapping is one group mapping: a value of the groups claim and the
// Hearth group it makes the person a member of.
type GroupMapping struct {
	Value     string `json:"value" minLength:"1" maxLength:"256"`
	GroupID   int64  `json:"groupId"`
	GroupName string `json:"groupName,omitempty" readOnly:"true"`
}

// ProviderSettings are the provider's settings as Administration, Sign-in shows
// them: never the client secret, only whether there is one.
type ProviderSettings struct {
	Enabled bool `json:"enabled"`
	// Provider is the kind: "oidc" for any standard OpenID Connect
	// provider, "entra" for Microsoft Entra ID (entra.go), "saml" for a
	// SAML 2.0 identity provider (saml.go). For SAML, Issuer is the
	// provider's entity ID (read from its metadata), the client and
	// scopes are unused, and the claims name its attributes.
	Provider      string   `json:"provider" enum:"oidc,entra,saml"`
	Name          string   `json:"name" maxLength:"64"`
	Issuer        string   `json:"issuer" maxLength:"512" required:"false"`
	ClientID      string   `json:"clientId" maxLength:"256" required:"false"`
	HasSecret     bool     `json:"hasSecret" readOnly:"true"`
	Scopes        []string `json:"scopes" maxItems:"16" required:"false"`
	ClaimUsername string   `json:"claimUsername" maxLength:"128"`
	ClaimEmail    string   `json:"claimEmail" maxLength:"128"`
	ClaimName     string   `json:"claimName" maxLength:"128"`
	ClaimGroups   string   `json:"claimGroups" maxLength:"128"`
	Accounts      string   `json:"accounts" enum:"create,invite"`
	// TrustMFA: the provider's own second step (its amr claim says mfa)
	// counts for a two-factor policy and for Passwords' and Talk's
	// "Require two-factor".
	TrustMFA bool `json:"trustMfa"`
	// SignoutProvider: Hearth's sign-out signs out at the provider too.
	SignoutProvider bool           `json:"signoutProvider"`
	Groups          []GroupMapping `json:"groups"`
	UpdatedAt       time.Time      `json:"updatedAt,omitzero" readOnly:"true"`

	// SAML only. MetadataURL is where the provider's metadata is read
	// (again every day); Metadata the document itself, pasted when there
	// is no address. TrustEmail: the provider vouches for the addresses
	// it sends (SAML has no email_verified). Encrypted: only encrypted
	// assertions are accepted. IdPInitiated: sign-ins started at the
	// provider are accepted.
	MetadataURL  string `json:"metadataUrl,omitempty" maxLength:"2048"`
	Metadata     string `json:"metadata,omitempty" maxLength:"1048576"`
	TrustEmail   bool   `json:"trustEmail,omitempty"`
	Encrypted    bool   `json:"encrypted,omitempty"`
	IdPInitiated bool   `json:"idpInitiated,omitempty"`
}

// ProviderInput is what Administration, Sign-in saves: ProviderSettings, with the secret
// typed ("" keeps the stored one) or cleared.
type ProviderInput struct {
	ProviderSettings
	ClientSecret string `json:"clientSecret,omitempty" maxLength:"1024"`
	ClearSecret  bool   `json:"clearSecret,omitempty"`
}

// ProviderStatus is what the admin page shows of the links.
type ProviderStatus struct {
	// Links: accounts linked to the provider's subjects; Checked: of
	// those, the ones Hearth asks again every few minutes (a refresh
	// token, which needs the offline_access scope); Disabled: accounts
	// the provider no longer knows.
	Links    int64 `json:"links"`
	Checked  int64 `json:"checked"`
	Disabled int64 `json:"disabled"`
}

// Deps is what the Service is built on.
type Deps struct {
	Pool  *pgxpool.Pool
	KV    valkey.Client
	Box   *secretbox.Box
	Auth  *auth.Service
	Users *users.Service
	Log   *slog.Logger
	// Origin is Hearth's public origin: the redirect URI and where the
	// browser comes back to.
	Origin string
	// Off: a copy for looking back, which cannot reach the provider: never
	// on, whatever the settings say.
	Off bool
}

// Service is the provider's sign-in.
type Service struct {
	d Deps

	mu  sync.Mutex
	cur *active
	at  time.Time
	// newClient makes the protocol client (tests point it at fakes).
	newClient func(oidc.Config) (*oidc.Client, error)
}

// active is the saved settings with their live client and mapping, as
// one process keeps them for keepFor.
type active struct {
	row    store.SsoSetting
	secret string
	// client is an OpenID Connect provider's, sp a SAML provider's: one
	// of the two, by the row's kind.
	client *oidc.Client
	sp     *saml.SP
	groups []store.SSOGroupMapRow
}

// keepFor is how long a process trusts its copy of the settings: a
// signed-out page and every sign-in read them, and a change reaches all
// processes within it.
const keepFor = 5 * time.Second

// New makes the Service.
func New(d Deps) *Service {
	return &Service{d: d, newClient: oidc.New}
}

// RedirectURI is the callback to register at the provider.
func (s *Service) RedirectURI() string { return s.d.Origin + CallbackPath }

// LogoutURI is the back-channel logout address to register.
func (s *Service) LogoutURI() string { return s.d.Origin + LogoutPath }

// secretContext binds the sealed client secret to its column.
const secretContext = "sso:client-secret"

// load is the active settings (nil: none saved), read again after
// keepFor.
func (s *Service) load(ctx context.Context) (*active, error) {
	s.mu.Lock()
	if !s.at.IsZero() && time.Since(s.at) < keepFor {
		a := s.cur
		s.mu.Unlock()
		return a, nil
	}
	s.mu.Unlock()
	q := store.New(s.d.Pool)
	rows, err := q.SSOSettings(ctx)
	if err != nil {
		return nil, err
	}
	var a *active
	if len(rows) == 1 {
		a, err = s.activate(ctx, q, rows[0])
		if err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	// The client keeps its discovery and keys: reused while the
	// settings it was made from are unchanged.
	if a != nil && s.cur != nil && s.cur.row.UpdatedAt.Equal(a.row.UpdatedAt) {
		a.client, a.sp = s.cur.client, s.cur.sp
	}
	s.cur, s.at = a, time.Now()
	s.mu.Unlock()
	return a, nil
}

// activate opens a saved row: its secret and its protocol client.
func (s *Service) activate(ctx context.Context, q *store.Queries, row store.SsoSetting) (*active, error) {
	a := &active{row: row}
	var err error
	if a.groups, err = q.SSOGroupMap(ctx); err != nil {
		return nil, err
	}
	if row.Provider == ProviderSAML {
		a.sp, err = s.newSP(ctx, &row)
		return a, err
	}
	if len(row.ClientSecretEnc) > 0 {
		b, err := s.d.Box.Open(row.ClientSecretEnc, secretContext)
		if err != nil {
			return nil, err
		}
		a.secret = string(b)
	}
	c, err := s.newClient(oidc.Config{Issuer: row.Issuer, ClientID: row.ClientID, ClientSecret: a.secret, RedirectURI: s.RedirectURI(), Scopes: row.Scopes})
	if err != nil {
		return nil, err
	}
	a.client = c
	return a, nil
}

// forget drops this process's copy (after a save here).
func (s *Service) forget() {
	s.mu.Lock()
	s.cur, s.at = nil, time.Time{}
	s.mu.Unlock()
}

// on is the active settings when the provider is switched on, else nil.
func (s *Service) on(ctx context.Context) *active {
	if s.d.Off {
		return nil
	}
	a, err := s.load(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, "sso: settings not read", "err", err)
		return nil
	}
	if a == nil || !a.row.Enabled {
		return nil
	}
	return a
}

// On says whether the provider is switched on (auth's SSO-only policies
// ask, through SetSSO).
func (s *Service) On(ctx context.Context) bool { return s.on(ctx) != nil }

// Name is the button's words when the provider is on, else "".
func (s *Service) Name(ctx context.Context) string {
	if a := s.on(ctx); a != nil {
		return a.row.Name
	}
	return ""
}

// Get is the settings for Administration, Sign-in (zero ProviderSettings, with
// the suggestions filled in by the page, when none are saved).
func (s *Service) Get(ctx context.Context) (ProviderSettings, ProviderStatus, error) {
	q := store.New(s.d.Pool)
	rows, err := q.SSOSettings(ctx)
	if err != nil || len(rows) == 0 {
		// Nothing saved: the kinds a new provider starts as on
		// Administration's screen, so the answer stays within their
		// values (a standard OpenID Connect provider; invited accounts).
		return ProviderSettings{Provider: "oidc", Accounts: "invite", Scopes: []string{}, Groups: []GroupMapping{}}, ProviderStatus{}, err
	}
	r := rows[0]
	out := ProviderSettings{Enabled: r.Enabled, Provider: r.Provider, Name: r.Name, Issuer: r.Issuer, ClientID: r.ClientID, HasSecret: len(r.ClientSecretEnc) > 0,
		Scopes: r.Scopes, ClaimUsername: r.ClaimUsername, ClaimEmail: r.ClaimEmail, ClaimName: r.ClaimName, ClaimGroups: r.ClaimGroups,
		Accounts: r.Accounts, TrustMFA: r.TrustMfa, SignoutProvider: r.SignoutProvider, UpdatedAt: r.UpdatedAt, Groups: []GroupMapping{},
		MetadataURL: r.SamlMetadataUrl, Metadata: r.SamlMetadata, TrustEmail: r.SamlTrustEmail, Encrypted: r.SamlEncrypted, IdPInitiated: r.SamlIdpInitiated}
	maps, err := q.SSOGroupMap(ctx)
	if err != nil {
		return out, ProviderStatus{}, err
	}
	for _, m := range maps {
		out.Groups = append(out.Groups, GroupMapping{Value: m.ClaimValue, GroupID: m.GroupID, GroupName: m.GroupName})
	}
	c, err := q.CountLinks(ctx, r.Issuer)
	return out, ProviderStatus{Links: c.Links, Checked: c.Checked, Disabled: c.Disabled}, err
}

var (
	errIssuer = fault.Invalid("issuer", "The provider did not answer at this issuer")
	errFields = fault.Invalid("fields", "Fill in the name, the provider and the claims")
)

// Save stores the settings for everyone (an admin, with a fresh
// confirmation). Switched on, an OpenID Connect issuer must answer with a
// discovery document naming itself, so a typo never becomes a sign-in
// button that fails; a SAML provider's metadata must be read and checked
// at every save (its entity ID becomes the issuer). The secret is sealed;
// the audit entry lists the fields, never it.
func (s *Service) Save(ctx context.Context, actor audit.Actor, in ProviderInput) (ProviderSettings, error) {
	in.Name, in.Issuer, in.ClientID = strings.TrimSpace(in.Name), strings.TrimSpace(in.Issuer), strings.TrimSpace(in.ClientID)
	in.ClaimUsername, in.ClaimEmail = strings.TrimSpace(in.ClaimUsername), strings.TrimSpace(in.ClaimEmail)
	in.ClaimName, in.ClaimGroups = strings.TrimSpace(in.ClaimName), strings.TrimSpace(in.ClaimGroups)
	in.MetadataURL, in.Metadata = strings.TrimSpace(in.MetadataURL), strings.TrimSpace(in.Metadata)
	if in.Provider != ProviderOIDC && in.Provider != ProviderEntra && in.Provider != ProviderSAML {
		return ProviderSettings{}, fault.Invalid("provider", "Not a kind of provider")
	}
	if in.Name == "" || in.ClaimUsername == "" || in.ClaimEmail == "" || in.ClaimName == "" ||
		(in.Accounts != AccountsCreate && in.Accounts != AccountsInvite) {
		return ProviderSettings{}, errFields
	}
	for _, m := range in.Groups {
		if strings.TrimSpace(m.Value) == "" || m.GroupID == 0 {
			return ProviderSettings{}, fault.Invalid("groups", "Each mapping needs a value and a group")
		}
	}
	if len(in.Groups) > 0 && in.ClaimGroups == "" {
		return ProviderSettings{}, fault.Invalid("groups", "Name the groups claim to map groups")
	}
	q := store.New(s.d.Pool)
	old, err := q.SSOSettings(ctx)
	if err != nil {
		return ProviderSettings{}, err
	}
	p := store.SaveSSOSettingsParams{Enabled: in.Enabled, Name: in.Name, ClaimUsername: in.ClaimUsername, ClaimEmail: in.ClaimEmail,
		ClaimName: in.ClaimName, ClaimGroups: in.ClaimGroups, Accounts: in.Accounts, TrustMfa: in.TrustMFA, SignoutProvider: in.SignoutProvider,
		Provider: in.Provider, Scopes: []string{}}
	if in.Provider == ProviderSAML {
		err = s.checkSAML(ctx, in, &p)
	} else {
		err = s.checkOIDC(ctx, in, old, &p)
	}
	if err != nil {
		return ProviderSettings{}, err
	}
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if _, err := q.SaveSSOSettings(ctx, p); err != nil {
			return err
		}
		if err := q.ClearSSOGroupMap(ctx); err != nil {
			return err
		}
		for _, m := range in.Groups {
			if _, err := q.GetGroup(ctx, m.GroupID); db.NotFound(err) {
				return fault.Invalid("group_unknown", "Unknown group")
			} else if err != nil {
				return err
			}
			if err := q.AddSSOGroupMap(ctx, store.AddSSOGroupMapParams{ClaimValue: strings.TrimSpace(m.Value), GroupID: m.GroupID}); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, actor, audit.SSOChanged, audit.Target{Type: "sso", Name: in.Name}, map[string]any{
			"enabled": in.Enabled, "provider": in.Provider, "issuer": p.Issuer, "clientId": p.ClientID, "scopes": p.Scopes, "accounts": in.Accounts,
			"claims": []string{in.ClaimUsername, in.ClaimEmail, in.ClaimName, in.ClaimGroups}, "trustMfa": in.TrustMFA,
			"signoutProvider": in.SignoutProvider, "groups": len(in.Groups), "secret": len(p.ClientSecretEnc) > 0,
			"metadataUrl": p.SamlMetadataUrl, "trustEmail": p.SamlTrustEmail, "encrypted": p.SamlEncrypted, "idpInitiated": p.SamlIdpInitiated})
	})
	if err != nil {
		return ProviderSettings{}, err
	}
	s.forget()
	out, _, err := s.Get(ctx)
	return out, err
}

// checkOIDC checks an OpenID Connect provider's fields for Save and fills
// in what is stored: the issuer, the client, the sealed secret (typed, or
// the one kept), the scopes (openid always first).
func (s *Service) checkOIDC(ctx context.Context, in ProviderInput, old []store.SsoSetting, p *store.SaveSSOSettingsParams) error {
	scopes := []string{"openid"}
	for _, sc := range in.Scopes {
		sc = strings.TrimSpace(sc)
		if sc != "" && !slices.Contains(scopes, sc) && !strings.ContainsAny(sc, " \t\"\\") {
			scopes = append(scopes, sc)
		}
	}
	if in.Issuer == "" || in.ClientID == "" {
		return errFields
	}
	if err := oidc.CheckIssuer(in.Issuer); err != nil {
		return fault.Invalid("issuer", "Use the provider's https address")
	}
	var sealed []byte
	var err error
	switch {
	case in.ClientSecret != "":
		if sealed, err = s.d.Box.Seal([]byte(in.ClientSecret), secretContext); err != nil {
			return err
		}
	case !in.ClearSecret && len(old) == 1 && old[0].Provider != ProviderSAML:
		sealed = old[0].ClientSecretEnc
	}
	if in.Enabled {
		secret := in.ClientSecret
		if secret == "" && len(sealed) > 0 {
			b, err := s.d.Box.Open(sealed, secretContext)
			if err != nil {
				return err
			}
			secret = string(b)
		}
		c, err := s.newClient(oidc.Config{Issuer: in.Issuer, ClientID: in.ClientID, ClientSecret: secret, RedirectURI: s.RedirectURI(), Scopes: scopes})
		if err != nil {
			return fault.Invalid("issuer", "Use the provider's https address")
		}
		if _, err := c.Discover(ctx); err != nil {
			s.d.Log.WarnContext(ctx, "sso: the issuer did not answer", "err", err)
			return errIssuer
		}
	}
	p.Issuer, p.ClientID, p.ClientSecretEnc, p.Scopes = in.Issuer, in.ClientID, sealed, scopes
	return nil
}

var (
	errMetadata    = fault.Invalid("metadata", "Give the provider's metadata address or its metadata")
	errMetadataBad = fault.Invalid("metadata", "Not an identity provider's metadata")
	errMetadataURL = fault.Invalid("metadataUrl", "The provider's metadata could not be read at this address")
)

// checkSAML checks a SAML provider's fields for Save: the metadata, read
// from its address now (when one is given) or as pasted, must describe an
// identity provider with redirect sign-in and a signing certificate. Its
// entity ID is the issuer accounts are linked under.
func (s *Service) checkSAML(ctx context.Context, in ProviderInput, p *store.SaveSSOSettingsParams) error {
	raw := []byte(in.Metadata)
	if in.MetadataURL != "" {
		if err := saml.CheckURL(in.MetadataURL); err != nil {
			return fault.Invalid("metadataUrl", "Use the provider's https address")
		}
		var err error
		if raw, _, err = saml.Fetch(ctx, in.MetadataURL); err != nil {
			s.d.Log.WarnContext(ctx, "sso: the provider's metadata was not read", "err", err)
			return errMetadataURL
		}
		now := time.Now()
		p.SamlMetadataAt = &now
	}
	if len(raw) == 0 {
		return errMetadata
	}
	if len(raw) > saml.MaxMetadata {
		return errMetadataBad
	}
	ed, err := saml.ParseMetadata(raw)
	if err != nil {
		s.d.Log.WarnContext(ctx, "sso: the provider's metadata was refused", "err", err)
		return errMetadataBad
	}
	if len(ed.EntityID) > 512 {
		return errMetadataBad
	}
	p.Issuer, p.SamlMetadataUrl, p.SamlMetadata = ed.EntityID, in.MetadataURL, string(raw)
	p.SamlTrustEmail, p.SamlEncrypted, p.SamlIdpInitiated = in.TrustEmail, in.Encrypted, in.IdPInitiated
	return nil
}

// errOff answers the routes of the round trip while the provider is off.
var errOff = fault.New(404, "sso_off", "Sign-in through the organisation is not set up")

// managedGroups are the mapped groups, and those the claim's values
// make the person a member of.
func (a *active) managedGroups(values []string) (managed, want []int64) {
	for _, m := range a.groups {
		if !slices.Contains(managed, m.GroupID) {
			managed = append(managed, m.GroupID)
		}
		if slices.Contains(values, m.ClaimValue) && !slices.Contains(want, m.GroupID) {
			want = append(want, m.GroupID)
		}
	}
	return managed, want
}

// keepsRefresh says whether refresh tokens are kept for the checks: only
// with offline_access, whose tokens outlive the provider's own session
// (a plain refresh token ends with it, and refusing one would then say
// nothing about the person).
func (a *active) keepsRefresh() bool { return slices.Contains(a.row.Scopes, "offline_access") }

// emailVerified says whether the provider vouches for the address it sent:
// OpenID Connect's email_verified (and Entra's own claims), or, for SAML,
// which has no such claim, the admins' word that it does.
func (a *active) emailVerified(claims oidc.Claims, email string) bool {
	if a.row.Provider == ProviderSAML {
		return email != "" && a.row.SamlTrustEmail
	}
	return emailVerified(a.row.Provider, claims, email)
}

// isRefusal tells a provider's refusal of the person from its silence,
// or from a refusal of only the token (Entra: refusedFor).
func (a *active) isRefusal(err error) bool { return refusedFor(a.row.Provider, err) }

// SealedColumns are single sign-on's secrets sealed with the master key:
// the provider's client secret, people's refresh tokens and the SAML
// service provider key (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "sso_settings", Column: "client_secret_enc", Context: secretbox.Fixed(secretContext)},
	{Table: "identity_links", Column: "refresh_enc", Context: secretbox.Fixed(refreshContext)},
	{Table: "saml_sp_keys", Column: "key_enc", Context: secretbox.Fixed(samlKeyContext)},
}
