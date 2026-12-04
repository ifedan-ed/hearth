package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-webauthn/webauthn/protocol"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/notifications"
	"hearth/internal/users"
)

func actor(p *Principal) audit.Actor { return audit.Actor{ID: p.User.ID, Name: p.User.Username} }

type userOutput struct{ Body users.User }

type profileInput struct {
	Body struct {
		DisplayName string `json:"displayName,omitempty" maxLength:"128"`
		Email       string `json:"email,omitempty" maxLength:"254" doc:"The address one has, none to take it away, or a new one: that one is not set but mailed a code (pendingEmail in the answer)"`
	}
}

// profileOutput is the account after one's own edit, and the new address
// that waits for its mailed code, when one was typed.
type profileOutput struct{ Body OwnProfile }

// OwnProfile is the account, with the address that is not its own yet.
type OwnProfile struct {
	users.User
	PendingEmail string `json:"pendingEmail,omitempty" doc:"A new address that was mailed a code: it becomes the account's with POST /me/email/confirm"`
}

type emailConfirmInput struct {
	Body struct {
		Code string `json:"code" minLength:"6" maxLength:"16" doc:"The six-digit code mailed to the new address"`
	}
}

type changePasswordInput struct {
	Body struct {
		Current string `json:"current" maxLength:"1024"`
		New     string `json:"new" maxLength:"1024"`
	}
}

// Security is the security settings screen's data in one answer.
type Security struct {
	TOTP         bool                  `json:"totp"`
	Passkeys     []auth.Passkey        `json:"passkeys"`
	BackupCodes  auth.BackupCodeStatus `json:"backupCodes"`
	AppPasswords []auth.AppPassword    `json:"appPasswords"`
	Sessions     []auth.SessionInfo    `json:"sessions"`
}

type securityOutput struct{ Body Security }

type totpSetupOutput struct{ Body auth.TOTPSetup }

type codesOutput struct {
	Body struct {
		Codes []string `json:"codes"`
	}
}

type nameInput struct {
	Body struct {
		Name string `json:"name" maxLength:"64"`
	}
}

type idPath struct {
	ID int64 `path:"id"`
}

type renameInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name string `json:"name" maxLength:"64"`
	}
}

type passkeyFinishInput struct {
	Name string `query:"name" maxLength:"64"`
	Body map[string]any
}

type passkeyOutput struct{ Body auth.Passkey }

type creationOutput struct {
	Body *protocol.CredentialCreation
}

type newAppPasswordOutput struct {
	Body struct {
		AppPassword auth.AppPassword `json:"appPassword"`
		// LoginName is the username to type with it on the device.
		LoginName string `json:"loginName"`
		Secret    string `json:"secret"`
	}
}

type sessionPath struct {
	ID string `path:"id" maxLength:"64"`
}

type notificationsOutput struct {
	Body struct {
		Items  []notifications.Notification `json:"items"`
		Unread int64                        `json:"unread"`
	}
}

type markReadInput struct {
	Body struct {
		// ID 0 marks every notification read.
		ID int64 `json:"id,omitempty"`
	}
}

func (s *Server) security(ctx context.Context, p *Principal) (*securityOutput, error) {
	var out securityOutput
	var err error
	uid := p.User.ID
	out.Body.TOTP = p.User.TotpEnabledAt != nil
	if out.Body.Passkeys, err = s.auth.ListPasskeys(ctx, uid); err != nil {
		return nil, err
	}
	if out.Body.BackupCodes, err = s.auth.BackupCodes(ctx, uid); err != nil {
		return nil, err
	}
	if out.Body.AppPasswords, err = s.auth.ListAppPasswords(ctx, uid); err != nil {
		return nil, err
	}
	if out.Body.Sessions, err = s.auth.ListSessions(ctx, p.Session); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Server) registerSettings() {
	tags := []string{"Settings"}
	register(s, huma.Operation{OperationID: "update-profile", Method: http.MethodPatch, Path: "/me/profile", Tags: tags,
		Summary: "Change one's display name and email",
		Description: "The display name is saved at once. A new address is never saved here: a six-digit code is mailed to it (ten minutes, once), " +
			"the answer names it as pendingEmail, and POST /me/email/confirm with the code makes it the account's. " +
			"Guests cannot change their address (403 guest_address); an address of another account is 409 email_taken; " +
			"503 mail_off when the server sends no mail."}, Browser,
		func(ctx context.Context, in *profileInput) (*profileOutput, error) {
			p := principal(ctx)
			// The address is judged, and its code mailed, before the name
			// is saved: a refusal changes nothing.
			edit, err := s.users.OwnAddressEdit(ctx, p.User.ID, in.Body.Email)
			if err != nil {
				return nil, err
			}
			if edit.Confirm != "" {
				if err := s.auth.BeginEmailChange(ctx, p.Session, edit.Confirm); err != nil {
					return nil, err
				}
			}
			u, err := s.users.UpdateOwnProfile(ctx, p.User.ID, in.Body.DisplayName, edit.Clear)
			if err != nil {
				return nil, err
			}
			out := &profileOutput{}
			out.Body.User, out.Body.PendingEmail = u, edit.Confirm
			return out, nil
		})

	// MemberFresh: an address is an identity (a share with an address,
	// an invitation, a certificate), so the session that takes a new one
	// has confirmed its password lately, and is no guest's.
	register(s, huma.Operation{OperationID: "confirm-email", Method: http.MethodPost, Path: "/me/email/confirm", Tags: tags,
		Summary:     "Make the new address one's own with the code mailed to it",
		Description: "The code PATCH /me/profile mailed, from the session that asked. The address it replaces is sent a notice. 401 wrong_code; 409 email_taken."}, MemberFresh,
		func(ctx context.Context, in *emailConfirmInput) (*userOutput, error) {
			p := principal(ctx)
			if err := s.auth.ConfirmEmailChange(ctx, clientOf(ctx), p.Session, in.Body.Code); err != nil {
				return nil, err
			}
			u, err := s.users.Get(ctx, p.User.ID)
			return &userOutput{Body: u}, err
		})

	register(s, huma.Operation{OperationID: "change-password", Method: http.MethodPost, Path: "/me/password", Tags: tags,
		Summary: "Change one's password (other sessions end)"}, Browser,
		func(ctx context.Context, in *changePasswordInput) (*empty, error) {
			p := principal(ctx)
			if err := users.CheckPassword(in.Body.New); err != nil {
				return nil, err
			}
			if err := s.auth.CheckCurrentPassword(ctx, clientOf(ctx), p.User.ID, in.Body.Current); err != nil {
				return nil, err
			}
			if err := s.users.ChangePassword(ctx, actor(p), in.Body.New, p.Session.ID); err != nil {
				return nil, err
			}
			s.auth.NotifySecurity(ctx, p.User.ID, "Your password was changed")
			return &empty{}, nil
		})

	register(s, huma.Operation{OperationID: "security", Method: http.MethodGet, Path: "/me/security", Tags: tags,
		Summary: "Two-factor methods, app passwords and sessions"}, Browser,
		func(ctx context.Context, _ *empty) (*securityOutput, error) { return s.security(ctx, principal(ctx)) })

	register(s, huma.Operation{OperationID: "totp-begin", Method: http.MethodPost, Path: "/me/totp/begin", Tags: tags,
		Summary: "Start setting up an authenticator app"}, Fresh,
		func(ctx context.Context, _ *empty) (*totpSetupOutput, error) {
			setup, err := s.auth.BeginTOTP(ctx, principal(ctx).User.ID)
			return &totpSetupOutput{Body: setup}, err
		})

	register(s, huma.Operation{OperationID: "totp-confirm", Method: http.MethodPost, Path: "/me/totp/confirm", Tags: tags,
		Summary: "Turn on the authenticator app with a code from it"}, Fresh,
		func(ctx context.Context, in *codeInput) (*codesOutput, error) {
			codes, err := s.auth.ConfirmTOTP(ctx, principal(ctx).User.ID, in.Body.Code)
			out := &codesOutput{}
			// Codes only when this made the first ones.
			out.Body.Codes = append([]string{}, codes...)
			return out, err
		})

	register(s, huma.Operation{OperationID: "totp-disable", Method: http.MethodDelete, Path: "/me/totp", Tags: tags,
		Summary: "Turn off the authenticator app"}, Fresh,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.auth.DisableTOTP(ctx, principal(ctx).User.ID)
		})

	register(s, huma.Operation{OperationID: "backup-codes", Method: http.MethodPost, Path: "/me/backup-codes", Tags: tags,
		Summary: "Make new backup codes (the old ones stop working)"}, Fresh,
		func(ctx context.Context, _ *empty) (*codesOutput, error) {
			codes, err := s.auth.RegenerateBackupCodes(ctx, principal(ctx).User.ID)
			out := &codesOutput{}
			out.Body.Codes = codes
			return out, err
		})

	register(s, huma.Operation{OperationID: "passkey-register-begin", Method: http.MethodPost, Path: "/me/passkeys/begin", Tags: tags,
		Summary: "Start adding a passkey"}, Fresh,
		func(ctx context.Context, _ *empty) (*creationOutput, error) {
			opts, err := s.auth.BeginPasskeyRegistration(ctx, principal(ctx).Session)
			return &creationOutput{Body: opts}, err
		})

	register(s, huma.Operation{OperationID: "passkey-register-finish", Method: http.MethodPost, Path: "/me/passkeys/finish", Tags: tags,
		Summary: "Store the new passkey"}, Fresh,
		func(ctx context.Context, in *passkeyFinishInput) (*passkeyOutput, error) {
			pk, err := s.auth.FinishPasskeyRegistration(ctx, principal(ctx).Session, in.Name, raw(in.Body))
			return &passkeyOutput{Body: pk}, err
		})

	register(s, huma.Operation{OperationID: "passkey-rename", Method: http.MethodPatch, Path: "/me/passkeys/{id}", Tags: tags,
		Summary: "Rename a passkey"}, Browser,
		func(ctx context.Context, in *renameInput) (*empty, error) {
			return &empty{}, s.auth.RenamePasskey(ctx, principal(ctx).User.ID, in.ID, in.Body.Name)
		})

	register(s, huma.Operation{OperationID: "passkey-delete", Method: http.MethodDelete, Path: "/me/passkeys/{id}", Tags: tags,
		Summary: "Remove a passkey"}, Fresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.auth.DeletePasskey(ctx, principal(ctx).User.ID, in.ID)
		})

	register(s, huma.Operation{OperationID: "app-password-create", Method: http.MethodPost, Path: "/me/app-passwords", Tags: tags,
		Summary: "Make an app password for a device (shown once)"}, Fresh,
		func(ctx context.Context, in *nameInput) (*newAppPasswordOutput, error) {
			p := principal(ctx)
			ap, secret, err := s.auth.CreateAppPassword(ctx, p.User.ID, in.Body.Name)
			if err != nil {
				return nil, err
			}
			out := &newAppPasswordOutput{}
			out.Body.AppPassword, out.Body.LoginName, out.Body.Secret = ap, p.User.Username, secret
			return out, nil
		})

	// Revoking makes an account safer, so it needs no confirmation.
	register(s, huma.Operation{OperationID: "app-password-revoke", Method: http.MethodDelete, Path: "/me/app-passwords/{id}", Tags: tags,
		Summary: "Revoke an app password"}, Browser,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.auth.RevokeAppPassword(ctx, principal(ctx).User.ID, in.ID)
		})

	register(s, huma.Operation{OperationID: "session-revoke", Method: http.MethodDelete, Path: "/me/sessions/{id}", Tags: tags,
		Summary: "Sign out another browser (id \"others\": all but this one)"}, Browser,
		func(ctx context.Context, in *sessionPath) (*empty, error) {
			return &empty{}, s.auth.RevokeSession(ctx, principal(ctx).Session, in.ID)
		})

	ntags := []string{"Notifications"}
	register(s, huma.Operation{OperationID: "notifications", Method: http.MethodGet, Path: "/notifications", Tags: ntags,
		Summary: "The newest notifications"}, Browser,
		func(ctx context.Context, _ *empty) (*notificationsOutput, error) {
			items, unread, err := s.notes.List(ctx, principal(ctx).User.ID, 50)
			out := &notificationsOutput{}
			out.Body.Items, out.Body.Unread = items, unread
			return out, err
		})

	register(s, huma.Operation{OperationID: "notifications-read", Method: http.MethodPost, Path: "/notifications/read", Tags: ntags,
		Summary: "Mark one or all notifications read"}, Browser,
		func(ctx context.Context, in *markReadInput) (*empty, error) {
			return &empty{}, s.notes.MarkRead(ctx, principal(ctx).User.ID, in.Body.ID)
		})

	register(s, huma.Operation{OperationID: "notification-delete", Method: http.MethodDelete, Path: "/notifications/{id}", Tags: ntags,
		Summary: "Dismiss a notification"}, Browser,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.notes.Delete(ctx, principal(ctx).User.ID, in.ID)
		})
}
