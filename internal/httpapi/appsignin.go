package httpapi

// A native app signed in on this server's web page (internal/auth
// appsignin.go): the app's two calls (start, exchange) and the page's
// three (read, allow, cancel). The page is /connect/app/<request>, beside
// "Connect a device" and under the address the association files leave to
// the browser, so the app never opens its own sign-in page.

import (
	"context"
	"net"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
)

// webSignin is what an app's sign-in screen needs to know about signing in
// on the web page.
type webSignin struct {
	// Passkeys: the page can ask for a passkey. Browsers allow them only on
	// https and for a host name, never for an IP address.
	Passkeys bool   `json:"passkeys" doc:"The page can ask for a passkey (https and a host name)"`
	SSO      string `json:"sso,omitempty" doc:"The organisation's sign-in is on: its name, for the button"`
}

func (s *Server) webSigninInfo(ctx context.Context) webSignin {
	host := s.cfg.PublicURL.Hostname()
	out := webSignin{Passkeys: net.ParseIP(host) == nil && (s.cfg.PublicURL.Scheme == "https" || host == "localhost")}
	if s.sso != nil {
		out.SSO = s.sso.Name(ctx)
	}
	return out
}

type appSigninStartInput struct {
	Body struct {
		Client     string `json:"client" enum:"hearth,talk" doc:"The app that asks"`
		Platform   string `json:"platform" enum:"ios,ipados,macos,android"`
		DeviceName string `json:"deviceName" maxLength:"400" doc:"The device's name, shown on the page and in the person's sessions"`
		Challenge  string `json:"challenge" minLength:"43" maxLength:"43" doc:"base64url SHA-256 of the app's own verifier (PKCE S256)"`
		State      string `json:"state" minLength:"43" maxLength:"43" doc:"32 random bytes in base64url, given back with the code"`
	}
}

type appSigninStartOutput struct {
	Body struct {
		URL       string `json:"url" doc:"The page to open in the system's browser sheet"`
		ExpiresIn int    `json:"expiresIn" doc:"Seconds the person has to answer"`
	}
}

type appSigninExchangeInput struct {
	Body struct {
		Client   string `json:"client" enum:"hearth,talk"`
		Code     string `json:"code" maxLength:"64"`
		Verifier string `json:"verifier" minLength:"43" maxLength:"128"`
	}
}

type appSigninPath struct {
	Request string `path:"request" maxLength:"64"`
}

type appSigninDecideInput struct {
	Request string `path:"request" maxLength:"64"`
	// Platform is the system a Chromium browser is on, sent by itself.
	Platform string `header:"Sec-CH-UA-Platform" maxLength:"64"`
}

type appSigninOutput struct{ Body auth.AppSigninView }

type appSigninDecidedOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		URL string `json:"url" doc:"Where the browser goes next: the app"`
	}
}

func (s *Server) registerAppSignin() {
	tags := []string{"Sign-in"}
	register(s, huma.Operation{OperationID: "app-signin-start", Method: http.MethodPost, Path: "/auth/app-signin/start", Tags: tags,
		DefaultStatus: http.StatusCreated, MaxBodyBytes: 4 << 10, Summary: "A native app begins signing in on this server's web page",
		Description: "X-Hearth-Client: app; a browser gets 403 app_only. The app opens url in the system's browser sheet " +
			"(ASWebAuthenticationSession, a Custom Tab). The person signs in there in any way this server has and allows the app; the " +
			"browser then goes to the app's own registered address (hearth://signin or hearthtalk://signin; on Android as an intent for " +
			"the app's package) with code, state and iss (this server's origin), or error=access_denied, state and iss. The app refuses " +
			"an answer whose state or iss is not its own, and trades the code at POST /auth/app-signin/exchange. No address is ever " +
			"taken from the request."}, Public,
		func(ctx context.Context, in *appSigninStartInput) (*appSigninStartOutput, error) {
			b := in.Body
			id, err := s.auth.StartAppSignin(ctx, clientOf(ctx), auth.AppSigninRequest{Client: b.Client, Platform: b.Platform,
				Device: b.DeviceName, Challenge: b.Challenge, State: b.State})
			if err != nil {
				return nil, err
			}
			out := &appSigninStartOutput{}
			out.Body.URL, out.Body.ExpiresIn = s.cfg.Origin()+"/connect/app/"+id, int(auth.AppSigninTTL.Seconds())
			return out, nil
		})

	register(s, huma.Operation{OperationID: "app-signin-exchange", Method: http.MethodPost, Path: "/auth/app-signin/exchange", Tags: tags,
		MaxBodyBytes: 4 << 10, Summary: "The native app trades its code and verifier for its session",
		Description: "X-Hearth-Client: app. Answers as a sign-in does, with a session of the app's own (its token in the body). The code " +
			"works once and for a minute; one that is unknown, used, expired, another app's or another verifier's answers 401 " +
			"app_signin_refused and is spent. Recorded in the audit log."}, Public,
		func(ctx context.Context, in *appSigninExchangeInput) (*signinOutput, error) {
			res, err := s.auth.ExchangeAppSignin(ctx, clientOf(ctx), in.Body.Client, in.Body.Code, in.Body.Verifier)
			countSignin("app_browser", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "app-signin", Method: http.MethodGet, Path: "/security/app-signins/{request}", Tags: tags,
		Summary: "The app waiting to be signed in: its name, its device and where it asked from"}, Browser,
		func(ctx context.Context, in *appSigninPath) (*appSigninOutput, error) {
			v, err := s.auth.AppSignin(ctx, clientOf(ctx), in.Request)
			return &appSigninOutput{Body: v}, err
		})

	decide := func(allow bool) func(context.Context, *appSigninDecideInput) (*appSigninDecidedOutput, error) {
		return func(ctx context.Context, in *appSigninDecideInput) (*appSigninDecidedOutput, error) {
			to, err := s.auth.DecideAppSignin(ctx, clientOf(ctx), in.Platform, principal(ctx).Session, in.Request, allow)
			if err != nil {
				return nil, err
			}
			out := &appSigninDecidedOutput{CacheControl: "no-store"}
			out.Body.URL = to
			return out, nil
		}
	}
	register(s, huma.Operation{OperationID: "app-signin-allow", Method: http.MethodPost, Path: "/security/app-signins/{request}/allow", Tags: tags,
		Summary: "Sign the waiting app in to this account",
		Description: "Refused, with the request left waiting, when a new sign-in of this person's would be: 403 sso_required, 403 " +
			"two_factor_setup_required (the grace period is over), 403 sign_in_again (this browser signed in before the account had " +
			"a second step); and 409 other_system when the app says it is on another system than this browser."}, Fresh, decide(true))
	register(s, huma.Operation{OperationID: "app-signin-cancel", Method: http.MethodPost, Path: "/security/app-signins/{request}/cancel", Tags: tags,
		Summary: "Refuse the waiting app"}, Browser, decide(false))
}
