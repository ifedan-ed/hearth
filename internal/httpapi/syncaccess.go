package httpapi

import (
	"context"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/fault"
	"hearth/internal/users"
)

// Who may call the sync API (docs/sync-api.md 1.2, 1.3, 3), decided here
// and only here, as every other access rule is decided in access.go.
//
// The sync API takes three credentials and never a cookie:
//
//	Authorization: Bearer hsd_...      a sync token: bound to one device
//	Authorization: Bearer <app token>  the phone app's session
//	Authorization: Basic user:app-pw   an app password
//
// The last two are not bound to a device, so those requests name the
// device they speak for (X-Hearth-Device), which must have been made by
// that same credential. A request that carries only a browser's cookie is
// 401: nothing a web page can make a browser send reaches this API.
//
// A sync token opens nothing else but WebDAV of the person's files
// (internal/webdav) and the event stream (Access.syncScope): every other
// operation answers it 403 forbidden (requestSession).

// SyncAPIVersion is the one contract version this server speaks.
const SyncAPIVersion = 1

// The sync API's access levels.
var (
	// SyncOpen: no sign-in, but the sync API's rules (version header,
	// instance header): starting a grant, collecting its token. Hello
	// takes no version header at all (syncHello).
	SyncOpen  = Access{name: "sync-open", level: levelSyncOpen}
	syncHello = Access{name: "sync-hello", level: levelSyncOpen, hello: true}
	// Sync: a sync credential and the device it speaks for.
	Sync = Access{name: "sync", level: levelSync}
	// SyncRegister: a phone app's session or an app password registering
	// the device it speaks for (no X-Hearth-Device yet; a sync token
	// cannot: its device came from the grant).
	SyncRegister = Access{name: "sync-register", level: levelSync, register: true}
)

// syncKey holds the device a sync request speaks for.
type syncKey struct{}

// syncDevice is the request's device; every Sync operation has one.
func syncDevice(ctx context.Context) auth.SyncDevice {
	d, _ := ctx.Value(syncKey{}).(auth.SyncDevice)
	return d
}

// Refusals of the sync API's own rules (14.1).
var (
	errSyncAPIRequired = fault.New(400, "sync_api_required", "Send X-Hearth-Sync-Api")
	errSyncAPIVersion  = fault.New(400, "sync_api_unsupported", "This server does not speak that version of the sync API").
				With(map[string]int{"min": SyncAPIVersion, "max": SyncAPIVersion})
	errDeviceRequired = fault.New(400, "device_required", "Send X-Hearth-Device")
	errLengthRequired = fault.New(411, "length_required", "Send Content-Length")
	errDraining       = &fault.Error{Status: 503, Code: "draining", Message: "This server is stopping; try again", RetryAfter: time.Second}
	errSyncToken      = fault.New(403, "forbidden", "A sync token does not open this")
)

// syncAccess decides a sync API request, after the instance header is
// set: the version, the body's length, then who is asking.
func (s *Server) syncAccess(ctx huma.Context, a Access, next func(huma.Context)) {
	if err := s.syncCommon(ctx, a); err != nil {
		s.writeErr(ctx, err)
		return
	}
	if a.level == levelSyncOpen {
		next(ctx)
		return
	}
	p, d, err := s.syncPrincipal(ctx, a)
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	c := withPrincipal(ctx.Context(), p)
	c = context.WithValue(c, syncKey{}, d)
	next(huma.WithContext(ctx, c))
}

// syncCommon is what every sync request obeys before anyone is asked
// for: X-Hearth-Instance on the answer (1.9), a draining server's 503,
// the version header (1.2) and a known body length (1.1).
func (s *Server) syncCommon(ctx huma.Context, a Access) error {
	id, err := s.instance(ctx.Context())
	if err != nil {
		return err
	}
	ctx.SetHeader("X-Hearth-Instance", id)
	if s.draining != nil && s.draining() {
		return errDraining
	}
	if !a.hello {
		switch v := ctx.Header("X-Hearth-Sync-Api"); v {
		case "":
			return errSyncAPIRequired
		case "1":
		default:
			return errSyncAPIVersion
		}
	}
	if r, _ := humago.Unwrap(ctx); r.ContentLength < 0 {
		// Chunked transfer encoding (HTTP/1.1), or an HTTP/2 body of no
		// announced length.
		return errLengthRequired
	}
	return nil
}

// instance is the instance's id, read once (it never changes while the
// server runs: a restored database keeps it).
func (s *Server) instance(ctx context.Context) (string, error) {
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	if s.instanceID == "" {
		id, err := s.auth.InstanceID(ctx)
		if err != nil {
			return "", err
		}
		s.instanceID = id
	}
	return s.instanceID, nil
}

// syncPrincipal resolves the credential of a Sync request and its device.
func (s *Server) syncPrincipal(ctx huma.Context, a Access) (*Principal, auth.SyncDevice, error) {
	c := clientOf(ctx.Context())
	authz := ctx.Header("Authorization")
	device := ctx.Header("X-Hearth-Device")
	if token, ok := strings.CutPrefix(authz, "Bearer "); ok && auth.IsSyncToken(token) {
		if a.register {
			return nil, auth.SyncDevice{}, errSyncToken
		}
		row, d, err := s.auth.SyncTokenUser(ctx.Context(), c, token)
		if err != nil {
			return nil, auth.SyncDevice{}, err
		}
		return &Principal{User: row, SyncDevice: &d}, d, nil
	}
	var p *Principal
	var kind string
	switch {
	case strings.HasPrefix(authz, "Bearer "):
		sess, err := s.auth.Sessions().GetApp(ctx.Context(), strings.TrimPrefix(authz, "Bearer "))
		if err != nil {
			return nil, auth.SyncDevice{}, err
		}
		if sess == nil || sess.State != session.Full {
			return nil, auth.SyncDevice{}, fault.Unauthorized
		}
		row, err := s.users.Row(ctx.Context(), sess.UserID)
		if err != nil {
			return nil, auth.SyncDevice{}, err
		}
		if row == nil {
			return nil, auth.SyncDevice{}, fault.Unauthorized
		}
		if row.DisabledAt != nil {
			return nil, auth.SyncDevice{}, auth.ErrAccountDisabled
		}
		p, kind = &Principal{User: *row, Session: sess}, auth.DeviceApp
	case strings.HasPrefix(authz, "Basic "):
		r, _ := humago.Unwrap(ctx)
		user, secret, ok := r.BasicAuth()
		if !ok {
			return nil, auth.SyncDevice{}, fault.Unauthorized
		}
		row, apID, err := s.auth.AppPasswordUser(ctx.Context(), c, user, secret, auth.UseFiles)
		if err != nil {
			return nil, auth.SyncDevice{}, err
		}
		p, kind = &Principal{User: row, AppPasswordID: apID}, auth.DevicePassword
	default:
		// No credential, or only a browser's cookie.
		return nil, auth.SyncDevice{}, fault.Unauthorized
	}
	if p.User.Kind == users.KindGuest {
		// Registering a device, or naming one: a guest is refused before
		// either (auth refuses a guest's token and device itself too).
		return nil, auth.SyncDevice{}, auth.ErrGuestSync
	}
	if a.register {
		return p, auth.SyncDevice{}, nil
	}
	if device == "" {
		return nil, auth.SyncDevice{}, errDeviceRequired
	}
	sessID := ""
	if p.Session != nil {
		sessID = p.Session.ID
	}
	d, err := s.auth.SyncDeviceFor(ctx.Context(), c, p.User.ID, device, kind, p.AppPasswordID, sessID)
	if err != nil {
		return nil, auth.SyncDevice{}, err
	}
	p.SyncDevice = &d
	return p, d, nil
}

// syncTokenPrincipal is a sync token on an operation outside the sync API
// that a token may open (the event stream: Access.syncScope).
func (s *Server) syncTokenPrincipal(ctx huma.Context, token string) (*Principal, error) {
	row, d, err := s.auth.SyncTokenUser(ctx.Context(), clientOf(ctx.Context()), token)
	if err != nil {
		return nil, err
	}
	return &Principal{User: row, SyncDevice: &d}, nil
}
