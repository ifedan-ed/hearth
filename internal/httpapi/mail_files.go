package httpapi

// Mail and Files beyond one attachment (internal/mailapp saveall.go,
// saverules.go, linkshare.go): saving all of a message's attachments,
// the rules that save a sender's attachments as they arrive, and the
// composer's share prompt for links to Hearth files.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/mailapp"
)

type mailSaveAllInput struct {
	ID   int64 `path:"id"`
	Body struct {
		EmailID string `json:"emailId" minLength:"1" maxLength:"256"`
		Folder  string `json:"folder" maxLength:"4096"`
		// Shared names the group mailbox the message is in; empty: the
		// person's own.
		Shared string `json:"shared,omitempty" maxLength:"256"`
	}
}

type mailPathsOutput struct {
	Body struct {
		Paths []string `json:"paths"`
	}
}

type mailSaveRulesOutput struct {
	Body struct {
		Rules []mailapp.SaveRule `json:"rules"`
	}
}

type mailSaveRuleInput struct {
	Body struct {
		Account int64  `json:"account"`
		Sender  string `json:"sender" maxLength:"254"`
		Folder  string `json:"folder" maxLength:"4096"`
	}
}

type mailSaveRuleOutput struct {
	Body struct {
		Rule mailapp.SaveRule `json:"rule"`
	}
}

type mailSaveRulePath struct {
	ID int64 `path:"id"`
}

type mailLinkAccessInput struct {
	Body struct {
		IDs        []int64  `json:"ids" maxItems:"20"`
		Recipients []string `json:"recipients" maxItems:"100"`
	}
}

type mailLinkAccessOutput struct {
	Body struct {
		Files []mailapp.LinkedFile `json:"files"`
	}
}

type mailLinkShareInput struct {
	Body struct {
		ID         int64    `json:"id"`
		Recipients []string `json:"recipients" maxItems:"100"`
		Role       string   `json:"role" enum:"view,edit"`
	}
}

type mailLinkShareOutput struct {
	Body struct {
		Shared int `json:"shared"`
	}
}

func (s *Server) registerMailFiles() {
	reg := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"Mail"}
		return op
	}

	register(s, reg(huma.Operation{OperationID: "mail-save-all", Method: http.MethodPost, Path: "/mail/accounts/{id}/save-all",
		Summary: "Save every attachment of a message into a folder of Files (copied on the server)"}), Member,
		func(ctx context.Context, in *mailSaveAllInput) (*mailPathsOutput, error) {
			paths, err := s.mail.SaveAll(ctx, muser(principal(ctx)), in.ID, in.Body.Shared, in.Body.EmailID, in.Body.Folder)
			out := &mailPathsOutput{}
			out.Body.Paths = paths
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-save-rules", Method: http.MethodGet, Path: "/mail/save-rules",
		Summary: "Rules that save a sender's attachments into a folder as they arrive"}), Member,
		func(ctx context.Context, _ *struct{}) (*mailSaveRulesOutput, error) {
			list, err := s.mail.SaveRules(ctx, muser(principal(ctx)))
			out := &mailSaveRulesOutput{}
			out.Body.Rules = list
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-save-rule-put", Method: http.MethodPut, Path: "/mail/save-rules",
		Summary: "Save attachments from a sender into a folder from now on (one rule per mailbox and sender)"}), Member,
		func(ctx context.Context, in *mailSaveRuleInput) (*mailSaveRuleOutput, error) {
			r, err := s.mail.PutSaveRule(ctx, muser(principal(ctx)), in.Body.Account, in.Body.Sender, in.Body.Folder)
			out := &mailSaveRuleOutput{}
			out.Body.Rule = r
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-save-rule-delete", Method: http.MethodDelete, Path: "/mail/save-rules/{id}",
		Summary: "Remove a rule that saves attachments", DefaultStatus: 204}), Member,
		func(ctx context.Context, in *mailSaveRulePath) (*empty, error) {
			return &empty{}, s.mail.DeleteSaveRule(ctx, muser(principal(ctx)), in.ID)
		})

	register(s, reg(huma.Operation{OperationID: "mail-link-access", Method: http.MethodPost, Path: "/mail/link-access",
		Summary: "Of the Hearth files a message links to, which some recipients on Hearth cannot open"}), Member,
		func(ctx context.Context, in *mailLinkAccessInput) (*mailLinkAccessOutput, error) {
			list, err := s.mail.LinkAccess(ctx, muser(principal(ctx)), in.Body.IDs, in.Body.Recipients)
			out := &mailLinkAccessOutput{}
			out.Body.Files = list
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-link-share", Method: http.MethodPost, Path: "/mail/link-share",
		Summary: "Share a linked file with the recipients on Hearth who cannot open it"}), Member,
		func(ctx context.Context, in *mailLinkShareInput) (*mailLinkShareOutput, error) {
			n, err := s.mail.ShareLinked(ctx, muser(principal(ctx)), in.Body.ID, in.Body.Recipients, in.Body.Role == "edit")
			out := &mailLinkShareOutput{}
			out.Body.Shared = n
			return out, err
		})
}
