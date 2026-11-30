package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
	"hearth/internal/orgpolicy"
	"hearth/internal/users"
)

// Security policies and the two-factor setup step (docs/plans/
// organisations.md, O2): Administration, Security reads and saves the
// policies; a sign-in held at the setup step (the Setup access) sets up
// a way and is signed in by it; a pending sign-in whose account chose
// emailed codes asks for one.

type policiesOutput struct {
	Body struct {
		Policies []orgpolicy.Policy `json:"policies"`
		// Methods are the ways a two-factor policy counts.
		Methods []string `json:"methods"`
		// Groups are every group, to give one a policy.
		Groups []users.Group `json:"groups"`
		// MailOn: mail is set up, so emailed codes can be sent.
		MailOn bool `json:"mailOn"`
		// Models: the chat models the admins offer, which an AI policy
		// may narrow (O8).
		Models []string `json:"models"`
	}
}

type policyInput struct {
	Group int64 `path:"group" doc:"The group, or 0 for everyone"`
	Body  orgpolicy.Rules
}

type policyGroupInput struct {
	Group int64 `path:"group" doc:"The group, or 0 for everyone"`
}

type methodsInput struct {
	Body struct {
		Methods []string `json:"methods" minItems:"1" maxItems:"3" enum:"totp,passkey,email_code"`
	}
}

type holdsOutput struct {
	Body struct {
		Holds []orgpolicy.Hold `json:"holds"`
		// Spaces: the spaces under a legal hold (their libraries kept).
		Spaces []orgpolicy.SpaceHold `json:"spaces"`
	}
}

type spaceHoldInput struct {
	Space int64 `path:"space"`
	Body  struct {
		Reason string `json:"reason,omitempty" maxLength:"500"`
	}
}

type spaceHoldPath struct {
	Space int64 `path:"space"`
}

type holdInput struct {
	User int64 `path:"user"`
	Body struct {
		Reason string `json:"reason,omitempty" maxLength:"500"`
	}
}

type holdUserInput struct {
	User int64 `path:"user"`
}

type regulatedOutput struct {
	Body struct {
		// Lines say what the preset sets.
		Lines []string `json:"lines"`
	}
}

func (s *Server) registerPolicies() {
	tags := []string{"Security policies"}

	// The regulated preset (O11): what it sets, and applying it to
	// everyone's policy, the ways that count and the audit's retention.
	register(s, huma.Operation{OperationID: "admin-security-regulated", Method: http.MethodGet, Path: "/admin/security/regulated", Tags: tags,
		Summary: "What the regulated preset sets"}, Admin,
		func(ctx context.Context, _ *empty) (*regulatedOutput, error) {
			out := &regulatedOutput{}
			out.Body.Lines = orgpolicy.RegulatedLines()
			return out, nil
		})
	register(s, huma.Operation{OperationID: "admin-security-regulated-apply", Method: http.MethodPost, Path: "/admin/security/regulated", Tags: tags,
		Summary: "Apply the regulated preset to everyone's policy; each value stays editable"}, AdminFresh,
		func(ctx context.Context, _ *empty) (*regulatedOutput, error) {
			a := actor(principal(ctx))
			if _, err := s.policies.ApplyRegulated(ctx, a); err != nil {
				return nil, err
			}
			if err := s.reads.SetKeepDays(ctx, a, orgpolicy.RegulatedKeepDays); err != nil {
				return nil, err
			}
			out := &regulatedOutput{}
			out.Body.Lines = orgpolicy.RegulatedLines()
			return out, nil
		})

	// Legal holds (O7): admins only; putting and releasing one needs a
	// fresh confirmation, as a policy does.
	register(s, huma.Operation{OperationID: "admin-holds", Method: http.MethodGet, Path: "/admin/holds", Tags: tags,
		Summary: "The people under a legal hold"}, Admin,
		func(ctx context.Context, _ *empty) (*holdsOutput, error) {
			list, err := s.policies.Holds(ctx)
			if err != nil {
				return nil, err
			}
			out := &holdsOutput{}
			out.Body.Holds = list
			out.Body.Spaces, err = s.policies.SpaceHolds(ctx)
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-space-hold-put", Method: http.MethodPut, Path: "/admin/holds/spaces/{space}", Tags: tags,
		Summary: "Put a legal hold on a space (nothing in its libraries is deleted for good; the space cannot be deleted)"}, AdminFresh,
		func(ctx context.Context, in *spaceHoldInput) (*empty, error) {
			return &empty{}, s.policies.PutSpaceHold(ctx, actor(principal(ctx)), in.Space, in.Body.Reason)
		})

	register(s, huma.Operation{OperationID: "admin-space-hold-release", Method: http.MethodDelete, Path: "/admin/holds/spaces/{space}", Tags: tags,
		Summary: "Release a space's legal hold"}, AdminFresh,
		func(ctx context.Context, in *spaceHoldPath) (*empty, error) {
			return &empty{}, s.policies.ReleaseSpaceHold(ctx, actor(principal(ctx)), in.Space)
		})

	register(s, huma.Operation{OperationID: "admin-hold-put", Method: http.MethodPut, Path: "/admin/holds/{user}", Tags: tags,
		Summary: "Put a legal hold on a person (nothing of theirs is deleted for good)"}, AdminFresh,
		func(ctx context.Context, in *holdInput) (*empty, error) {
			return &empty{}, s.policies.PutHold(ctx, actor(principal(ctx)), in.User, in.Body.Reason)
		})

	register(s, huma.Operation{OperationID: "admin-hold-release", Method: http.MethodDelete, Path: "/admin/holds/{user}", Tags: tags,
		Summary: "Release a person's legal hold"}, AdminFresh,
		func(ctx context.Context, in *holdUserInput) (*empty, error) {
			return &empty{}, s.policies.ReleaseHold(ctx, actor(principal(ctx)), in.User)
		})

	register(s, huma.Operation{OperationID: "admin-security", Method: http.MethodGet, Path: "/admin/security", Tags: tags,
		Summary: "The security policies, for everyone and per group"}, Admin,
		func(ctx context.Context, _ *empty) (*policiesOutput, error) {
			list, methods, err := s.policies.List(ctx)
			if err != nil {
				return nil, err
			}
			groups, err := s.users.ListGroups(ctx)
			if err != nil {
				return nil, err
			}
			out := &policiesOutput{}
			out.Body.Policies, out.Body.Methods, out.Body.Groups = list, methods, []users.Group{}
			for _, g := range groups {
				out.Body.Groups = append(out.Body.Groups, users.Group{ID: g.ID, Name: g.Name})
			}
			out.Body.MailOn = s.auth.MailOn()
			out.Body.Models = []string{}
			if s.copilot != nil {
				if out.Body.Models, err = s.copilot.OfferedModels(ctx); err != nil {
					return nil, err
				}
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "admin-security-policy", Method: http.MethodPut, Path: "/admin/security/policies/{group}", Tags: tags,
		Summary: "Save the policy for everyone (0) or a group"}, AdminFresh,
		func(ctx context.Context, in *policyInput) (*empty, error) {
			return &empty{}, s.policies.Save(ctx, actor(principal(ctx)), in.Group, in.Body)
		})

	register(s, huma.Operation{OperationID: "admin-security-policy-remove", Method: http.MethodDelete, Path: "/admin/security/policies/{group}", Tags: tags,
		Summary: "Remove the policy for everyone (0) or a group"}, AdminFresh,
		func(ctx context.Context, in *policyGroupInput) (*empty, error) {
			return &empty{}, s.policies.Remove(ctx, actor(principal(ctx)), in.Group)
		})

	register(s, huma.Operation{OperationID: "admin-security-methods", Method: http.MethodPut, Path: "/admin/security/methods", Tags: tags,
		Summary: "The ways a two-factor policy counts"}, AdminFresh,
		func(ctx context.Context, in *methodsInput) (*empty, error) {
			return &empty{}, s.policies.SetMethods(ctx, actor(principal(ctx)), in.Body.Methods)
		})

	// The setup step.
	register(s, huma.Operation{OperationID: "setup-totp", Method: http.MethodPost, Path: "/auth/setup/totp", Tags: tags,
		Summary: "Setup step: start an authenticator app"}, Setup,
		func(ctx context.Context, _ *empty) (*totpSetupOutput, error) {
			setup, err := s.auth.SetupTOTP(ctx, pendingSession(ctx))
			return &totpSetupOutput{Body: setup}, err
		})

	register(s, huma.Operation{OperationID: "setup-totp-confirm", Method: http.MethodPost, Path: "/auth/setup/totp/confirm", Tags: tags,
		Summary: "Setup step: the app's first code; signs in"}, Setup,
		func(ctx context.Context, in *codeInput) (*signinOutput, error) {
			res, codes, err := s.auth.SetupConfirmTOTP(ctx, clientOf(ctx), pendingSession(ctx), in.Body.Code)
			return s.setupDone(ctx, res, codes, err)
		})

	register(s, huma.Operation{OperationID: "setup-passkey-begin", Method: http.MethodPost, Path: "/auth/setup/passkey/begin", Tags: tags,
		Summary: "Setup step: start adding a passkey"}, Setup,
		func(ctx context.Context, _ *empty) (*creationOutput, error) {
			opts, err := s.auth.SetupPasskey(ctx, pendingSession(ctx))
			return &creationOutput{Body: opts}, err
		})

	register(s, huma.Operation{OperationID: "setup-passkey-finish", Method: http.MethodPost, Path: "/auth/setup/passkey/finish", Tags: tags,
		Summary: "Setup step: store the passkey; signs in"}, Setup,
		func(ctx context.Context, in *passkeyFinishInput) (*signinOutput, error) {
			res, codes, err := s.auth.SetupFinishPasskey(ctx, clientOf(ctx), pendingSession(ctx), in.Name, raw(in.Body))
			return s.setupDone(ctx, res, codes, err)
		})

	register(s, huma.Operation{OperationID: "setup-email-code", Method: http.MethodPost, Path: "/auth/setup/email-code", Tags: tags,
		Summary: "Setup step: mail a code to the account's address", DefaultStatus: 204}, Setup,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.auth.SendMailCode(ctx, pendingSession(ctx))
		})

	register(s, huma.Operation{OperationID: "setup-email-code-confirm", Method: http.MethodPost, Path: "/auth/setup/email-code/confirm", Tags: tags,
		Summary: "Setup step: the mailed code; turns emailed codes on and signs in"}, Setup,
		func(ctx context.Context, in *codeInput) (*signinOutput, error) {
			res, err := s.auth.SetupMailCode(ctx, clientOf(ctx), pendingSession(ctx), in.Body.Code)
			return s.setupDone(ctx, res, nil, err)
		})

	register(s, huma.Operation{OperationID: "signin-email-code-send", Method: http.MethodPost, Path: "/auth/signin/email-code/send", Tags: tags,
		Summary: "Second step: mail a code to the account's address", DefaultStatus: 204}, Pending,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.auth.SendMailCode(ctx, pendingSession(ctx))
		})

	register(s, huma.Operation{OperationID: "signin-email-code", Method: http.MethodPost, Path: "/auth/signin/email-code", Tags: tags,
		Summary: "Second step: the mailed code"}, Pending,
		func(ctx context.Context, in *codeInput) (*signinOutput, error) {
			res, err := s.auth.MailCode(ctx, clientOf(ctx), pendingSession(ctx), in.Body.Code)
			countSignin("email_code", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})
}

// setupDone answers a setup step that set up a way: signed in, with the
// backup codes made to be shown once.
func (s *Server) setupDone(ctx context.Context, res auth.Result, codes []string, err error) (*signinOutput, error) {
	countSignin("setup", err)
	if err != nil {
		return nil, err
	}
	out, err := s.signedIn(ctx, res)
	if err == nil {
		out.Body.BackupCodes = codes
	}
	return out, err
}
