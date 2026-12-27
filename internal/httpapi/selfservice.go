package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
	"hearth/internal/db/store"
	"hearth/internal/signinways"
	"hearth/internal/users"
)

// Sign-in people help themselves with (docs/decisions.md, 2026-12-06,
// "Self-service sign-in"): a forgotten password reset by a mailed link
// (internal/auth reset.go), an account created from the sign-in page
// when the admins allow it (internal/users signup.go), accounts an
// admin adds by address alone
// (internal/users byemail.go), and the admins' settings for these
// (internal/signinways). The signed-out routes answer the same for every
// name and address.

// WaysBoot is what the signed-out page offers beside the password: set
// on that page only.
type WaysBoot struct {
	// Mail: mail is set up, so a code can be mailed and a forgotten
	// password reset.
	Mail bool `json:"mail"`
	// Codes: members may ask for a mailed sign-in code (mail is set up
	// and the admins left Emailed sign-in codes on), so the password
	// page offers Get a code. Off, the button would only ever send
	// nothing.
	Codes bool `json:"codes"`
	// Signup: anyone may create an account.
	Signup bool `json:"signup"`
	// Kerberos: the page offers Kerberos sign-in (kerberos.go);
	// KerberosSilent: it tries it by itself as it opens.
	Kerberos       bool `json:"kerberos,omitempty"`
	KerberosSilent bool `json:"kerberosSilent,omitempty"`
}

// waysBoot reads it from the settings each process keeps for a few
// seconds: no statement on a signed-out page.
func (s *Server) waysBoot(ctx context.Context) *WaysBoot {
	w := &WaysBoot{Mail: s.auth.MailOn()}
	if s.kerberos != nil {
		o := s.kerberos.Offered(ctx)
		w.Kerberos, w.KerberosSilent = o.On, o.Silent
	}
	if s.ways != nil && w.Mail {
		if set, err := s.ways.Get(ctx); err == nil {
			w.Signup, w.Codes = set.SignupOn(), set.EmailCodes
		} else {
			s.log.ErrorContext(ctx, "sign-in settings not read", "err", err)
		}
	}
	return w
}

// shownName is how the request's person is named in a mail: their
// display name, else their username.
func shownName(p *Principal) string {
	if p.User.DisplayName != "" {
		return p.User.DisplayName
	}
	return p.User.Username
}

type resetStartInput struct {
	Body struct {
		Login string `json:"login" maxLength:"254" doc:"Username or email"`
	}
}

type tokenInput struct {
	Body struct {
		Token string `json:"token" maxLength:"64"`
	}
}

type resetOpenOutput struct{ Body auth.ResetOpened }

type resetFinishInput struct {
	Body struct {
		Token    string `json:"token" maxLength:"64"`
		Password string `json:"password" maxLength:"1024"`
	}
}

type signupInput struct {
	Body struct {
		Username    string `json:"username" minLength:"1" maxLength:"64"`
		Email       string `json:"email" maxLength:"254"`
		DisplayName string `json:"displayName,omitempty" maxLength:"128"`
		Password    string `json:"password,omitempty" maxLength:"1024"`
		Passkey     bool   `json:"passkey,omitempty" doc:"A passkey instead of a password: made when the mailed link is opened"`
	}
}

type signupOutput struct {
	Body struct {
		Browser string `json:"browser" doc:"Kept by the browser that asked: with it the mailed link confirms without the password"`
	}
}

type signupConfirmInput struct {
	Body struct {
		Token    string `json:"token" maxLength:"64"`
		Browser  string `json:"browser,omitempty" maxLength:"64"`
		Password string `json:"password,omitempty" maxLength:"1024"`
	}
}

// signupPasskeyFinishInput is the passkey made at a sign-up's link.
type signupPasskeyFinishInput struct {
	Body struct {
		Token      string         `json:"token" maxLength:"64"`
		Credential map[string]any `json:"credential"`
	}
}

// signupConfirmOutput: signed in (the cookies and Boot), or waiting for
// an admin's approval.
type signupConfirmOutput struct {
	SetCookie []string `header:"Set-Cookie"`
	Body      struct {
		Waiting bool  `json:"waiting"`
		Boot    *Boot `json:"boot,omitempty"`
	}
}

// joinInput is what a guest chose to become a member: the names and a
// password, or the passkey just made.
type joinInput struct {
	Body struct {
		Username    string `json:"username" minLength:"1" maxLength:"64"`
		DisplayName string `json:"displayName,omitempty" maxLength:"128"`
		Password    string `json:"password" maxLength:"1024"`
	}
}

type joinPasskeyInput struct {
	Body struct {
		Username    string `json:"username" minLength:"1" maxLength:"64"`
		DisplayName string `json:"displayName,omitempty" maxLength:"128"`
	}
}

type joinPasskeyFinishInput struct {
	Body struct {
		Username    string         `json:"username" minLength:"1" maxLength:"64"`
		DisplayName string         `json:"displayName,omitempty" maxLength:"128"`
		Credential  map[string]any `json:"credential"`
	}
}

// madeMemberOutput is a guest an admin made a member. MailFailed: the
// link to set a password could not be mailed; it can be sent again.
type madeMemberOutput struct {
	Body struct {
		User       users.User `json:"user"`
		MailFailed bool       `json:"mailFailed"`
	}
}

type signinSettingsOutput struct{ Body signinways.Ways }

type signinSettingsInput struct{ Body signinways.Ways }

type addByEmailInput struct {
	Body struct {
		Emails   []string `json:"emails" maxItems:"200"`
		GroupIDs []int64  `json:"groupIds,omitempty" maxItems:"100"`
	}
}

type addByEmailOutput struct {
	Body struct {
		Results []users.Added `json:"results"`
	}
}

type waitingSignupsOutput struct {
	Body struct {
		Signups []users.WaitingSignup `json:"signups"`
	}
}

func (s *Server) registerSelfService() {
	tags := []string{"Sign-in"}

	register(s, huma.Operation{OperationID: "reset-start", Method: http.MethodPost, Path: "/auth/reset", Tags: tags,
		Summary: "Ask for a link to reset a forgotten password", Description: "Answers the same for every name; the link is mailed to the account's address when it has one.",
		DefaultStatus: 204}, Public,
		func(ctx context.Context, in *resetStartInput) (*empty, error) {
			return &empty{}, s.auth.ResetStart(ctx, clientOf(ctx), in.Body.Login)
		})

	register(s, huma.Operation{OperationID: "reset-open", Method: http.MethodPost, Path: "/auth/reset/open", Tags: tags,
		Summary: "Whose password a reset link sets", Description: "Every link that cannot be used answers the same 404, counted as a wrong try."}, Public,
		func(ctx context.Context, in *tokenInput) (*resetOpenOutput, error) {
			got, err := s.auth.ResetOpen(ctx, clientOf(ctx), in.Body.Token)
			return &resetOpenOutput{Body: got}, err
		})

	register(s, huma.Operation{OperationID: "reset-finish", Method: http.MethodPost, Path: "/auth/reset/finish", Tags: tags,
		Summary: "Set the password with a reset link and sign in", Description: "The account's other sessions end. A second step that is not mail is still asked."}, Public,
		func(ctx context.Context, in *resetFinishInput) (*signinOutput, error) {
			res, err := s.auth.ResetFinish(ctx, clientOf(ctx), in.Body.Token, in.Body.Password)
			countSignin("reset", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "signup", Method: http.MethodPost, Path: "/auth/signup", Tags: tags,
		Summary: "Ask for an account (when the admins allow it)", Description: "The account is made by the link mailed to the address. Answers the same whether or not the address has an account."}, Public,
		func(ctx context.Context, in *signupInput) (*signupOutput, error) {
			if err := s.auth.MailGate(ctx, clientOf(ctx)); err != nil {
				return nil, err
			}
			b := in.Body
			browser, err := s.users.StartSignup(ctx, users.NewSignup{Username: b.Username, Email: b.Email, DisplayName: b.DisplayName, Password: b.Password,
				Passkey: b.Passkey}, s.auth.MailAllowed)
			if err != nil {
				return nil, err
			}
			out := &signupOutput{}
			out.Body.Browser = browser
			return out, nil
		})

	register(s, huma.Operation{OperationID: "signup-confirm", Method: http.MethodPost, Path: "/auth/signup/confirm", Tags: tags,
		Summary: "Confirm the address of an account asked for", Description: "With the token the asking browser kept, or the password chosen (401 password_required asks for it). " +
			"A sign-up that chose a passkey answers 401 passkey_required: its passkey is made with signup-passkey-begin and -finish. " +
			"Signs in, or answers waiting where an admin approves each account."}, Public,
		func(ctx context.Context, in *signupConfirmInput) (*signupConfirmOutput, error) {
			return s.confirmSignup(ctx, in.Body.Token, users.ConfirmSignup{Token: in.Body.Token, Browser: in.Body.Browser, Password: in.Body.Password}, nil)
		})

	register(s, huma.Operation{OperationID: "signup-passkey-begin", Method: http.MethodPost, Path: "/auth/signup/passkey/begin", Tags: tags,
		Summary: "Start making the passkey of a sign-up that chose one", Description: "With the mailed link's token; every link that cannot be used answers the same 404."}, Public,
		func(ctx context.Context, in *tokenInput) (*optionsOutput, error) {
			var opts any
			err := s.auth.SignupLink(ctx, clientOf(ctx), in.Body.Token, func() (users.SignupStep, error) {
				row, step, err := s.users.PasskeySignup(ctx, in.Body.Token)
				if err != nil || step != users.SignupDone {
					return step, err
				}
				opts, err = s.auth.BeginSignupPasskey(ctx, in.Body.Token, row)
				return users.SignupDone, err
			})
			if err != nil {
				return nil, err
			}
			return &optionsOutput{Body: opts}, nil
		})

	register(s, huma.Operation{OperationID: "signup-passkey-finish", Method: http.MethodPost, Path: "/auth/signup/passkey/finish", Tags: tags,
		Summary: "The sign-up's new passkey: confirms the address", Description: "Makes the account with the passkey and signs in, or answers waiting where an admin approves each account."}, Public,
		func(ctx context.Context, in *signupPasskeyFinishInput) (*signupConfirmOutput, error) {
			token := in.Body.Token
			return s.confirmSignup(ctx, token, users.ConfirmSignup{Token: token}, func() ([]byte, users.SignupStep, error) {
				row, step, err := s.users.PasskeySignup(ctx, token)
				if err != nil || step != users.SignupDone {
					return nil, step, err
				}
				cred, err := s.auth.FinishSignupPasskey(ctx, token, row, raw(in.Body.Credential))
				return cred, users.SignupDone, err
			})
		})

	register(s, huma.Operation{OperationID: "join", Method: http.MethodPost, Path: "/me/member", Tags: tags,
		Summary: "Make the signed-in guest's account a member's, with a password", Description: "When the admins allow it (Boot's mayJoin). " +
			"The account stays the same one; its sessions end and this one is replaced by a new sign-in."}, Guest,
		func(ctx context.Context, in *joinInput) (*signinOutput, error) {
			return s.join(ctx, users.Join{Username: in.Body.Username, DisplayName: in.Body.DisplayName, Password: in.Body.Password}, nil)
		})

	register(s, huma.Operation{OperationID: "join-passkey-begin", Method: http.MethodPost, Path: "/me/member/passkey/begin", Tags: tags,
		Summary: "Start making the passkey of a guest who becomes a member with one"}, Guest,
		func(ctx context.Context, in *joinPasskeyInput) (*optionsOutput, error) {
			p := principal(ctx)
			if err := s.auth.MailGate(ctx, clientOf(ctx)); err != nil {
				return nil, err
			}
			row, err := s.users.CheckJoin(ctx, p.User.ID, users.Join{Username: in.Body.Username, DisplayName: in.Body.DisplayName})
			if err != nil {
				return nil, err
			}
			row.WebauthnHandle = p.User.WebauthnHandle
			opts, err := s.auth.BeginSignupPasskey(ctx, joinCeremony(p), row)
			return &optionsOutput{Body: opts}, err
		})

	register(s, huma.Operation{OperationID: "join-passkey-finish", Method: http.MethodPost, Path: "/me/member/passkey/finish", Tags: tags,
		Summary: "Make the signed-in guest's account a member's, with the new passkey"}, Guest,
		func(ctx context.Context, in *joinPasskeyFinishInput) (*signinOutput, error) {
			return s.join(ctx, users.Join{Username: in.Body.Username, DisplayName: in.Body.DisplayName}, raw(in.Body.Credential))
		})

	admin := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-signin-settings", Method: http.MethodGet, Path: "/admin/signin-settings", Tags: admin,
		Summary: "Who may get in by themselves: emailed codes, creating accounts"}, Admin,
		func(ctx context.Context, _ *empty) (*signinSettingsOutput, error) {
			set, err := s.ways.Get(ctx)
			return &signinSettingsOutput{Body: set}, err
		})

	register(s, huma.Operation{OperationID: "admin-signin-settings-save", Method: http.MethodPut, Path: "/admin/signin-settings", Tags: admin,
		Summary: "Save them"}, AdminFresh,
		func(ctx context.Context, in *signinSettingsInput) (*signinSettingsOutput, error) {
			set, err := s.ways.Save(ctx, actor(principal(ctx)), in.Body)
			return &signinSettingsOutput{Body: set}, err
		})

	register(s, huma.Operation{OperationID: "admin-users-by-email", Method: http.MethodPost, Path: "/admin/users/by-email", Tags: admin,
		Summary: "Add people by address alone", Description: "Each address becomes an account with no password and is mailed the link to set one."}, AdminFresh,
		func(ctx context.Context, in *addByEmailInput) (*addByEmailOutput, error) {
			p := principal(ctx)
			list, err := s.users.AddByEmail(ctx, actor(p), in.Body.Emails, in.Body.GroupIDs)
			if err != nil {
				return nil, err
			}
			for i, a := range list {
				if a.Status != users.AddedOK {
					continue
				}
				if err := s.auth.MailSetPassword(ctx, a.ID, shownName(p)); err != nil {
					list[i].Status = users.AddedMailFailed
				}
			}
			out := &addByEmailOutput{}
			out.Body.Results = list
			return out, nil
		})

	register(s, huma.Operation{OperationID: "admin-user-password-link", Method: http.MethodPost, Path: "/admin/users/{id}/password-link", Tags: admin,
		Summary: "Mail someone the link to set their password", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.auth.MailSetPassword(ctx, in.ID, shownName(principal(ctx)))
		})

	register(s, huma.Operation{OperationID: "admin-user-member", Method: http.MethodPost, Path: "/admin/users/{id}/member", Tags: admin,
		Summary: "Make a guest a member: the same account, mailed the link to set a password"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*madeMemberOutput, error) {
			p := principal(ctx)
			u, err := s.users.MakeMember(ctx, actor(p), in.ID)
			if err != nil {
				return nil, err
			}
			out := &madeMemberOutput{}
			out.Body.User = u
			out.Body.MailFailed = s.auth.MailSetPassword(ctx, in.ID, shownName(p)) != nil
			return out, nil
		})

	register(s, huma.Operation{OperationID: "admin-signups", Method: http.MethodGet, Path: "/admin/signups", Tags: admin,
		Summary: "Accounts waiting for approval"}, Admin,
		func(ctx context.Context, _ *empty) (*waitingSignupsOutput, error) {
			list, err := s.users.WaitingSignups(ctx)
			out := &waitingSignupsOutput{}
			out.Body.Signups = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-signup-approve", Method: http.MethodPost, Path: "/admin/signups/{id}/approve", Tags: admin,
		Summary: "Approve a waiting account: it is made, and its person told by mail"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*userOutput, error) {
			u, err := s.users.ApproveSignup(ctx, actor(principal(ctx)), in.ID)
			return &userOutput{Body: u}, err
		})

	register(s, huma.Operation{OperationID: "admin-signup-decline", Method: http.MethodDelete, Path: "/admin/signups/{id}", Tags: admin,
		Summary: "Decline a waiting account", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.users.DeclineSignup(ctx, actor(principal(ctx)), in.ID)
		})
}

// joinCeremony names the passkey prompt of a guest becoming a member by
// their session (a sign-up's is named by its link's token, which never
// has a colon).
func joinCeremony(p *Principal) string { return "session:" + p.Session.ID }

// join makes the signed-in guest a member, held back as a sign-up is, and
// signs them in anew in place of the session that asked. passkey is the
// answer of the passkey just made; nil for a password.
func (s *Server) join(ctx context.Context, j users.Join, passkey []byte) (*signinOutput, error) {
	p, c := principal(ctx), clientOf(ctx)
	if err := s.auth.MailGate(ctx, c); err != nil {
		return nil, err
	}
	if passkey != nil {
		row := store.Signup{Username: j.Username, DisplayName: j.DisplayName, WebauthnHandle: p.User.WebauthnHandle}
		var err error
		if j.Passkey, err = s.auth.FinishSignupPasskey(ctx, joinCeremony(p), row, passkey); err != nil {
			return nil, err
		}
	}
	if _, err := s.users.Join(ctx, p.User.ID, j, p.Session.ID); err != nil {
		return nil, err
	}
	res, err := s.auth.SignInMember(ctx, c, p.Session, passkey != nil)
	countSignin("join", err)
	if err != nil {
		return nil, err
	}
	return s.signedIn(ctx, res)
}

// confirmSignup judges a sign-up's link (counted by SignupLink) and,
// when it is right, signs in the account it made or answers waiting.
// passkey, for a sign-up that chose one, makes its passkey first.
func (s *Server) confirmSignup(ctx context.Context, token string, in users.ConfirmSignup,
	passkey func() ([]byte, users.SignupStep, error)) (*signupConfirmOutput, error) {
	var u users.User
	var waiting bool
	c := clientOf(ctx)
	err := s.auth.SignupLink(ctx, c, token, func() (users.SignupStep, error) {
		if passkey != nil {
			cred, step, err := passkey()
			if err != nil || step != users.SignupDone {
				return step, err
			}
			in.Passkey = cred
		}
		var step users.SignupStep
		var err error
		u, waiting, step, err = s.users.ConfirmSignup(ctx, in)
		return step, err
	})
	if err != nil {
		return nil, err
	}
	out := &signupConfirmOutput{}
	if waiting {
		out.Body.Waiting = true
		return out, nil
	}
	res, err := s.auth.SignInSignedUp(ctx, c, u.ID, in.Passkey != nil)
	countSignin("signup", err)
	if err != nil {
		return nil, err
	}
	signed, err := s.signedIn(ctx, res)
	if err != nil {
		return nil, err
	}
	out.SetCookie, out.Body.Boot = signed.SetCookie, &signed.Body
	return out, nil
}
