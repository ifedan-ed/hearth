package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
	"hearth/internal/fault"
	"hearth/internal/mobileconfig"
)

// The phone's own contacts, calendars and tasks from the native app. The
// app sets up the system's accounts against Hearth's CardDAV and CalDAV
// (internal/caldav) with an app password made for them here, from the
// app's own session, never the person's password: on Android a system
// account whose sync adapters speak DAV (native-dav-account-create
// answers the password itself), on Apple's systems a configuration
// profile downloaded once from a one-time link (native-dav-profile, then
// native-dav-profile-download), signed by the profile signer when there
// is one (profilesigning.go). The app reads the password's state and
// revokes it with the other two operations.

// davPath is where Hearth's DAV tree is served (internal/caldav).
const davPath = "/remote.php/dav/"

// davProfileFile is the name the profile downloads as.
const davProfileFile = "Hearth.mobileconfig"

type davDeviceInput struct {
	Body struct {
		Device string `json:"device" minLength:"1" maxLength:"40" doc:"The device's name, shown in the app password's name: Contacts and calendars (<device>)"`
	}
}

type davAccountCreateOutput struct {
	Body struct {
		ID        int64  `json:"id" doc:"The app password's id (native-dav-account, native-dav-account-revoke)"`
		LoginName string `json:"loginName" doc:"The account's user name for DAV"`
		Password  string `json:"password" doc:"The app password's secret, shown this once"`
		DavURL    string `json:"davUrl" doc:"The DAV root, absolute: the public origin and /remote.php/dav/"`
	}
}

type davProfileOutput struct {
	Body struct {
		ID        int64  `json:"id" doc:"The app password's id the profile carries"`
		URL       string `json:"url" doc:"The profile's one-time download address (native-dav-profile-download), absolute"`
		ExpiresIn int    `json:"expiresIn" doc:"Seconds the address waits to be opened"`
	}
}

type davProfileDownloadInput struct {
	Token string `path:"token" maxLength:"64" doc:"The one-time token from native-dav-profile"`
}

type davProfileDownloadOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	CacheControl       string `header:"Cache-Control"`
	Body               []byte
}

type davAccountOutput struct {
	Body struct {
		ID         int64      `json:"id"`
		Name       string     `json:"name"`
		CreatedAt  time.Time  `json:"createdAt"`
		LastUsedAt *time.Time `json:"lastUsedAt" nullable:"true" doc:"When a client last used it; null: never"`
	}
}

// davAccount makes the app password for the device's system accounts.
func (s *Server) davAccount(ctx context.Context, device string) (auth.AppPassword, string, error) {
	return s.auth.CreateAppPassword(ctx, principal(ctx).User.ID, auth.DavAccountName(device))
}

// instanceName is the instance's name as /me reports it (theming), the
// profile's display name and the accounts' description.
func (s *Server) instanceName(ctx context.Context) (string, error) {
	if s.theming == nil {
		return "", errors.New("theming is not wired")
	}
	in, err := s.theming.Instance(ctx)
	return in.Name, err
}

func (s *Server) registerDavAccounts() {
	tags := []string{"Native apps"}
	const appOnly = " Only the native app's own session (Bearer, signed in with X-Hearth-Client: app); a browser or an app password gets 403 app_only."

	register(s, huma.Operation{OperationID: "native-dav-account-create", Method: http.MethodPost, Path: "/native/dav-accounts", Tags: tags,
		DefaultStatus: http.StatusCreated, Summary: "An app password for the system's contacts and calendars (Android)",
		Description: "Makes an app password named \"Contacts and calendars (<device>)\" and answers it once, with the user name and the DAV root, " +
			"for a system account whose sync adapters speak CardDAV and CalDAV." + appOnly}, AppSession,
		func(ctx context.Context, in *davDeviceInput) (*davAccountCreateOutput, error) {
			ap, secret, err := s.davAccount(ctx, in.Body.Device)
			if err != nil {
				return nil, err
			}
			out := &davAccountCreateOutput{}
			out.Body.ID, out.Body.LoginName, out.Body.Password = ap.ID, principal(ctx).User.Username, secret
			out.Body.DavURL = s.cfg.Origin() + davPath
			return out, nil
		})

	register(s, huma.Operation{OperationID: "native-dav-profile", Method: http.MethodPost, Path: "/native/dav-profile", Tags: tags,
		DefaultStatus: http.StatusCreated, Summary: "A one-time link to a contacts and calendars profile (iPhone, iPad, Mac)",
		Description: "Makes an app password as native-dav-account-create does and a link that downloads, once and within expiresIn seconds, " +
			"an Apple configuration profile with a CardDAV and a CalDAV account using it." + appOnly}, AppSession,
		func(ctx context.Context, in *davDeviceInput) (*davProfileOutput, error) {
			ap, secret, err := s.davAccount(ctx, in.Body.Device)
			if err != nil {
				return nil, err
			}
			token, err := s.auth.DavProfileLink(ctx, principal(ctx).Session, ap.ID, secret)
			if err != nil {
				return nil, err
			}
			out := &davProfileOutput{}
			out.Body.ID, out.Body.ExpiresIn = ap.ID, int(auth.DavProfileTTL.Seconds())
			out.Body.URL = s.cfg.Origin() + Prefix + "/native/dav-profile/" + token
			return out, nil
		})

	register(s, huma.Operation{OperationID: "native-dav-profile-download", Method: http.MethodGet, Path: "/native/dav-profile/{token}", Tags: tags,
		Summary: "The contacts and calendars profile (opened by Safari or the Mac app)",
		Description: "A good token answers the profile (application/x-apple-aspen-config, an attachment, never cached) and is spent. " +
			"A token that is unknown, used or expired, or whose app password was revoked, answers 404 with no detail. " +
			"Signed (CMS signed-data, the same media type) when the profile signer signs now (Administration, Profile signing); unsigned otherwise.",
		Responses: map[string]*huma.Response{"200": {Description: "The profile", Content: map[string]*huma.MediaType{mobileconfig.MediaType: {}}}}}, Public,
		func(ctx context.Context, in *davProfileDownloadInput) (*davProfileDownloadOutput, error) {
			p, err := s.auth.TakeDavProfile(ctx, clientOf(ctx), in.Token, func(uid, apID int64) (bool, error) {
				_, err := s.auth.GetAppPassword(ctx, uid, apID)
				if errors.Is(err, fault.NotFound) {
					return false, nil
				}
				return err == nil, err
			})
			if err != nil {
				return nil, err
			}
			u, err := s.users.Get(ctx, p.UserID)
			if errors.Is(err, fault.NotFound) || (err == nil && u.Disabled) {
				return nil, fault.NotFound
			}
			if err != nil {
				return nil, err
			}
			name, err := s.instanceName(ctx)
			if err != nil {
				return nil, err
			}
			body, err := mobileconfig.DAV(mobileconfig.DAVProfile{Origin: s.cfg.PublicURL, Name: name, Username: u.Username, Password: p.Secret, AppPasswordID: p.AppPasswordID})
			if err != nil {
				return nil, err
			}
			return &davProfileDownloadOutput{ContentType: mobileconfig.MediaType, ContentDisposition: `attachment; filename="` + davProfileFile + `"`,
				CacheControl: "no-store", Body: s.signProfile(ctx, body)}, nil
		})

	register(s, huma.Operation{OperationID: "native-dav-account", Method: http.MethodGet, Path: "/native/dav-accounts/{id}", Tags: tags,
		Summary:     "One of the person's app passwords, as Settings shows it",
		Description: "404 not_found when it is gone (revoked on the web, say)." + appOnly}, AppSession,
		func(ctx context.Context, in *idPath) (*davAccountOutput, error) {
			ap, err := s.auth.GetAppPassword(ctx, principal(ctx).User.ID, in.ID)
			if err != nil {
				return nil, err
			}
			out := &davAccountOutput{}
			out.Body.ID, out.Body.Name, out.Body.CreatedAt, out.Body.LastUsedAt = ap.ID, ap.Name, ap.CreatedAt, ap.LastUsedAt
			return out, nil
		})

	register(s, huma.Operation{OperationID: "native-dav-account-revoke", Method: http.MethodDelete, Path: "/native/dav-accounts/{id}", Tags: tags,
		DefaultStatus: http.StatusNoContent, Summary: "Revoke one of the person's app passwords",
		Description: "The caller's own only (404 otherwise)." + appOnly}, AppSession,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.auth.RevokeAppPassword(ctx, principal(ctx).User.ID, in.ID)
		})
}
