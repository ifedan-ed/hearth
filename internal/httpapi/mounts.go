package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/mounts"
	"hearth/internal/storage/external"
)

type kindsOutput struct {
	Body struct {
		Kinds []external.Kind `json:"kinds"`
	}
}

type mountsOutput struct {
	Body struct {
		Mounts []mounts.Mount `json:"mounts"`
	}
}

type mountOutput struct{ Body mounts.Mount }

type mountCreateInput struct{ Body mounts.Input }

type mountUpdateInput struct {
	ID   int64 `path:"id"`
	Body mounts.Input
}

type checkOutput struct {
	Body struct {
		// Status is "ok" or what went wrong.
		Status string `json:"status"`
	}
}

type connectOutput struct {
	Body struct {
		URL string `json:"url"`
	}
}

type oauthCallbackInput struct {
	State string `query:"state" maxLength:"128"`
	Code  string `query:"code" maxLength:"4096"`
	Error string `query:"error" maxLength:"200"`
}

type redirectOutput struct {
	Status   int
	Location string `header:"Location"`
}

// owner is nil for the admins' mounts, the person for their own.
func (s *Server) registerMounts() {
	tags := []string{"External storage"}
	for _, side := range []struct {
		prefix string
		access Access
		write  Access
		admin  bool
		// A person's own mounts are a member's, to read and to change:
		// MemberFresh, never Fresh, which lets a guest's browser in.
	}{{"/me/mounts", Member, MemberFresh, false}, {"/admin/mounts", Admin, AdminFresh, true}} {
		side := side
		owner := func(ctx context.Context) *int64 {
			if side.admin {
				return nil
			}
			id := principal(ctx).User.ID
			return &id
		}
		op := func(id, method, path, summary string, a Access) huma.Operation {
			if side.admin {
				id = "admin-" + id
			}
			return huma.Operation{OperationID: id, Method: method, Path: side.prefix + path, Tags: tags, Summary: summary}
		}
		register(s, op("mount-kinds", http.MethodGet, "/kinds", "The kinds of storage one may mount", side.access), side.access,
			func(ctx context.Context, _ *empty) (*kindsOutput, error) {
				out := &kindsOutput{}
				out.Body.Kinds = mounts.Kinds(side.admin)
				return out, nil
			})
		register(s, op("mounts", http.MethodGet, "", "External storage", side.access), side.access,
			func(ctx context.Context, _ *empty) (*mountsOutput, error) {
				list, err := s.mounts.List(ctx, owner(ctx))
				out := &mountsOutput{}
				out.Body.Mounts = list
				return out, err
			})
		create := op("mount-create", http.MethodPost, "", "Mount external storage", side.write)
		create.DefaultStatus = 201
		register(s, create, side.write,
			func(ctx context.Context, in *mountCreateInput) (*mountOutput, error) {
				m, err := s.mounts.Save(ctx, actor(principal(ctx)), owner(ctx), 0, in.Body, side.admin)
				return &mountOutput{Body: m}, err
			})
		register(s, op("mount-update", http.MethodPut, "/{id}", "Change a mount (secrets left out are kept)", side.write), side.write,
			func(ctx context.Context, in *mountUpdateInput) (*mountOutput, error) {
				m, err := s.mounts.Save(ctx, actor(principal(ctx)), owner(ctx), in.ID, in.Body, side.admin)
				return &mountOutput{Body: m}, err
			})
		register(s, op("mount-delete", http.MethodDelete, "/{id}", "Remove a mount (the storage is untouched)", side.write), side.write,
			func(ctx context.Context, in *idPath) (*empty, error) {
				return &empty{}, s.mounts.Delete(ctx, actor(principal(ctx)), owner(ctx), in.ID)
			})
		register(s, op("mount-check", http.MethodPost, "/{id}/check", "Try a mount", side.access), side.access,
			func(ctx context.Context, in *idPath) (*checkOutput, error) {
				st, err := s.mounts.Check(ctx, owner(ctx), in.ID)
				out := &checkOutput{}
				out.Body.Status = st
				return out, err
			})
		register(s, op("mount-connect", http.MethodPost, "/{id}/connect", "The provider's consent address (cloud drives)", side.write), side.write,
			func(ctx context.Context, in *idPath) (*connectOutput, error) {
				u, err := s.mounts.Connect(ctx, principal(ctx).User.ID, owner(ctx), in.ID)
				out := &connectOutput{}
				out.Body.URL = u
				return out, err
			})
	}
	// The provider sends the browser back here (a top-level GET, so the
	// session cookie comes with it).
	register(s, huma.Operation{OperationID: "mount-oauth-callback", Method: http.MethodGet, Path: "/mounts/oauth/callback", Tags: tags,
		Summary: "Back from a cloud drive's consent page", DefaultStatus: http.StatusFound}, Browser,
		func(ctx context.Context, in *oauthCallbackInput) (*redirectOutput, error) {
			p := principal(ctx)
			if in.Error != "" {
				// Escaped: the text is whatever the link carried, and
				// unescaped it could add parameters of its own to the
				// page's address ("&connected=...") or a fragment.
				return &redirectOutput{Status: http.StatusFound, Location: "/settings/storage?error=" + url.QueryEscape(in.Error)}, nil
			}
			// An everyone's storage is finished by an admin only: asked
			// of the database, not of the account kept in memory (this
			// operation is not an admin's, so resolve read it from there).
			row, err := s.users.FreshRow(ctx, p.User.ID)
			if err != nil {
				return nil, err
			}
			isAdmin := row != nil && row.DisabledAt == nil && row.IsAdmin
			back, err := s.mounts.Finish(ctx, p.User.ID, isAdmin, in.State, in.Code)
			if err != nil {
				return nil, err
			}
			return &redirectOutput{Status: http.StatusFound, Location: back}, nil
		})
}
