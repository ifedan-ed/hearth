package httpapi

// The person's side of sync devices (docs/sync-api.md 3.2 and 3.6): the
// "Connect a device" page's grant (read, connect, cancel) and the device
// list under Settings. These are browser operations, not the sync API's:
// they take the browser's session, and connecting or removing a device
// needs a recent password confirmation, as an app password does.
//
// Connect is what gives a device the person's files, and for a browser
// grant it is one press with nothing typed. What stands in front of it is
// what stands in front of every browser operation that changes something
// (access.go: the session's cookie, its CSRF token, the page's own
// origin; the phone app's session carries a bearer token instead, which
// no web page can make a browser send), plus MemberFresh; the page is
// never framed (middleware.go). It
// must stay a POST registered through register, with no way to allow a
// device from an address alone.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
	"hearth/internal/fault"
)

type devicesOutput struct {
	Body struct {
		Devices []auth.SyncDeviceInfo `json:"devices"`
	}
}

type devicePath struct {
	ID string `path:"id" maxLength:"24"`
}

type grantPath struct {
	Grant string `path:"grant" maxLength:"64"`
}

type grantOutput struct{ Body auth.GrantView }

type grantConnectInput struct {
	Grant string `path:"grant" maxLength:"64"`
	Body  struct {
		// Code is what a code grant's device shows, as the person typed
		// it; a browser grant's connect (Allow) has none.
		Code *string `json:"code,omitempty" minLength:"1" maxLength:"32"`
	}
}

type grantConnectOutput struct {
	Body struct {
		Device auth.SyncDeviceInfo `json:"device"`
	}
}

func (s *Server) registerSecurityDevices() {
	tags := []string{"Security"}
	register(s, huma.Operation{OperationID: "devices", Method: http.MethodGet, Path: "/security/devices", Tags: tags,
		Summary: "The person's sync devices"}, Browser,
		func(ctx context.Context, _ *empty) (*devicesOutput, error) {
			list, err := s.auth.ListSyncDevices(ctx, principal(ctx).User.ID)
			if err != nil {
				return nil, err
			}
			out := &devicesOutput{}
			out.Body.Devices = list
			return out, nil
		})

	register(s, huma.Operation{OperationID: "device-remove", Method: http.MethodDelete, Path: "/security/devices/{id}", Tags: tags,
		Summary: "Remove a sync device: its sign-in ends at once", DefaultStatus: http.StatusNoContent}, Fresh,
		func(ctx context.Context, in *devicePath) (*empty, error) {
			id, ok := auth.ParseDeviceID(in.ID)
			if !ok {
				return nil, fault.NotFound
			}
			return &empty{}, s.auth.RemoveSyncDevice(ctx, principal(ctx).User.ID, id)
		})

	register(s, huma.Operation{OperationID: "device-grant", Method: http.MethodGet, Path: "/security/device-grants/{grant}", Tags: tags,
		Summary: "A device waiting to be connected: its name, its system and where it asked from (never its code)"}, Member,
		func(ctx context.Context, in *grantPath) (*grantOutput, error) {
			g, err := s.auth.GrantInfo(ctx, clientOf(ctx), in.Grant)
			if err != nil {
				return nil, err
			}
			return &grantOutput{Body: g}, nil
		})

	register(s, huma.Operation{OperationID: "device-grant-connect", Method: http.MethodPost, Path: "/security/device-grants/{grant}/connect", Tags: tags,
		Summary: "Connect the waiting device to this account: Allow, or the code a device without a browser shows"}, MemberFresh,
		func(ctx context.Context, in *grantConnectInput) (*grantConnectOutput, error) {
			d, err := s.auth.DecideGrant(ctx, in.Grant, principal(ctx).User.ID, true, in.Body.Code)
			if err != nil {
				return nil, err
			}
			out := &grantConnectOutput{}
			out.Body.Device = d.Info()
			return out, nil
		})

	register(s, huma.Operation{OperationID: "device-grant-cancel", Method: http.MethodPost, Path: "/security/device-grants/{grant}/cancel", Tags: tags,
		Summary: "Refuse the waiting device", DefaultStatus: http.StatusNoContent}, Member,
		func(ctx context.Context, in *grantPath) (*empty, error) {
			_, err := s.auth.DecideGrant(ctx, in.Grant, principal(ctx).User.ID, false, nil)
			return &empty{}, err
		})
}
