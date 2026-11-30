package sso

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"time"

	csaml "github.com/crewjam/saml"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/oidc"
	"hearth/internal/saml"
)

// SAML 2.0 sign-in (docs/plans/organisations.md, section 16): the same
// one provider, of kind "saml", with Hearth as a service provider. The
// protocol is internal/saml; what a sign-in does with the person
// (finish, resolve, confirmed) is the same code as for OpenID Connect.
//
// The round trip. The start (Begin) keeps a record under a random relay
// token in Valkey: the request's ID, the browser's binding hash, where to
// land, or the app's challenge. The provider posts its answer to the ACS
// from its own page, a cross-site POST that carries none of Hearth's
// cookies (SameSite), so the ACS checks the answer, keeps what it
// established under a one-time code and sends the browser on to Finish
// (a top-level GET, which does carry the binding cookie). Finish checks
// the binding and signs in. A login CSRF (someone else's assertion pushed
// into this browser) fails there, exactly as the OpenID Connect callback
// does. A sign-in started at the provider has no record and no binding:
// accepted only when the admins allow it (Settings.IdPInitiated), the
// SAML profile's known trade.

// ProviderSAML is the kind of a SAML identity provider.
const ProviderSAML = "saml"

// samlKeyContext binds the sealed service provider key to its column.
const samlKeyContext = "sso:saml-sp-key"

// samlFinishPath is where the ACS sends the browser on.
const samlFinishPath = "/api/v1/auth/sso/saml/finish"

// samlAnswer is what the ACS established, waiting for Finish.
type samlAnswer struct {
	Rec flowRec `json:"r"`
	// Solicited: the answer named a request of Hearth's (a record).
	Solicited bool   `json:"s,omitempty"`
	Signin    signin `json:"i"`
}

func samlFlowKey(relay string) string   { return kv.Prefix + "sso:saml:flow:" + hashHex(relay) }
func samlAnswerKey(code string) string  { return kv.Prefix + "sso:saml:answer:" + hashHex(code) }
func samlLogoutKey(relay string) string { return kv.Prefix + "sso:saml:logout:" + hashHex(relay) }
func samlReplayKey(id string) string    { return kv.Prefix + "sso:saml:seen:" + hashHex(id) }

// replay remembers the assertions and logout requests used, in Valkey, so
// one is accepted once across every process (the library asks).
type replay struct{ s *Service }

// Consume records id until it expires; an id seen before is refused.
func (r replay) Consume(id string, expires time.Time) error {
	ttl := time.Until(expires) + csaml.MaxClockSkew
	if ttl < time.Minute {
		ttl = time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := r.s.d.KV.Do(ctx, r.s.d.KV.B().Set().Key(samlReplayKey(id)).Value("1").Nx().Px(ttl).Build()).Error()
	if valkey.IsValkeyNil(err) {
		return csaml.ErrAssertionReplayed
	}
	return err
}

// spKey is Hearth's service provider key, made the first time it is
// needed (the first process to make one wins; the others read it).
func (s *Service) spKey(ctx context.Context) ([]byte, []byte, error) {
	q := store.New(s.d.Pool)
	rows, err := q.SAMLSPKey(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 {
		key, cert, err := saml.NewKey(s.d.Origin)
		if err != nil {
			return nil, nil, err
		}
		sealed, err := s.d.Box.Seal(key, samlKeyContext)
		if err != nil {
			return nil, nil, err
		}
		row, err := q.AddSAMLSPKey(ctx, store.AddSAMLSPKeyParams{KeyEnc: sealed, Cert: cert})
		if err != nil {
			return nil, nil, err
		}
		rows = []store.SamlSpKey{row}
	}
	key, err := s.d.Box.Open(rows[0].KeyEnc, samlKeyContext)
	return key, rows[0].Cert, err
}

// newSP makes a service provider from the settings (row nil: Hearth's own
// metadata only, before any provider is saved).
func (s *Service) newSP(ctx context.Context, row *store.SsoSetting) (*saml.SP, error) {
	keyDER, certDER, err := s.spKey(ctx)
	if err != nil {
		return nil, err
	}
	key, cert, err := saml.ParseKey(keyDER, certDER)
	if err != nil {
		return nil, err
	}
	cfg := saml.Config{Origin: s.d.Origin, Key: key, Cert: cert, Replay: replay{s}}
	if row != nil {
		if cfg.IdP, err = saml.ParseMetadata([]byte(row.SamlMetadata)); err != nil {
			return nil, err
		}
		cfg.Encrypted, cfg.IdPInitiated = row.SamlEncrypted, row.SamlIdpInitiated
	}
	return saml.New(cfg)
}

// SPInfo is what Administration, Sign-in shows to give the provider:
// Hearth's metadata (its address and the document), entity ID, and the
// ACS and single logout addresses.
type SPInfo struct {
	MetadataURL string `json:"metadataUrl"`
	EntityID    string `json:"entityId"`
	ACS         string `json:"acs"`
	SLO         string `json:"slo"`
	Metadata    string `json:"metadata"`
}

// SPMetadata is Hearth's service provider metadata (the public address
// serves it; a provider imports it from there or as a file).
func (s *Service) SPMetadata(ctx context.Context) ([]byte, error) {
	sp, err := s.newSP(ctx, nil)
	if err != nil {
		return nil, err
	}
	return sp.Metadata()
}

// SP is the service provider's addresses and metadata.
func (s *Service) SP(ctx context.Context) (SPInfo, error) {
	md, err := s.SPMetadata(ctx)
	if err != nil {
		return SPInfo{}, err
	}
	return SPInfo{MetadataURL: s.d.Origin + saml.MetadataPath, EntityID: s.d.Origin + saml.MetadataPath, ACS: s.d.Origin + saml.ACSPath,
		SLO: s.d.Origin + saml.SLOPath, Metadata: string(md)}, nil
}

// beginSAML starts a SAML round trip (Begin's SAML half).
func (s *Service) beginSAML(ctx context.Context, a *active, o StartOptions) (to, bind string, err error) {
	relay := randomToken()
	rec := flowRec{Next: o.Next, App: o.App, Challenge: o.Challenge}
	if !o.App {
		bind = randomToken()
		rec.Bind = hashHex(bind)
	}
	if o.Confirm != nil {
		rec.Confirm, rec.UserID = o.Confirm.ID, o.Confirm.UserID
	}
	to, rec.Request, err = a.sp.AuthnRequest(relay, o.Confirm != nil)
	if err != nil {
		s.d.Log.WarnContext(ctx, "sso: no SAML request", "err", err)
		return "", "", errUnavailable
	}
	if err := s.put(ctx, samlFlowKey(relay), rec, FlowTTL); err != nil {
		return "", "", err
	}
	return to, bind, nil
}

// ACS takes the provider's answer (SAMLResponse and RelayState, posted by
// the browser from the provider's page) and says where the browser goes
// next: Finish with a one-time code, or the sign-in page with a refusal.
func (s *Service) ACS(ctx context.Context, c auth.Client, form url.Values) (string, error) {
	a := s.on(ctx)
	if a == nil || a.sp == nil {
		return refused(false, CodeOff).Next, nil
	}
	relay := form.Get("RelayState")
	var rec flowRec
	solicited := false
	if relay != "" {
		ok, err := s.take(ctx, samlFlowKey(relay), &rec)
		if err != nil {
			return "", err
		}
		solicited = ok
	}
	var ids []string
	if solicited {
		ids = []string{rec.Request}
	} else if !a.row.SamlIdpInitiated {
		// No record: an old or replayed answer, or one the provider
		// started, which the admins have not allowed. Counted as a
		// one-time token that was wrong.
		if err := s.d.Auth.Ticket(ctx, c, tries.SSO, errGone, func() (bool, error) { return false, nil }); err != nil {
			if f, ok := fault.As(err); ok && f.Status == 429 {
				return refused(false, CodeTooMany).Next, nil
			}
		}
		return refused(false, CodeExpired).Next, nil
	}
	id, err := a.sp.Response(form.Get("SAMLResponse"), ids)
	if err != nil {
		s.d.Log.WarnContext(ctx, "sso: the SAML sign-in was not accepted", "err", err)
		return refused(rec.App, CodeFailed).Next, nil
	}
	si := signin{Subject: id.Subject, SID: id.SessionIndex, AuthTime: id.AuthnInstant, Claims: attributeClaims(id.Attributes),
		MFA: a.row.TrustMfa && id.MFA()}
	if !solicited {
		rec = flowRec{}
	}
	code := randomToken()
	if err := s.put(ctx, samlAnswerKey(code), samlAnswer{Rec: rec, Solicited: solicited, Signin: si}, codeTTL); err != nil {
		return "", err
	}
	return samlFinishPath + "?c=" + url.QueryEscape(code), nil
}

// attributeClaims are the assertion's attributes as claims: one value as
// text, several as a list (the claims' own shapes, which the settings'
// names read alike for both protocols).
func attributeClaims(attrs map[string][]string) oidc.Claims {
	out := oidc.Claims{}
	for name, vals := range attrs {
		switch len(vals) {
		case 0:
		case 1:
			out[name] = vals[0]
		default:
			list := make([]any, len(vals))
			for i, v := range vals {
				list[i] = v
			}
			out[name] = list
		}
	}
	return out
}

// Finish ends a SAML round trip in the browser that began it (its binding
// cookie), or the app's, from the ACS's one-time code.
func (s *Service) Finish(ctx context.Context, c auth.Client, code, cookie string) (Outcome, error) {
	var ans samlAnswer
	err := s.d.Auth.Ticket(ctx, c, tries.SSO, errGone, func() (bool, error) {
		if code == "" {
			return false, nil
		}
		ok, err := s.take(ctx, samlAnswerKey(code), &ans)
		bound := !ans.Solicited || ans.Rec.App ||
			(cookie != "" && subtle.ConstantTimeCompare([]byte(hashHex(cookie)), []byte(ans.Rec.Bind)) == 1)
		return ok && bound, err
	})
	if f, ok := fault.As(err); ok && f.Status == 429 {
		return refused(false, CodeTooMany), nil
	}
	if errors.Is(err, errGone) {
		return refused(false, CodeExpired), nil
	}
	if err != nil {
		return Outcome{}, err
	}
	a := s.on(ctx)
	if a == nil || a.sp == nil {
		return refused(ans.Rec.App, CodeOff), nil
	}
	return s.finish(ctx, c, a, ans.Rec, ans.Signin)
}

// samlSignOut is the address that signs the person out at the provider
// too (SignOutTo's SAML half): a LogoutRequest for their subject and the
// session's SessionIndex, whose answer comes back to SLO.
func (s *Service) samlSignOut(ctx context.Context, a *active, sess *session.Session) string {
	link, err := store.New(s.d.Pool).LinkOfUser(ctx, store.LinkOfUserParams{Issuer: a.row.Issuer, UserID: sess.UserID})
	if err != nil {
		return ""
	}
	relay := randomToken()
	to, id, err := a.sp.LogoutRequest(link.Subject, sess.SID, relay)
	if err != nil || to == "" {
		if err != nil {
			s.d.Log.WarnContext(ctx, "sso: no SAML sign-out request", "err", err)
		}
		return ""
	}
	if err := s.put(ctx, samlLogoutKey(relay), id, FlowTTL); err != nil {
		s.d.Log.WarnContext(ctx, "sso: SAML sign-out not kept", "err", err)
		return ""
	}
	return to
}

// SLO is the single logout address: the provider's LogoutRequest (the
// person signed out there, or at another service: their browser sessions
// through the provider end, as by back-channel logout; the apps stay) or
// its LogoutResponse to Hearth's own request. It says where the browser
// goes next: back to the provider with the answer, or Hearth's start.
func (s *Service) SLO(ctx context.Context, r *http.Request) (string, error) {
	a := s.on(ctx)
	if a == nil || a.sp == nil {
		return "/", errOff
	}
	if err := r.ParseForm(); err != nil {
		return "", errLogout
	}
	relay := r.FormValue("RelayState")
	if r.FormValue("SAMLResponse") != "" {
		var id string
		if ok, err := s.take(ctx, samlLogoutKey(relay), &id); err != nil || !ok {
			return "/", err
		}
		if err := a.sp.LogoutDone(r, []string{id}); err != nil {
			s.d.Log.WarnContext(ctx, "sso: SAML sign-out answer refused", "err", err)
		}
		return "/", nil
	}
	n, err := a.sp.LogoutNotice(r)
	if err != nil {
		s.d.Log.WarnContext(ctx, "sso: SAML logout request refused", "err", err)
		return "", errLogout
	}
	ended, err := s.endSAMLSessions(ctx, a, n)
	if err != nil {
		return "", err
	}
	if ended > 0 {
		s.d.Log.InfoContext(ctx, "sso: SAML logout", "sessions", ended)
	}
	to, err := a.sp.LogoutAnswer(n.ID, relay)
	if err != nil {
		return "", err
	}
	if to == "" {
		to = "/"
	}
	return to, nil
}

// endSAMLSessions ends the browser sessions a LogoutRequest names: those
// of its session indexes, else (none named) every browser session of the
// subject's account that came through the provider.
func (s *Service) endSAMLSessions(ctx context.Context, a *active, n *saml.LogoutNotice) (int, error) {
	q := store.New(s.d.Pool)
	link, err := q.LinkBySubject(ctx, store.LinkBySubjectParams{Issuer: a.row.Issuer, Subject: n.Subject})
	if db.NotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	ended := 0
	if len(n.SessionIndexes) == 0 {
		if ended, err = s.d.Auth.EndSSOSessions(ctx, link.UserID, ""); err != nil {
			return 0, err
		}
	}
	for _, si := range n.SessionIndexes {
		k, err := s.d.Auth.EndSSOSessions(ctx, link.UserID, si)
		if err != nil {
			return ended, err
		}
		ended += k
	}
	row, err := q.GetUser(ctx, link.UserID)
	if err != nil {
		return ended, err
	}
	return ended, audit.Record(ctx, q, audit.Actor{Name: "identity provider"}, audit.SSOLogout, audit.UserTarget(row.ID, row.Username),
		map[string]any{"sessions": ended, "protocol": "saml"})
}

// metadataEvery is how often a provider's metadata is read again from its
// address (its certificates roll over).
const metadataEvery = 24 * time.Hour

// refreshMetadata reads the provider's metadata again from its address
// when it is due (from the check job). A document that does not parse,
// or names another provider, is not taken: the one saved keeps working.
func (s *Service) refreshMetadata(ctx context.Context, a *active) error {
	r := a.row
	if r.SamlMetadataUrl == "" || (r.SamlMetadataAt != nil && time.Since(*r.SamlMetadataAt) < metadataEvery) {
		return nil
	}
	raw, ed, err := saml.Fetch(ctx, r.SamlMetadataUrl)
	if err != nil || ed.EntityID != r.Issuer {
		s.d.Log.WarnContext(ctx, "sso: the provider's metadata was not read again", "err", err)
		return nil
	}
	if err := store.New(s.d.Pool).SetSAMLMetadata(ctx, store.SetSAMLMetadataParams{SamlMetadata: string(raw),
		SamlMetadataUrl: r.SamlMetadataUrl, UpdatedAt: r.UpdatedAt}); err != nil {
		return err
	}
	s.forget()
	return nil
}
