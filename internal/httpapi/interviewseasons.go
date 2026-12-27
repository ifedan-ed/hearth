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
	register(s, create, Member, func(ctx context.Context, in *struct {
		Body struct {
			Title string `json:"title" minLength:"1" maxLength:"200"`
		}
	}) (*body[interviews.Season], error) {
		return out(s.interviews.NewSeason(ctx, me(ctx), in.Body.Title))
	})
	register(s, op("interview-season", http.MethodGet, "/interview-seasons/{id}", "A season: its days, and its applicants with where each stands"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Season], error) {
			return out(s.interviews.Season(ctx, me(ctx), in.ID))
		})
	register(s, op("interview-season-save", http.MethodPut, "/interview-seasons/{id}", "Name a season, and say until when a date can be changed"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body interviews.SeasonSettings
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

	// The season's score list (internal/interviews, ranking.go).
	register(s, op("interview-ranking", http.MethodGet, "/interview-seasons/{id}/scores", "A season's applicants with their average, in your order; without names while they are hidden on one of its days"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Ranking], error) {
			return out(s.interviews.Ranking(ctx, me(ctx), in.ID))
		})
	register(s, op("interview-rank", http.MethodPut, "/interview-seasons/{id}/scores/order", "Put an applicant at a place in that order"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body struct {
				Key   int64 `json:"key"`
				To    int   `json:"to" minimum:"1" maximum:"500"`
				Blind bool  `json:"blind" doc:"Whether the names were hidden in the list the key is from"`
			}
		}) (*body[interviews.Ranking], error) {
			return out(s.interviews.Rank(ctx, me(ctx), in.ID, in.Body.Key, in.Body.To, in.Body.Blind))
		})
	register(s, op("interview-ranking-names", http.MethodDelete, "/interview-seasons/{id}/scores/blind", "Show the names on the list and on every day of the season"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Ranking], error) {
			return out(s.interviews.ShowNames(ctx, me(ctx), principal(ctx).User.Username, in.ID))
		})
	register(s, withBytes("The scores", []string{scoresType}, op("interview-ranking-file", http.MethodGet, "/interview-seasons/{id}/scores.xlsx", "The list as an Excel file, as it is shown")), Member,
		func(ctx context.Context, in *interviewID) (*huma.StreamResponse, error) {
			return scoresFile(ctx, s.interviews.RankingFile, me(ctx), in.ID)
		})

	// Applicants choosing their date (internal/interviews, dates.go).
	register(s, op("interview-season-places", http.MethodPut, "/interview-seasons/{id}/days/{day}", "Open a day to applicants with a number of places; 0 closes it"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Day  int64 `path:"day"`
			Body struct {
				Places int `json:"places" minimum:"0" maximum:"100"`
			}
		}) (*body[interviews.Season], error) {
			return out(s.interviews.SetPlaces(ctx, me(ctx), in.ID, in.Day, in.Body.Places))
		})
	register(s, op("interview-season-invite", http.MethodPost, "/interview-seasons/{id}/invite", "Mail applicants the link to choose their date: all who have neither, or one again"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body struct {
				Applicant int64 `json:"applicant,omitempty"`
			}
		}) (*body[interviews.InviteSent], error) {
			return out(s.interviews.Invite(ctx, me(ctx), in.ID, in.Body.Applicant))
		})
	register(s, op("interview-season-link", http.MethodPost, "/interview-seasons/{id}/applicants/{applicant}/link", "Give an applicant another link to choose by; the old one opens nothing"), Member,
		func(ctx context.Context, in *interviewListedPath) (*body[interviews.Season], error) {
			return out(s.interviews.NewDatesLink(ctx, me(ctx), in.ID, in.Applicant))
		})
	register(s, op("interview-changes-seen", http.MethodDelete, "/interviews/{id}/changes", "Take away what the day says about who came and left"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Day], error) {
			return out(s.interviews.SeenChanges(ctx, me(ctx), in.ID))
		})

	register(s, op("interview-dates", http.MethodGet, "/interview-dates/{token}", "The days an applicant can choose, by their link"), Public,
		func(ctx context.Context, in *interviewLinkPath) (*body[interviews.Dates], error) {
			return out(s.interviews.Dates(ctx, in.Token))
		})
	register(s, op("interview-dates-choose", http.MethodPut, "/interview-dates/{token}", "Choose a day, or change to it; wait: wait for it when it is full"), Public,
		func(ctx context.Context, in *struct {
			Token string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
			Body  struct {
				Day  int64 `json:"day"`
				Wait bool  `json:"wait,omitempty"`
			}
		}) (*body[interviews.Dates], error) {
			return out(s.interviews.Choose(ctx, in.Token, in.Body.Day, in.Body.Wait))
		})
	register(s, op("interview-dates-stop", http.MethodDelete, "/interview-dates/{token}/wait", "Wait for no day any longer"), Public,
		func(ctx context.Context, in *interviewLinkPath) (*body[interviews.Dates], error) {
			return out(s.interviews.StopWaiting(ctx, in.Token))
		})
	register(s, op("interview-dates-cancel", http.MethodDelete, "/interview-dates/{token}", "Say that you do not come"), Public,
		func(ctx context.Context, in *interviewLinkPath) (*body[interviews.Dates], error) {
			return out(s.interviews.Decline(ctx, in.Token))
		})
}
