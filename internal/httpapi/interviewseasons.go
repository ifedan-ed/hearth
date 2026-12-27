package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/interviews"
)

// Interview seasons (internal/interviews, season.go): interview days that
// belong together, with one list of applicants, for their organiser.

type interviewSeasonsOutput struct {
	Body struct {
		Seasons []interviews.SeasonBrief `json:"seasons"`
	}
}

type interviewListedPath struct {
	ID        int64 `path:"id"`
	Applicant int64 `path:"applicant"`
}

func (s *Server) registerInterviewSeasons(op func(id, method, path, summary string) huma.Operation) {
	me := func(ctx context.Context) int64 { return principal(ctx).User.ID }

	register(s, op("interview-seasons", http.MethodGet, "/interview-seasons", "Your interview seasons, the latest first"), Member,
		func(ctx context.Context, _ *empty) (*interviewSeasonsOutput, error) {
			list, err := s.interviews.Seasons(ctx, me(ctx))
			o := &interviewSeasonsOutput{}
			o.Body.Seasons = list
			return o, err
		})
	create := op("interview-season-create", http.MethodPost, "/interview-seasons", "Begin a season")
	create.DefaultStatus = http.StatusCreated
	register(s, create, Member, func(ctx context.Context, in *struct{ Body interviews.SeasonTitle }) (*body[interviews.Season], error) {
		return out(s.interviews.NewSeason(ctx, me(ctx), in.Body.Title))
	})
	register(s, op("interview-season", http.MethodGet, "/interview-seasons/{id}", "A season: its days, and its applicants with where each stands"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Season], error) {
			return out(s.interviews.Season(ctx, me(ctx), in.ID))
		})
	register(s, op("interview-season-save", http.MethodPut, "/interview-seasons/{id}", "Name a season"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body interviews.SeasonTitle
		}) (*body[interviews.Season], error) {
			return out(s.interviews.SaveSeason(ctx, me(ctx), in.ID, in.Body))
		})
	register(s, op("interview-season-delete", http.MethodDelete, "/interview-seasons/{id}", "Delete a season and its list; its days stay, each by itself"), Member,
		func(ctx context.Context, in *interviewID) (*empty, error) {
			return &empty{}, s.interviews.DeleteSeason(ctx, me(ctx), principal(ctx).User.Username, in.ID)
		})
	register(s, op("interview-season-add", http.MethodPost, "/interview-seasons/{id}/applicants", "Add applicants to the list; one whose address is there already is left out"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body struct {
				People []interviews.Named `json:"people" minItems:"1" maxItems:"500"`
			}
		}) (*body[interviews.Season], error) {
			return out(s.interviews.AddListed(ctx, me(ctx), in.ID, in.Body.People))
		})
	register(s, op("interview-season-applicant", http.MethodPut, "/interview-seasons/{id}/applicants/{applicant}", "Change an applicant on the list, put them on a day, or say that they do not come"), Member,
		func(ctx context.Context, in *struct {
			ID        int64 `path:"id"`
			Applicant int64 `path:"applicant"`
			Body      interviews.ListedChange
		}) (*body[interviews.Season], error) {
			return out(s.interviews.SaveListed(ctx, me(ctx), in.ID, in.Applicant, in.Body))
		})
	register(s, op("interview-season-applicant-delete", http.MethodDelete, "/interview-seasons/{id}/applicants/{applicant}", "Delete an applicant from the list and from the season's days"), Member,
		func(ctx context.Context, in *interviewListedPath) (*body[interviews.Season], error) {
			return out(s.interviews.DeleteListed(ctx, me(ctx), in.ID, in.Applicant))
		})
	register(s, op("interview-day-season", http.MethodPut, "/interviews/{id}/season", "Put an interview day into a season; 0 takes it out"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body struct {
				Season int64 `json:"season"`
			}
		}) (*body[interviews.Day], error) {
			return out(s.interviews.PutInSeason(ctx, me(ctx), in.ID, in.Body.Season))
		})
}
