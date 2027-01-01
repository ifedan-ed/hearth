package httpapi

import (
	"cmp"
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/push"
)

// pushDevice is a phone's push registration.
type pushDevice struct {
	Talk string `header:"X-Hearth-Talk" doc:"What the app can do in Talk that not every version can (docs/talk-servers.md); remembered with the registration"`
	// PhoneKey proves that a registration comes from the phone that
	// registered the token before (internal/push mayTake). A header, as
	// Talk's: a server that does not know it takes no notice.
	PhoneKey string `header:"X-Hearth-Phone-Key" pattern:"^[0-9a-f]{64}$" doc:"32 random bytes in hex the app makes once and keeps on the phone through sign-outs. The same key takes the phone's token over from somebody whose sign-out there never reached Hearth"`
	Body     struct {
		Platform string `json:"platform" enum:"ios,android"`
		Token    string `json:"token" minLength:"20" maxLength:"4096" doc:"The APNs device token (hex) or the FCM registration token"`
		// Environment is required for an iPhone (which APNs service its
		// build's tokens belong to) and must be left out for Android.
		Environment string `json:"environment,omitempty" enum:"production,development" doc:"iOS only: production (App Store, TestFlight, ad hoc builds) or development"`
		// Kind: alert (notifications, the default), voip (Hearth Talk's
		// calls: the PushKit token on an iPhone, the Talk app's FCM token
		// on Android, which carries its new messages too) or chat (Hearth
		// Talk's notifications of new messages on an iPhone).
		Kind string `json:"kind,omitempty" enum:"alert,voip,chat" default:"alert" doc:"alert: notifications; voip: calls ringing Hearth Talk (the PushKit token on iOS; on Android Talk's one FCM token, which also carries its new messages); chat: Hearth Talk's notifications of new messages on iOS (its APNs alert token)"`
	}
}

type pushToken struct {
	Body struct {
		Token string `json:"token" minLength:"1" maxLength:"4096"`
	}
}

type pushReport struct {
	Body push.Report
}

// errNotApp: push needs the phone app's own session, which the device is
// bound to (a browser's session or an app password cannot register one).
var errNotApp = fault.New(403, "app_only", "Only the Hearth app registers for push")

// registerPush is the phone app's push registration (internal/push). Each
// operation needs an app session: the device is bound to it, so a sign-out
// stops the pushes.
func (s *Server) registerPush() {
	tags := []string{"Push"}
	appSession := func(ctx context.Context) (*Principal, error) {
		p := principal(ctx)
		if p.Session == nil || !p.Session.App {
			return nil, errNotApp
		}
		return p, nil
	}
	register(s, huma.Operation{OperationID: "push-register", Method: http.MethodPost, Path: "/push/devices", Tags: tags,
		Summary: "Register this phone for push notifications", DefaultStatus: 204}, Browser,
		func(ctx context.Context, in *pushDevice) (*empty, error) {
			p, err := appSession(ctx)
			if err != nil {
				return nil, err
			}
			return nil, s.push.Register(ctx, p.User.ID, p.Session.ID, in.Body.Platform, in.Body.Token, in.Body.Environment, cmp.Or(in.Body.Kind, push.KindAlert), readsBetween(in.Talk), in.PhoneKey)
		})
	register(s, huma.Operation{OperationID: "push-unregister", Method: http.MethodDelete, Path: "/push/devices", Tags: tags,
		Summary: "Stop push notifications to this phone", DefaultStatus: 204}, Browser,
		func(ctx context.Context, in *pushToken) (*empty, error) {
			p, err := appSession(ctx)
			if err != nil {
				return nil, err
			}
			return nil, s.push.Unregister(ctx, p.User.ID, in.Body.Token)
		})
	register(s, huma.Operation{OperationID: "push-test", Method: http.MethodPost, Path: "/push/test", Tags: tags,
		Summary: "Send a test notification to one's own phones"}, Browser,
		func(ctx context.Context, _ *empty) (*pushReport, error) {
			r, err := s.push.Test(ctx, principal(ctx).User.ID)
			return &pushReport{Body: r}, err
		})

	s.registerWebPush()
}

// webSubscription is a browser's PushSubscription as its toJSON() gives it.
type webSubscription struct {
	Body struct {
		Endpoint string `json:"endpoint" minLength:"1" maxLength:"2048" doc:"The push service's address for this browser"`
		Keys     struct {
			P256dh string `json:"p256dh" minLength:"1" maxLength:"200" doc:"The browser's P-256 public key, base64url"`
			Auth   string `json:"auth" minLength:"1" maxLength:"100" doc:"The browser's auth secret, base64url"`
		} `json:"keys"`
	}
}

type webEndpoint struct {
	Body struct {
		Endpoint string `json:"endpoint" minLength:"1" maxLength:"2048"`
	}
}

type webKey struct {
	Body struct {
		PublicKey string `json:"publicKey" doc:"The server's VAPID public key (base64url), the applicationServerKey to subscribe with"`
	}
}

// errNotBrowser: a browser subscription is bound to a browser's own
// session (the phone apps register through /push/devices, and their web
// views must not add a second notification of everything).
var errNotBrowser = fault.New(403, "browser_only", "Only a browser subscribes to browser notifications")

// registerWebPush is browsers' Web Push subscriptions (internal/push
// web.go): the key to subscribe with, and keeping or forgetting this
// browser's subscription, bound to its session.
func (s *Server) registerWebPush() {
	tags := []string{"Push"}
	browserSession := func(ctx context.Context) (*Principal, error) {
		p := principal(ctx)
		if p.Session == nil || p.Session.App {
			return nil, errNotBrowser
		}
		return p, nil
	}
	register(s, huma.Operation{OperationID: "web-push-key", Method: http.MethodGet, Path: "/push/web/key", Tags: tags,
		Summary: "The key browsers subscribe to notifications with"}, Browser,
		func(ctx context.Context, _ *empty) (*webKey, error) {
			k, err := s.push.WebKey()
			if err != nil {
				return nil, err
			}
			out := &webKey{}
			out.Body.PublicKey = k
			return out, nil
		})
	register(s, huma.Operation{OperationID: "web-push-subscribe", Method: http.MethodPut, Path: "/push/web", Tags: tags,
		Summary: "Send notifications to this browser", DefaultStatus: 204}, Browser,
		func(ctx context.Context, in *webSubscription) (*empty, error) {
			p, err := browserSession(ctx)
			if err != nil {
				return nil, err
			}
			return nil, s.push.RegisterWeb(ctx, p.User.ID, p.Session.ID, in.Body.Endpoint, in.Body.Keys.P256dh, in.Body.Keys.Auth)
		})
	register(s, huma.Operation{OperationID: "web-push-unsubscribe", Method: http.MethodDelete, Path: "/push/web", Tags: tags,
		Summary: "Stop notifications to this browser", DefaultStatus: 204}, Browser,
		func(ctx context.Context, in *webEndpoint) (*empty, error) {
			p, err := browserSession(ctx)
			if err != nil {
				return nil, err
			}
			return nil, s.push.UnregisterWeb(ctx, p.User.ID, in.Body.Endpoint)
		})
}
