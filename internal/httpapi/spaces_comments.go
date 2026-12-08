package httpapi

// Comments under Spaces' pages (internal/spaces comments.go holds every
// rule), their review, the admins' moderation settings and a person's
// choice to have mentions mailed. Browser operations: comments are a web
// feature.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/audit"
	"hearth/internal/comments"
	"hearth/internal/db/store"
	"hearth/internal/moderation"
	"hearth/internal/notifications"
	"hearth/internal/spaces"
)

type commentInput struct {
	ID   int64 `path:"id"`
	Page int64 `path:"page"`
	Body spaces.NewComment
}

type commentPath struct {
	ID      int64 `path:"id"`
	Page    int64 `path:"page"`
	Comment int64 `path:"comment"`
}

// The inputs spell out their path fields: Huma does not read them from
// an embedded (unexported) struct.
type commentEditInput struct {
	ID      int64 `path:"id"`
	Page    int64 `path:"page"`
	Comment int64 `path:"comment"`
	Body    spaces.NewComment
}

type reactInput struct {
	ID      int64 `path:"id"`
	Page    int64 `path:"page"`
	Comment int64 `path:"comment"`
	Body    struct {
		Reaction string `json:"reaction" enum:"like,love,celebrate,laugh,wow,sad"`
		On       bool   `json:"on"`
	}
}

type commentPeopleQuery struct {
	ID   int64  `path:"id"`
	Page int64  `path:"page"`
	Q    string `query:"q" minLength:"1" maxLength:"100"`
}

type heldList struct {
	Comments []spaces.HeldComment `json:"comments"`
}

type reviewInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Approve bool `json:"approve"`
	}
}

// moderationView is the admins' screen: the settings and the models to
// choose from (LiteLLM's chat models without Together's).
type moderationView struct {
	moderation.Settings
	Models []string `json:"models" readOnly:"true"`
	// Possible: a model proxy is set up.
	Possible bool `json:"possible" readOnly:"true"`
}

func (s *Server) moderationView(ctx context.Context, set moderation.Settings) (moderationView, error) {
	models, err := s.mod.Models(ctx)
	if err != nil {
		return moderationView{}, err
	}
	return moderationView{Settings: set, Models: models, Possible: len(models) > 0}, nil
}

func (s *Server) registerSpaceComments() {
	tags := []string{"Spaces"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}
	who := func(ctx context.Context) spaces.Actor { return spaceActor(principal(ctx)) }
	base := "/spaces/{id}/pages/{page}/comments"

	register(s, op("space-comments", http.MethodGet, base, "A page's comments and what one may do there"), Browser,
		func(ctx context.Context, in *pagePath) (*body[spaces.CommentsView], error) {
			return out(s.spaces.Comments(ctx, who(ctx), in.ID, in.Page))
		})
	register(s, huma.Operation{OperationID: "space-comment-add", Method: http.MethodPost, Path: base, Tags: tags, DefaultStatus: 201,
		Summary: "Comment on a page, or reply: posted, held for review, or refused with a reason (422)"}, Browser,
		func(ctx context.Context, in *commentInput) (*body[comments.Comment], error) {
			return out(s.spaces.AddComment(ctx, who(ctx), in.ID, in.Page, in.Body))
		})
	register(s, op("space-comment-edit", http.MethodPut, base+"/{comment}", "Change one's own comment"), Browser,
		func(ctx context.Context, in *commentEditInput) (*empty, error) {
			return &empty{}, s.spaces.EditComment(ctx, who(ctx), in.ID, in.Page, in.Comment, in.Body)
		})
	register(s, op("space-comment-delete", http.MethodDelete, base+"/{comment}", "Delete one's own comment (managers: any)"), Browser,
		func(ctx context.Context, in *commentPath) (*empty, error) {
			return &empty{}, s.spaces.DeleteComment(ctx, who(ctx), in.ID, in.Page, in.Comment)
		})
	register(s, op("space-comment-react", http.MethodPost, base+"/{comment}/react", "Give or take back a reaction"), Browser,
		func(ctx context.Context, in *reactInput) (*empty, error) {
			return &empty{}, s.spaces.ReactComment(ctx, who(ctx), in.ID, in.Page, in.Comment, in.Body.Reaction, in.Body.On)
		})
	register(s, op("space-comments-watch", http.MethodPost, base+"/watch", "Hear of changes to a page's comments while it is open (again every minute)"), Browser,
		func(ctx context.Context, in *pagePath) (*empty, error) {
			p := principal(ctx)
			session := ""
			if p.Session != nil {
				session = p.Session.ID
			}
			return &empty{}, s.spaces.WatchComments(ctx, who(ctx), session, in.ID, in.Page)
		})
	register(s, op("space-comment-people", http.MethodGet, base+"/people", "People one may mention on a page"), Browser,
		func(ctx context.Context, in *commentPeopleQuery) (*body[struct {
			People []spaces.Mentionable `json:"people"`
		}], error) {
			p, err := s.spaces.CommentPeople(ctx, who(ctx), in.ID, in.Page, in.Q)
			return out(struct {
				People []spaces.Mentionable `json:"people"`
			}{p}, err)
		})

	// Review: managers in Spaces, Approvals; admins in Administration.
	register(s, op("space-comments-held", http.MethodGet, "/space-comments/held", "Comments waiting for one's review"), Browser,
		func(ctx context.Context, _ *empty) (*body[heldList], error) {
			h, err := s.spaces.Held(ctx, who(ctx))
			return out(heldList{h}, err)
		})
	register(s, op("space-comment-review", http.MethodPost, "/space-comments/{id}/review", "Approve or reject a held comment (the page's managers)"), Browser,
		func(ctx context.Context, in *reviewInput) (*empty, error) {
			return &empty{}, s.spaces.Review(ctx, who(ctx), in.ID, in.Body.Approve, false)
		})

	admin := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-comments-held", Method: http.MethodGet, Path: "/admin/comments/held", Tags: admin,
		Summary: "Every held comment"}, Admin,
		func(ctx context.Context, _ *empty) (*body[heldList], error) {
			h, err := s.spaces.AdminHeld(ctx)
			return out(heldList{h}, err)
		})
	register(s, huma.Operation{OperationID: "admin-comment-review", Method: http.MethodPost, Path: "/admin/comments/{id}/review", Tags: admin,
		Summary: "Approve or reject a held comment"}, AdminFresh,
		func(ctx context.Context, in *reviewInput) (*empty, error) {
			return &empty{}, s.spaces.Review(ctx, who(ctx), in.ID, in.Body.Approve, true)
		})
	register(s, huma.Operation{OperationID: "admin-moderation", Method: http.MethodGet, Path: "/admin/moderation", Tags: admin,
		Summary: "Comment moderation's settings"}, Admin,
		func(ctx context.Context, _ *empty) (*body[moderationView], error) {
			set, err := s.mod.Get(ctx)
			if err != nil {
				return nil, err
			}
			return out(s.moderationView(ctx, set))
		})
	register(s, huma.Operation{OperationID: "admin-moderation-set", Method: http.MethodPut, Path: "/admin/moderation", Tags: admin,
		Summary: "Change comment moderation's settings"}, AdminFresh,
		func(ctx context.Context, in *struct{ Body moderation.Settings }) (*body[moderationView], error) {
			set, err := s.mod.Set(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			if err := audit.Record(ctx, store.New(s.pool), actor(principal(ctx)), audit.ModerationChanged, audit.Target{Type: "settings", Name: "comment moderation"},
				map[string]any{"enabled": set.Enabled, "model": set.Model, "ifDown": set.IfDown}); err != nil {
				return nil, err
			}
			return out(s.moderationView(ctx, set))
		})

	settings := []string{"Settings"}
	register(s, huma.Operation{OperationID: "notification-prefs", Method: http.MethodGet, Path: "/me/notification-prefs", Tags: settings,
		Summary: "What one is told by mail"}, Browser,
		func(ctx context.Context, _ *empty) (*body[notifications.Prefs], error) {
			return out(s.notes.GetPrefs(ctx, principal(ctx).User.ID))
		})
	register(s, huma.Operation{OperationID: "notification-prefs-set", Method: http.MethodPut, Path: "/me/notification-prefs", Tags: settings,
		Summary: "Change what one is told by mail"}, Browser,
		func(ctx context.Context, in *struct{ Body notifications.Prefs }) (*body[notifications.Prefs], error) {
			return out(in.Body, s.notes.SetPrefs(ctx, principal(ctx).User.ID, in.Body))
		})
}
