package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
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
// revokes it with the other two operations. Web Settings makes the same
// profile from a signed-in browser whose password was confirmed recently
// (dav-profile-mailboxes, dav-profile): the same contents, the same
// one-time link and the same tie to its app password, so revoking that
// password in App passwords ends it as it does from the app.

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

// davProfileInput is the device and the Hearth Mail mailboxes chosen for
// the profile (native-dav-profile-mailboxes lists those offered).
type davProfileInput struct {
	Body struct {
		Device    string  `json:"device" minLength:"1" maxLength:"40" doc:"The device's name, shown in the app password's name: Contacts and calendars (<device>)"`
		Mailboxes []int64 `json:"mailboxes,omitempty" maxItems:"20" doc:"Mail account ids from native-dav-profile-mailboxes, each an Exchange account in the profile"`
	}
}

type davProfileMailboxesOutput struct {
	Body struct {
		Mailboxes []mailprov.ProfileMailbox `json:"mailboxes" doc:"The person's Hearth Mail mailboxes the profile may carry; empty when mail in profiles is off"`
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

// davProfileDownloadOutput is the profile, or for a link that opens
// nothing the expired page (Status 404).
type davProfileDownloadOutput struct {
	Status             int
	ContentType        string `header:"Content-Type"`
	CSP                string `header:"Content-Security-Policy"`
	ContentDisposition string `header:"Content-Disposition"`
	CacheControl       string `header:"Cache-Control"`
	Body               []byte
}

type davAccountOutput struct {
	Body struct {
		ID          int64         `json:"id"`
		Name        string        `json:"name"`
		CreatedAt   time.Time     `json:"createdAt"`
		LastUsedAt  *time.Time    `json:"lastUsedAt" nullable:"true" doc:"When a client last used it; null: never"`
		LastRefusal *auth.Refusal `json:"lastRefusal,omitempty" doc:"The last time in the last day a client sent this password and was refused, and why; absent: none. A right password is never held back by a wait, so there is no wait to show"`
	}
}

// davProfileExpired is what Safari shows for a profile link that opens
// nothing (used, expired, revoked or never made): a page that says what to
// do, not the API's JSON. It says nothing about which of those it was.
const davProfileExpired = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>Link expired</title>
<style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;
font:16px/1.5 -apple-system,system-ui,"Segoe UI",sans-serif;background:#f5f5f5;color:#242424}
main{max-width:22rem;margin:1rem;padding:2rem;border:1px solid #e0e0e0;border-radius:12px;background:#fff;text-align:center}
h1{font-size:1.25rem;margin:0 0 .5rem}p{margin:0;color:#616161}
@media (prefers-color-scheme:dark){body{background:#141414;color:#fff}main{background:#1f1f1f;border-color:#3d3d3d}p{color:#adadad}}
</style></head>
<body><main><h1>This link has expired</h1><p>Make a new profile in Hearth.</p></main></body></html>
`

// davProfileNotSigned is what Safari shows when the signer is set up but
// did not sign the profile (it refused it or did not answer): the reason
// is in Hearth's log for the admins, not on the page. It is the expired
// page with its title and words changed; mustReplace stops the server at
// start if those words ever drift apart, rather than show "expired".
var davProfileNotSigned = mustReplace(mustReplace(davProfileExpired,
	"<title>Link expired</title>", "<title>Not signed</title>"),
	"<h1>This link has expired</h1><p>Make a new profile in Hearth.</p>",
	"<h1>The profile could not be signed</h1><p>Ask your administrator, then make a new profile.</p>")

// mustReplace is s with old replaced once by new; old must be there.
func mustReplace(s, old, new string) string {
	if !strings.Contains(s, old) {
		panic("davaccounts: page text not found: " + old)
	}
	return strings.Replace(s, old, new, 1)
}

// davProfileNotSignedPage answers a download whose profile the signer did
// not sign.
func davProfileNotSignedPage() *davProfileDownloadOutput {
	return &davProfileDownloadOutput{Status: http.StatusBadGateway, ContentType: "text/html; charset=utf-8",
		CSP: "default-src 'none'; style-src 'unsafe-inline'", CacheControl: "no-store", Body: []byte(davProfileNotSigned)}
}

// davProfileExpiredPage answers a link that opens nothing.
func davProfileExpiredPage() *davProfileDownloadOutput {
	return &davProfileDownloadOutput{Status: http.StatusNotFound, ContentType: "text/html; charset=utf-8",
		CSP: "default-src 'none'; style-src 'unsafe-inline'", CacheControl: "no-store", Body: []byte(davProfileExpired)}
}

// davAccount makes the app password for the device's system accounts:
// Files and DAV for Android's account, and for a profile whatever its
// chosen mailboxes need (mailprov.ProfileScope).
func (s *Server) davAccount(ctx context.Context, device, scope string) (auth.AppPassword, string, error) {
	if scope == auth.ScopeDAV && s.switches.Off(ctx, "calendar") {
		// Nothing left for the password to open.
		if err := s.switches.Refuse(ctx, "contacts"); err != nil {
			return auth.AppPassword{}, "", err
		}
	}
	return s.auth.CreateAppPassword(ctx, principal(ctx).User.ID, auth.DavAccountName(device), scope)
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

// davProfileMailboxes is the Hearth Mail mailboxes the caller's profile
// may carry, every one ticked up to the profile's limit
// (mailprov.ProfileMailboxes); never null.
func (s *Server) davProfileMailboxes(ctx context.Context) (*davProfileMailboxesOutput, error) {
	out := &davProfileMailboxesOutput{}
	list, err := s.mailprov.ProfileMailboxes(ctx, muser(principal(ctx)))
	if out.Body.Mailboxes = list; list == nil {
		out.Body.Mailboxes = []mailprov.ProfileMailbox{}
	}
	return out, err
}

// davProfile makes the profile's app password and its one-time link, for
// the native app and web Settings alike: one place, so both carry the
// same contents and the same revoke tie. A chosen mailbox that is not
// offered refuses the whole profile (422).
func (s *Server) davProfile(ctx context.Context, in *davProfileInput) (*davProfileOutput, error) {
	// A native mailbox that signs in with Hearth's password makes the
	// profile's password a Mail one (the rule: mailprov profilemail.go);
	// a chosen mailbox that is not offered refuses the whole profile.
	scope, err := s.mailprov.ProfileScope(ctx, muser(principal(ctx)), in.Body.Mailboxes)
	if errors.Is(err, mailprov.ErrNotOffered) {
		return nil, fault.Invalid("mailboxes", "That mailbox cannot go into the profile")
	}
	if err != nil {
		return nil, err
	}
	ap, secret, err := s.davAccount(ctx, in.Body.Device, scope)
	if err != nil {
		return nil, err
	}
	token, err := s.auth.DavProfileLink(ctx, principal(ctx).Session, ap.ID, secret, in.Body.Mailboxes)
	if err != nil {
		return nil, err
	}
	out := &davProfileOutput{}
	out.Body.ID, out.Body.ExpiresIn = ap.ID, int(auth.DavProfileTTL.Seconds())
	out.Body.URL = s.cfg.Origin() + Prefix + "/native/dav-profile/" + token
	return out, nil
}

func (s *Server) registerDavAccounts() {
	tags := []string{"Native apps"}
	const appOnly = " Only the native app's own session (Bearer, signed in with X-Hearth-Client: app); a browser or an app password gets 403 app_only."

	register(s, huma.Operation{OperationID: "native-dav-account-create", Method: http.MethodPost, Path: "/native/dav-accounts", Tags: tags,
		DefaultStatus: http.StatusCreated, Summary: "An app password for the system's contacts and calendars (Android)",
		Description: "Makes an app password named \"Contacts and calendars (<device>)\" and answers it once, with the user name and the DAV root, " +
			"for a system account whose sync adapters speak CardDAV and CalDAV." + appOnly}, AppSession,
		func(ctx context.Context, in *davDeviceInput) (*davAccountCreateOutput, error) {
			ap, secret, err := s.davAccount(ctx, in.Body.Device, auth.ScopeDAV)
			if err != nil {
				return nil, err
			}
			out := &davAccountCreateOutput{}
			out.Body.ID, out.Body.LoginName, out.Body.Password = ap.ID, principal(ctx).User.Username, secret
			out.Body.DavURL = s.cfg.Origin() + davPath
			return out, nil
		})

	register(s, huma.Operation{OperationID: "native-dav-profile-mailboxes", Method: http.MethodGet, Path: "/native/dav-profile/mailboxes", Tags: tags,
		Summary: "The Hearth Mail mailboxes a profile may carry",
		Description: "The person's mailboxes on Hearth Mail linked in their web Mail (their own first; the first 20 chosen, the rest offered unchosen), to choose from before native-dav-profile; " +
			"other mailboxes (Gmail and the like) are never offered. Empty when an admin switched mail in profiles off." + appOnly}, AppSession,
		func(ctx context.Context, _ *empty) (*davProfileMailboxesOutput, error) {
			return s.davProfileMailboxes(ctx)
		})
	register(s, huma.Operation{OperationID: "native-dav-profile", Method: http.MethodPost, Path: "/native/dav-profile", Tags: tags,
		DefaultStatus: http.StatusCreated, Summary: "A one-time link to a contacts and calendars profile (iPhone, iPad, Mac)",
		Description: "Makes an app password as native-dav-account-create does and a link that downloads, once and within expiresIn seconds, " +
			"an Apple configuration profile with a CardDAV and a CalDAV account using it, and an Exchange ActiveSync account for each chosen " +
			"Hearth Mail mailbox. The person's own (native) mailbox signs in with the same app password, then made with the mail scope, " +
			"when Hearth's mail channel is configured and Hearth Mail checks that mailbox's domain with Hearth only (hearthAuthOnly); " +
			"otherwise, and for any other mailbox, the mailbox gets an app password of its own made at download. " +
			"A mailbox that signs in with the profile's app password carries calendars, contacts and reminders as well, and then the profile " +
			"has no CardDAV or CalDAV account. The profile's identifier is the same for every download, " +
			"so installing a new one replaces the old. 422 when a chosen mailbox is not offered." + appOnly}, AppSession,
		func(ctx context.Context, in *davProfileInput) (*davProfileOutput, error) {
			return s.davProfile(ctx, in)
		})

	register(s, huma.Operation{OperationID: "native-dav-profile-download", Method: http.MethodGet, Path: "/native/dav-profile/{token}", Tags: tags,
		Summary: "The contacts and calendars profile (opened by Safari or the Mac app)",
		Description: "A good token answers the profile (application/x-apple-aspen-config, an attachment, never cached) and is spent. " +
			"A token that is unknown, used or expired, or whose app password was revoked, answers 404 with a short page for the browser " +
			"(This link has expired) and no detail. " +
			"Signed (CMS signed-data, the same media type) when the profile signer signs now (Administration, Profile signing); unsigned when no signer " +
			"is set up or it signs nothing now. When the signer refuses the profile or does not answer, 502 with a short page (The profile could not be signed), " +
			"the link spent and its app password revoked; it is never served unsigned then.",
		Responses: map[string]*huma.Response{"200": {Description: "The profile", Content: map[string]*huma.MediaType{mobileconfig.MediaType: {}}}}}, Public,
		func(ctx context.Context, in *davProfileDownloadInput) (*davProfileDownloadOutput, error) {
			var ap auth.AppPassword
			p, err := s.auth.TakeDavProfile(ctx, clientOf(ctx), in.Token, func(uid, apID int64) (bool, error) {
				var err error
				ap, err = s.auth.GetAppPassword(ctx, uid, apID)
				if errors.Is(err, fault.NotFound) {
					return false, nil
				}
				return err == nil, err
			})
			if errors.Is(err, fault.NotFound) {
				return davProfileExpiredPage(), nil
			}
			if err != nil {
				return nil, err
			}
			// This link was spent. If we cannot issue the profile, revoke
			// only the password made for it. This also schedules removal
			// of any mailbox passwords already attached to this profile.
			issued := false
			defer func() {
				if issued {
					return
				}
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if err := s.auth.RevokeAppPassword(cleanup, p.UserID, p.AppPasswordID); err != nil && !errors.Is(err, fault.NotFound) {
					s.log.ErrorContext(cleanup, "dav profile: revoking the unused profile's app password", "err", err)
				}
			}()
			u, err := s.users.Get(ctx, p.UserID)
			if errors.Is(err, fault.NotFound) || (err == nil && u.Disabled) {
				return davProfileExpiredPage(), nil
			}
			if err != nil {
				return nil, err
			}
			name, err := s.instanceName(ctx)
			if err != nil {
				return nil, err
			}
			// The native mailbox carries the profile's own password; the
			// others' passwords are made now, when the profile is written,
			// and tied to it (internal/mailprov).
			device := strings.TrimSuffix(strings.TrimPrefix(ap.Name, auth.DavAccountPrefix+" ("), ")")
			boxes, err := s.mailprov.DeviceMailboxes(ctx, mailUser(u.ID, u.Username, u.Email, u.DisplayName, u.Kind),
				mailprov.ProfilePassword{ID: p.AppPasswordID, Scope: ap.Scope, Secret: p.Secret}, p.Mailboxes, device)
			if err != nil {
				s.log.WarnContext(ctx, "dav profile: the mailboxes' passwords were not made", "err", err)
				return davProfileExpiredPage(), nil
			}
			mail := make([]mobileconfig.Exchange, len(boxes))
			for i, b := range boxes {
				mail[i] = mobileconfig.Exchange{Host: b.Host, Email: b.Address, Password: b.Password, Hearth: b.Hearth}
			}
			body, err := mobileconfig.DAV(mobileconfig.DAVProfile{Origin: s.cfg.PublicURL, Name: name, Username: u.Username, Password: p.Secret,
				Mail: mail, NoContacts: s.switches.Off(ctx, "contacts"), NoCalendars: s.switches.Off(ctx, "calendar")})
			if err != nil {
				return nil, err
			}
			signed, err := s.signProfile(ctx, body)
			if err != nil {
				return davProfileNotSignedPage(), nil
			}
			issued = true
			return &davProfileDownloadOutput{Status: http.StatusOK, ContentType: mobileconfig.MediaType, ContentDisposition: `attachment; filename="` + davProfileFile + `"`,
				CacheControl: "no-store", Body: signed}, nil
		})

	register(s, huma.Operation{OperationID: "native-dav-account", Method: http.MethodGet, Path: "/native/dav-accounts/{id}", Tags: tags,
		Summary: "One of the person's app passwords, as Settings shows it",
		Description: "404 not_found when it is gone (revoked on the web, say). lastRefusal: the last refusal of this password in the last day " +
			"(reason not_here: sent for a mailbox or a use it does not open, such as a mailbox moved to someone else; disabled: the account is disabled), " +
			"for the Contacts and Calendar screen to say why a profile does not sign in." + appOnly}, AppSession,
		func(ctx context.Context, in *idPath) (*davAccountOutput, error) {
			ap, err := s.auth.GetAppPassword(ctx, principal(ctx).User.ID, in.ID)
			if err != nil {
				return nil, err
			}
			refusal, err := s.auth.LastRefusal(ctx, ap.ID)
			if err != nil {
				return nil, err
			}
			out := &davAccountOutput{}
			out.Body.ID, out.Body.Name, out.Body.CreatedAt, out.Body.LastUsedAt = ap.ID, ap.Name, ap.CreatedAt, ap.LastUsedAt
			out.Body.LastRefusal = refusal
			return out, nil
		})

	register(s, huma.Operation{OperationID: "native-dav-account-revoke", Method: http.MethodDelete, Path: "/native/dav-accounts/{id}", Tags: tags,
		DefaultStatus: http.StatusNoContent, Summary: "Revoke one of the person's app passwords",
		Description: "The caller's own only (404 otherwise)." + appOnly}, AppSession,
		func(ctx context.Context, in *idPath) (*empty, error) {
			// Its profile's mailbox passwords stop now, not at the next sweep
			// (mailprov.EndSignins, through auth.OnMailSigninsEnd).
			if err := s.auth.RevokeAppPassword(ctx, principal(ctx).User.ID, in.ID); err != nil {
				return nil, err
			}
			return &empty{}, nil
		})

	// Web Settings, App passwords: the same profile from a browser (Safari
	// on the phone opens the link and offers to install it). Reading what
	// may go in is a signed-in browser's; making one hands out a password,
	// so it needs a recent password confirmation, as making an app
	// password does.
	wtags := []string{"Settings"}
	register(s, huma.Operation{OperationID: "dav-profile-mailboxes", Method: http.MethodGet, Path: "/me/dav-profile/mailboxes", Tags: wtags,
		Summary:     "The Hearth Mail mailboxes a phone profile may carry",
		Description: "As native-dav-profile-mailboxes, for a signed-in browser."}, Browser,
		func(ctx context.Context, _ *empty) (*davProfileMailboxesOutput, error) {
			return s.davProfileMailboxes(ctx)
		})
	register(s, huma.Operation{OperationID: "dav-profile", Method: http.MethodPost, Path: "/me/dav-profile", Tags: wtags,
		DefaultStatus: http.StatusCreated, Summary: "A one-time link to a phone profile: contacts, calendars and the chosen mailboxes",
		Description: "As native-dav-profile, for a signed-in browser whose password was confirmed recently (403 confirm_required otherwise). " +
			"The link (native-dav-profile-download) works once, within expiresIn seconds."}, Fresh,
		func(ctx context.Context, in *davProfileInput) (*davProfileOutput, error) {
			return s.davProfile(ctx, in)
		})
}
