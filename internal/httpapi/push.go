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
	Body struct {
		Platform string `json:"platform" enum:"ios,android"`
		Token    string `json:"token" minLength:"20" maxLength:"4096" doc:"The APNs device token (hex) or the FCM registration token"`
		// Environment is required for an iPhone (which APNs service its
		// build's tokens belong to) and must be left out for Android.
		Environment string `json:"environment,omitempty" enum:"production,development" doc:"iOS only: production (App Store, TestFlight, ad hoc builds) or development"`
		// Kind: alert (notifications, the default) or voip (Hearth Talk's
		// calls: the PushKit token on an iPhone, the Talk app's FCM token
		// on Android).
		Kind string `json:"kind,omitempty" enum:"alert,voip" default:"alert" doc:"alert: notifications; voip: calls ringing Hearth Talk (the PushKit token on iOS)"`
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
			return nil, s.push.Register(ctx, p.User.ID, p.Session.ID, in.Body.Platform, in.Body.Token, in.Body.Environment, cmp.Or(in.Body.Kind, push.KindAlert))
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
}
