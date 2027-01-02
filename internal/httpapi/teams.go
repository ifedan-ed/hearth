package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/teams"
	"hearth/internal/users"
)

func teamActor(p *Principal) teams.Actor {
	name := p.User.DisplayName
	if name == "" {
		name = p.User.Username
	}
	return teams.Actor{ID: p.User.ID, Name: name, Guest: p.User.Kind == users.KindGuest}
}

type teamsOutput struct {
	Body struct {
		Teams []teams.Team `json:"teams"`
	}
}

type teamInput struct {
	Body struct {
		Name        string `json:"name" maxLength:"64"`
		Description string `json:"description,omitempty" maxLength:"500"`
	}
}

type teamUpdateInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name string `json:"name" maxLength:"64"`
		// Left out, the description stays.
		Description *string `json:"description,omitempty" maxLength:"500"`
	}
}

type teamOutput struct {
	Body struct {
		Team    teams.Team         `json:"team"`
		Members []teams.MemberInfo `json:"members"`
	}
}

type memberInput struct {
	ID     int64 `path:"id"`
	UserID int64 `path:"userId"`
	Body   struct {
		Role string `json:"role" enum:"owner,admin,member"`
	}
}

type memberPath struct {
	ID     int64 `path:"id"`
	UserID int64 `path:"userId"`
}

type peopleInput struct {
	Q string `query:"q" maxLength:"100"`
}

type peopleOutput struct {
	Body struct {
		People []users.Person `json:"people"`
	}
}

func (s *Server) teamOut(ctx context.Context, p *Principal, id int64) (*teamOutput, error) {
	t, m, err := s.teams.Get(ctx, teamActor(p), id)
	if err != nil {
		return nil, err
	}
	out := &teamOutput{}
	out.Body.Team, out.Body.Members = t, m
	return out, nil
}

func (s *Server) registerTeams() {
	tags := []string{"Teams"}
	register(s, huma.Operation{OperationID: "teams", Method: http.MethodGet, Path: "/teams", Tags: tags,
		Summary: "The teams one is in"}, Browser,
		func(ctx context.Context, _ *empty) (*teamsOutput, error) {
			list, err := s.teams.Mine(ctx, principal(ctx).User.ID)
			out := &teamsOutput{}
			out.Body.Teams = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "team-create", Method: http.MethodPost, Path: "/teams", Tags: tags,
		Summary: "Make a team", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *teamInput) (*teamOutput, error) {
			p := principal(ctx)
			t, err := s.teams.Create(ctx, teamActor(p), in.Body.Name, in.Body.Description)
			if err != nil {
				return nil, err
			}
			return s.teamOut(ctx, p, t.ID)
		})

	register(s, huma.Operation{OperationID: "team", Method: http.MethodGet, Path: "/teams/{id}", Tags: tags,
		Summary: "A team and its members"}, Browser,
		func(ctx context.Context, in *idPath) (*teamOutput, error) {
			return s.teamOut(ctx, principal(ctx), in.ID)
		})

	register(s, huma.Operation{OperationID: "team-update", Method: http.MethodPatch, Path: "/teams/{id}", Tags: tags,
		Summary: "Rename a team or change its description"}, Member,
		func(ctx context.Context, in *teamUpdateInput) (*teamOutput, error) {
			p := principal(ctx)
			was, _, err := s.teams.Get(ctx, teamActor(p), in.ID)
			if err != nil {
				return nil, err
			}
			if err := s.teams.Update(ctx, teamActor(p), in.ID, in.Body.Name, sent(in.Body.Description, was.Description)); err != nil {
				return nil, err
			}
			return s.teamOut(ctx, p, in.ID)
		})

	register(s, huma.Operation{OperationID: "team-delete", Method: http.MethodDelete, Path: "/teams/{id}", Tags: tags,
		Summary: "Delete a team (owner)"}, Member,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.teams.Delete(ctx, teamActor(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "team-member-set", Method: http.MethodPut, Path: "/teams/{id}/members/{userId}", Tags: tags,
		Summary: "Add someone to a team or change their role"}, Member,
		func(ctx context.Context, in *memberInput) (*teamOutput, error) {
			p := principal(ctx)
			if err := s.teams.SetMember(ctx, teamActor(p), in.ID, in.UserID, in.Body.Role); err != nil {
				return nil, err
			}
			return s.teamOut(ctx, p, in.ID)
		})

	// Guests may leave a team, so Browser; the service decides who may
	// remove whom.
	register(s, huma.Operation{OperationID: "team-member-remove", Method: http.MethodDelete, Path: "/teams/{id}/members/{userId}", Tags: tags,
		Summary: "Remove someone from a team, or leave it"}, Browser,
		func(ctx context.Context, in *memberPath) (*empty, error) {
			return &empty{}, s.teams.RemoveMember(ctx, teamActor(principal(ctx)), in.ID, in.UserID)
		})

	register(s, huma.Operation{OperationID: "people", Method: http.MethodGet, Path: "/people", Tags: tags,
		Summary: "Find people by name (not for guests)"}, Member,
		func(ctx context.Context, in *peopleInput) (*peopleOutput, error) {
			list, err := s.users.SearchPeople(ctx, in.Q, 20)
			out := &peopleOutput{}
			out.Body.People = list
			return out, err
		})
}
