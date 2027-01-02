package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth/session"
	"hearth/internal/fault"
	"hearth/internal/lookback"
	"hearth/internal/sso"
	"hearth/internal/users"
)

// Sign-in through the organisation's identity provider (internal/sso;
// docs/plans/organisations.md, O10a): Administration, Sign-in; the
// browser's round trip (start, callback), the native app's (start,
// exchange), linking an existing account with its password, and the
// provider's back-channel logout. Hearth is an OpenID Connect client
// only.

// ssoBindAge is the binding cookie's life: the round trip's.
const ssoBindAge = int(sso.FlowTTL / 1e9)

// ssoBindCookie is the cookie that binds a browser's round trip to it.
func (s *Server) ssoBindCookie(value string) http.Cookie {
	c := http.Cookie{Name: s.cookieName + "-sso", Value: value, Path: "/api/v1/auth/sso/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: s.cfg.Secure(), MaxAge: ssoBindAge}
	if value == "" {
		c.MaxAge = -1
	}
	return c
}

// cookieValue reads one cookie from a Cookie header.
func cookieValue(header, name string) string {
	r := http.Request{Header: http.Header{"Cookie": {header}}}
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

type ssoStartInput struct {
	Next    string `query:"next" maxLength:"2048" doc:"Where to land after signing in, a path of this site"`
	Confirm bool   `query:"confirm" doc:"A signed-in browser confirms by signing in at the provider again"`
}

// ssoRedirect is a 303 with cookies.
type ssoRedirect struct {
	Status       int
	Location     string   `header:"Location"`
	SetCookie    []string `header:"Set-Cookie"`
	CacheControl string   `header:"Cache-Control"`
}

func seeOther(to string, cookies ...http.Cookie) *ssoRedirect {
	out := &ssoRedirect{Status: http.StatusSeeOther, Location: to, CacheControl: "no-store"}
	for _, c := range cookies {
		out.SetCookie = append(out.SetCookie, c.String())
	}
	return out
}

type ssoCallbackInput struct {
	Code             string `query:"code" maxLength:"4096"`
	State            string `query:"state" maxLength:"512"`
	Error            string `query:"error" maxLength:"128"`
	ErrorDescription string `query:"error_description" maxLength:"1024"`
	Cookie           string `header:"Cookie"`
}

type ssoAppStartInput struct {
	Body struct {
		Challenge string `json:"challenge" minLength:"43" maxLength:"43" doc:"base64url SHA-256 of the app's own verifier (PKCE S256)"`
	}
}

type ssoAppStartOutput struct {
	Body struct {
		URL string `json:"url" doc:"Open in the system's browser sheet; it comes back to /app/signin/sso"`
	}
}

type ssoAppExchangeInput struct {
	Body struct {
		Code     string `json:"code" maxLength:"64"`
		Verifier string `json:"verifier" minLength:"43" maxLength:"128"`
	}
}

type ssoLinkInfoInput struct {
	Body struct {
		Ticket string `json:"ticket" maxLength:"64"`
	}
}

type ssoLinkInfoOutput struct {
	Body sso.LinkAccount
}

type ssoLinkInput struct {
	Body struct {
		Ticket   string `json:"ticket" maxLength:"64"`
		Password string `json:"password" maxLength:"1024"`
		Code     string `json:"code,omitempty" maxLength:"32" doc:"For an account with an authenticator app or a passkey (secondStep in the link's info): a code from the app, or a backup code"`
		Verifier string `json:"verifier,omitempty" maxLength:"128" doc:"The app's verifier, for a link the app began"`
	}
}

type ssoFrontchannelInput struct {
	Iss string `query:"iss" maxLength:"512"`
	SID string `query:"sid" maxLength:"255"`
}

type ssoLogoutInput struct {
	RawBody []byte `contentType:"application/x-www-form-urlencoded"`
}

type ssoAdminOutput struct {
	Body struct {
		Settings sso.ProviderSettings `json:"settings"`
		Status   sso.ProviderStatus   `json:"status"`
		// RedirectURI and LogoutURI are to be registered at the
		// provider.
		RedirectURI string `json:"redirectUri"`
		LogoutURI   string `json:"logoutUri"`
		// FrontchannelURI: the front-channel logout address, for a
		// provider that has no back-channel logout (Entra).
		FrontchannelURI string        `json:"frontchannelUri"`
		Groups          []users.Group `json:"groups"`
		// SP is Hearth as a SAML service provider: its metadata and
		// addresses, to give a SAML provider.
		SP sso.SPInfo `json:"sp"`
	}
}

type samlFormInput struct {
	RawBody []byte `contentType:"application/x-www-form-urlencoded"`
}

type samlFinishInput struct {
	Code   string `query:"c" maxLength:"64"`
	Cookie string `header:"Cookie"`
}

type samlSLOInput struct {
	rawQuery string
}

// Resolve keeps the query exactly as sent: the redirect binding's
// signature covers its bytes, so it is never parsed and encoded again.
func (in *samlSLOInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	in.rawQuery = u.RawQuery
	return nil
}

type ssoSaveInput struct {
	Body sso.ProviderInput
}

type ssoSaveOutput struct {
	Body sso.ProviderSettings
}

func (s *Server) registerSSO() {
	tags := []string{"Sign-in"}

	register(s, huma.Operation{OperationID: "sso-start", Method: http.MethodGet, Path: "/auth/sso/start", Tags: tags,
		DefaultStatus: http.StatusSeeOther, Summary: "Sign in through the organisation: to its provider",
		Description: "A top-level navigation. Sets the cookie that binds the round trip to this browser and answers 303 to the provider. " +
			"With confirm, a signed-in browser signs in at the provider again to confirm before security changes."}, Public,
		func(ctx context.Context, in *ssoStartInput) (*ssoRedirect, error) {
			o := sso.StartOptions{Next: safeNext(in.Next)}
			if in.Confirm {
				sess := cookieSession(ctx)
				if sess == nil || sess.State != session.Full || sess.App {
					return seeOther("/?sso=" + sso.CodeExpired), nil
				}
				o.Confirm = sess
			}
			to, bind, err := s.sso.Begin(ctx, o)
			if f, ok := fault.As(err); ok {
				// Off, or the provider not answering: the sign-in page
				// says so; nothing else is a page's business.
				code := sso.CodeUnavailable
				if f.Code == "sso_off" {
					code = sso.CodeOff
				}
				return seeOther("/?sso=" + code), nil
			}
			if err != nil {
				return nil, err
			}
			return seeOther(to, s.ssoBindCookie(bind)), nil
		})

	register(s, huma.Operation{OperationID: "sso-callback", Method: http.MethodGet, Path: "/auth/sso/callback", Tags: tags,
		DefaultStatus: http.StatusSeeOther, Summary: "The provider's answer (the redirect URI)",
		Description: "Answers 303: signed in (the session cookie) to where the sign-in began; to /signin/sso/link#<ticket> when an " +
			"existing account must be confirmed with its password; to /app/signin/sso?c=<code> for the app; otherwise to /?sso=<refusal>."}, Public,
		func(ctx context.Context, in *ssoCallbackInput) (*ssoRedirect, error) {
			q := url.Values{"code": {in.Code}, "state": {in.State}}
			if in.Error != "" {
				q.Set("error", in.Error)
			}
			out, err := s.sso.Callback(ctx, clientOf(ctx), q, cookieValue(in.Cookie, s.cookieName+"-sso"))
			countSignin("sso", err)
			if err != nil {
				return nil, err
			}
			cookies := []http.Cookie{s.ssoBindCookie("")}
			if out.Result != nil {
				cookies = append(cookies, s.sessionCookie(out.Result.Token))
				if out.Result.Known != "" {
					cookies = append(cookies, s.knownCookie(out.Result.Known))
				}
			}
			return seeOther(out.Next, cookies...), nil
		})

	register(s, huma.Operation{OperationID: "sso-app-start", Method: http.MethodPost, Path: "/auth/sso/app/start", Tags: tags,
		Summary: "The native app's sign-in through the organisation: the provider's address",
		Description: "X-Hearth-Client: app. The app opens url in ASWebAuthenticationSession or a Custom Tab; the round trip ends at " +
			"/app/signin/sso (the app's associated link) with ?c=<code> (POST /auth/sso/app/exchange), ?l=<ticket> (POST /auth/sso/link " +
			"with the account's password and the verifier) or ?e=<refusal>."}, Public,
		func(ctx context.Context, in *ssoAppStartInput) (*ssoAppStartOutput, error) {
			if !clientOf(ctx).App {
				return nil, errAppOnlyStart
			}
			to, _, err := s.sso.Begin(ctx, sso.StartOptions{App: true, Challenge: in.Body.Challenge})
			if err != nil {
				return nil, err
			}
			out := &ssoAppStartOutput{}
			out.Body.URL = to
			return out, nil
		})

	register(s, huma.Operation{OperationID: "sso-app-exchange", Method: http.MethodPost, Path: "/auth/sso/app/exchange", Tags: tags,
		Summary: "The native app trades its code and verifier for its session"}, Public,
		func(ctx context.Context, in *ssoAppExchangeInput) (*signinOutput, error) {
			res, err := s.sso.AppExchange(ctx, clientOf(ctx), in.Body.Code, in.Body.Verifier)
			countSignin("sso", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "sso-link-info", Method: http.MethodPost, Path: "/auth/sso/link/info", Tags: tags,
		Summary: "The account a provider's sign-in would be linked to"}, Public,
		func(ctx context.Context, in *ssoLinkInfoInput) (*ssoLinkInfoOutput, error) {
			info, err := s.sso.Link(ctx, clientOf(ctx), in.Body.Ticket)
			return &ssoLinkInfoOutput{Body: info}, err
		})

	register(s, huma.Operation{OperationID: "sso-link", Method: http.MethodPost, Path: "/auth/sso/link", Tags: tags,
		Summary:     "Link an existing account to the provider with its password, once, and sign in",
		Description: "An account with an authenticator app or a passkey also gives a code (401 second_step_required without one, wrong_code for a wrong one)."}, Public,
		func(ctx context.Context, in *ssoLinkInput) (*signinOutput, error) {
			res, err := s.sso.ConfirmLink(ctx, clientOf(ctx), in.Body.Ticket, in.Body.Password, in.Body.Code, in.Body.Verifier)
			countSignin("sso_link", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "sso-backchannel-logout", Method: http.MethodPost, Path: "/auth/sso/logout", Tags: tags,
		MaxBodyBytes: 16 << 10, Summary: "The provider's back-channel logout (logout_token, a form post from the provider's server)"}, Public,
		func(ctx context.Context, in *ssoLogoutInput) (*empty, error) {
			form, _ := url.ParseQuery(string(in.RawBody))
			return &empty{}, s.sso.BackchannelLogout(ctx, strings.TrimSpace(form.Get("logout_token")))
		})

	// Front-channel logout (Entra has no back-channel logout): the
	// provider loads this in a hidden frame of its own page when the
	// person signs out there. Its sessions through that provider session
	// end; the answer is an empty page that only the provider may frame.
	register(s, withBytes("A blank page", []string{"text/html"}, huma.Operation{OperationID: "sso-frontchannel-logout", Method: http.MethodGet, Path: "/auth/sso/frontchannel", Tags: tags,
		Summary: "The provider's front-channel logout (a hidden frame on the provider's sign-out page)"}), Public,
		func(ctx context.Context, in *ssoFrontchannelInput) (*huma.StreamResponse, error) {
			if err := s.sso.FrontchannelLogout(ctx, in.Iss, in.SID); err != nil {
				s.log.WarnContext(ctx, "sso: front-channel logout failed", "err", err)
			}
			ancestors := s.sso.FrameAncestor(ctx)
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "text/html; charset=utf-8")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; frame-ancestors "+ancestors)
				// The CSP's frame-ancestors decides; X-Frame-Options would
				// forbid every frame.
				hctx.SetHeader("X-Frame-Options", "")
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write([]byte("<!doctype html><title>Signed out</title>"))
			}}, nil
		})

	s.registerSAML(tags)

	admin := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-sso", Method: http.MethodGet, Path: "/admin/sso", Tags: admin,
		Summary: "The organisation's identity provider"}, Admin,
		func(ctx context.Context, _ *empty) (*ssoAdminOutput, error) {
			st, status, err := s.sso.Get(ctx)
			if err != nil {
				return nil, err
			}
			groups, err := s.users.ListGroups(ctx)
			if err != nil {
				return nil, err
			}
			out := &ssoAdminOutput{}
			out.Body.Settings, out.Body.Status, out.Body.RedirectURI, out.Body.LogoutURI = st, status, s.sso.RedirectURI(), s.sso.LogoutURI()
			out.Body.FrontchannelURI = s.sso.FrontchannelURI()
			// (Hearth's own SAML key is made here the first time, which a copy
			// for looking back cannot.)
			if out.Body.SP, err = s.sso.SP(ctx); err != nil && !lookback.Refused(err) {
				return nil, err
			}
			out.Body.Groups = []users.Group{}
			for _, g := range groups {
				out.Body.Groups = append(out.Body.Groups, users.Group{ID: g.ID, Name: g.Name})
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "admin-sso-save", Method: http.MethodPut, Path: "/admin/sso", Tags: admin,
		// Up to 1 MB of SAML metadata (saml.MaxMetadata), escaped as JSON.
		MaxBodyBytes: 4 << 20, Summary: "Save the organisation's identity provider"}, AdminFresh,
		func(ctx context.Context, in *ssoSaveInput) (*ssoSaveOutput, error) {
			st, err := s.sso.Save(ctx, actor(principal(ctx)), in.Body)
			return &ssoSaveOutput{Body: st}, err
		})
}

var errAppOnlyStart = fault.New(400, "app_only", "Send X-Hearth-Client: app")

// registerSAML is Hearth as a SAML 2.0 service provider (internal/sso
// saml.go, internal/saml): its metadata, the ACS the provider posts its
// answer to, the step that finishes the sign-in in the browser that
// began it, and single logout. The start is sso-start, as for OpenID
// Connect.
func (s *Server) registerSAML(tags []string) {
	register(s, withBytes("The metadata", []string{"application/samlmetadata+xml"}, huma.Operation{OperationID: "saml-metadata", Method: http.MethodGet, Path: "/auth/saml/metadata", Tags: tags,
		Summary: "Hearth's SAML service provider metadata (its entity ID)",
		Description: "Signed metadata to give the identity provider: the entity ID, the ACS and single logout addresses and the certificate " +
			"Hearth signs requests with and providers encrypt assertions to."}), Public,
		func(ctx context.Context, _ *empty) (*huma.StreamResponse, error) {
			md, err := s.sso.SPMetadata(ctx)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/samlmetadata+xml")
				hctx.SetHeader("Cache-Control", "no-cache")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(md)
			}}, nil
		})

	register(s, huma.Operation{OperationID: "saml-acs", Method: http.MethodPost, Path: "/auth/saml/acs", Tags: tags,
		DefaultStatus: http.StatusSeeOther, MaxBodyBytes: 512 << 10, Summary: "The SAML provider's answer (the assertion consumer service)",
		Description: "The HTTP-POST binding's SAMLResponse and RelayState, posted by the browser from the provider's page. Answers 303 to " +
			"/api/v1/auth/sso/saml/finish?c=<code>, or to /?sso=<refusal>."}, ProviderPost,
		func(ctx context.Context, in *samlFormInput) (*ssoRedirect, error) {
			form, _ := url.ParseQuery(string(in.RawBody))
			next, err := s.sso.ACS(ctx, clientOf(ctx), form)
			if err != nil {
				return nil, err
			}
			return seeOther(next), nil
		})

	register(s, huma.Operation{OperationID: "saml-finish", Method: http.MethodGet, Path: "/auth/sso/saml/finish", Tags: tags,
		DefaultStatus: http.StatusSeeOther, Summary: "Finish a SAML sign-in in the browser that began it",
		Description: "Answers 303 as the OpenID Connect callback does: signed in, to the link page, to the app's link, or to /?sso=<refusal>."}, Public,
		func(ctx context.Context, in *samlFinishInput) (*ssoRedirect, error) {
			out, err := s.sso.Finish(ctx, clientOf(ctx), in.Code, cookieValue(in.Cookie, s.cookieName+"-sso"))
			countSignin("sso", err)
			if err != nil {
				return nil, err
			}
			cookies := []http.Cookie{s.ssoBindCookie("")}
			if out.Result != nil {
				cookies = append(cookies, s.sessionCookie(out.Result.Token))
				if out.Result.Known != "" {
					cookies = append(cookies, s.knownCookie(out.Result.Known))
				}
			}
			return seeOther(out.Next, cookies...), nil
		})

	// Single logout: the redirect binding (a GET from the provider's
	// page) and the POST binding (from its page, or its server).
	slo := func(ctx context.Context, r *http.Request) (*ssoRedirect, error) {
		next, err := s.sso.SLO(ctx, r)
		if err != nil {
			return nil, err
		}
		return seeOther(next), nil
	}
	register(s, huma.Operation{OperationID: "saml-slo", Method: http.MethodGet, Path: "/auth/saml/slo", Tags: tags,
		DefaultStatus: http.StatusSeeOther, Summary: "SAML single logout (the redirect binding)",
		Description: "A signed LogoutRequest from the provider (the person's browser sessions through it end; answered with a signed " +
			"LogoutResponse back to the provider), or the provider's LogoutResponse to Hearth's own sign-out."}, Public,
		func(ctx context.Context, in *samlSLOInput) (*ssoRedirect, error) {
			if len(in.rawQuery) > 64<<10 {
				return nil, fault.Invalid("query", "Too long")
			}
			r, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.Origin()+"/api/v1/auth/saml/slo?"+in.rawQuery, nil)
			return slo(ctx, r)
		})
	register(s, huma.Operation{OperationID: "saml-slo-post", Method: http.MethodPost, Path: "/auth/saml/slo", Tags: tags,
		DefaultStatus: http.StatusSeeOther, MaxBodyBytes: 256 << 10, Summary: "SAML single logout (the POST binding)"}, ProviderPost,
		func(ctx context.Context, in *samlFormInput) (*ssoRedirect, error) {
			r, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Origin()+"/api/v1/auth/saml/slo", strings.NewReader(string(in.RawBody)))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return slo(ctx, r)
		})
}
