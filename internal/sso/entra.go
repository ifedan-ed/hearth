package sso

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/oidc"
)

// Microsoft Entra ID (docs/plans/organisations.md, section 6, "Microsoft
// Entra ID"). Entra speaks OpenID Connect, with four differences Hearth
// handles when the provider's kind is "entra":
//
//   - No email_verified. Entra's own signals stand for it: the optional
//     claim xms_edov (the address's domain is verified by the tenant's
//     owner), or the address being one of verified_primary_email and
//     verified_secondary_email. Without one of them the address is not
//     trusted: an existing account is never linked by it, and it is not
//     kept on a new one. The admin enables those optional claims in the
//     app registration (the docs say how).
//   - Groups overage: a person in more groups than a token holds (200 in
//     a JWT) gets no groups claim but _claim_names/_claim_sources pointing
//     at Microsoft Graph. Hearth does not call Graph: the mapped groups are
//     then left as they are, and the docs recommend app roles (the roles
//     claim), which never overflow.
//   - A refused refresh token is not always a person removed: Entra
//     answers invalid_grant for a session that only expired or now needs
//     its own second step too. Only the codes that say the account is
//     disabled, gone or locked count (entraGone).
//   - Front-channel logout only (no back-channel): FrontchannelLogout
//     ends the sessions of the provider session Entra names.

// Provider kinds.
const (
	ProviderOIDC  = "oidc"
	ProviderEntra = "entra"
)

// entraGone are Entra's codes (AADSTS) for a person who may no longer
// sign in: disabled (50057), not in the tenant (50034), locked (50053),
// deleted or not found in the directory (50020 for a guest removed from
// the tenant, 700016 never: that is the app). Every other refusal says
// only that the token is spent.
var entraGone = []int{50057, 50034, 50053, 50020}

// emailVerified says whether the provider vouches for the address.
func emailVerified(kind string, claims oidc.Claims, email string) bool {
	if email == "" {
		return false
	}
	if claims.Bool("email_verified") {
		return true
	}
	if kind != ProviderEntra {
		return false
	}
	if claims.Bool("xms_edov") {
		return true
	}
	for _, name := range []string{"verified_primary_email", "verified_secondary_email"} {
		for _, v := range claims.Values(name) {
			if strings.EqualFold(strings.TrimSpace(v), email) {
				return true
			}
		}
	}
	return false
}

// groupsOverflowed says whether the token left the groups claim out for
// a source to ask instead (Entra's groups overage): the mapped groups
// must then stay as they are.
func groupsOverflowed(claims oidc.Claims, claim string) bool {
	names, ok := claims["_claim_names"].(map[string]any)
	if !ok {
		return false
	}
	_, over := names[claim]
	return over
}

// refusedFor tells whether a refused refresh token means the person no
// longer has access, for this provider's kind.
func refusedFor(kind string, err error) bool {
	if !errors.Is(err, oidc.ErrInvalidGrant) {
		return false
	}
	if kind != ProviderEntra {
		return true
	}
	var g *oidc.GrantError
	if !errors.As(err, &g) || len(g.Codes) == 0 {
		return false
	}
	for _, c := range g.Codes {
		if slices.Contains(entraGone, c) {
			return true
		}
	}
	return false
}

// FrontchannelPath is the front-channel logout URI (OpenID Connect
// Front-Channel Logout 1.0), registered at Entra as the app's "Front-
// channel logout URL": the provider loads it in a hidden frame when the
// person signs out there.
const FrontchannelPath = "/api/v1/auth/sso/frontchannel"

// FrontchannelURI is the front-channel logout address to register.
func (s *Service) FrontchannelURI() string { return s.d.Origin + FrontchannelPath }

// FrontchannelLogout ends the browser sessions that came through the
// provider session sid (front-channel logout: Entra sends sid, and iss
// when asked to). Nothing is signed, so it acts only on a provider
// session id, which only the provider and the person's sessions know,
// and never on an account as a whole; an iss other than the provider's
// ends nothing. The apps stay signed in, as for back-channel logout.
func (s *Service) FrontchannelLogout(ctx context.Context, iss, sid string) error {
	a := s.on(ctx)
	if a == nil || a.client == nil || sid == "" || (iss != "" && iss != a.row.Issuer) {
		return nil // nothing to end; the frame is empty either way
	}
	return s.endBySID(ctx, sid, "Front-channel")
}

// endBySID ends the browser sessions of a provider session when the
// provider named only that (channel: how it told, for the audit log).
func (s *Service) endBySID(ctx context.Context, sid, channel string) error {
	n, err := s.d.Auth.EndSSOSessionsBySID(ctx, sid)
	if err != nil || n == 0 {
		return err
	}
	return audit.Record(ctx, store.New(s.d.Pool), audit.Actor{Name: "identity provider"}, audit.SSOLogout, audit.Target{Type: "sso", Name: channel},
		map[string]any{"sessions": n})
}

// FrameAncestor is who may frame the front-channel logout page: the
// issuer's origin (Entra's sign-out page is on it), 'none' while the
// provider is off.
func (s *Service) FrameAncestor(ctx context.Context) string {
	a := s.on(ctx)
	if a == nil || a.client == nil {
		return "'none'"
	}
	u, err := url.Parse(a.row.Issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "'none'"
	}
	// The issuer passed oidc.CheckIssuer when saved (https, but for tests'
	// local providers).
	return u.Scheme + "://" + u.Host
}
