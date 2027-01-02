package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/interviews"
)

// An interview day's scores and applications (internal/interviews,
// scores.go and application.go, which have every rule).

type interviewSheetPath struct {
	Token     string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
	Applicant int64  `path:"applicant" minimum:"1"`
}

type interviewFileUpload struct {
	ID     int64 `path:"id"`
	Person int64 `path:"person"`
	streamBody
}

const scoresType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// scoresFile answers with the workbook that of writes, of a day or a season.
func scoresFile(ctx context.Context, of func(ctx context.Context, owner, id int64) (func(io.Writer) error, error), owner, id int64) (*huma.StreamResponse, error) {
	write, err := of(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		hctx.SetHeader("Content-Type", scoresType)
		// Not the day's name, which can be an applicant's.
		hctx.SetHeader("Content-Disposition", contentDisposition("attachment", "Scores.xlsx"))
		hctx.SetHeader("Cache-Control", "no-store")
		hctx.SetStatus(http.StatusOK)
		if err := write(hctx.BodyWriter()); err != nil {
			if ctx.Err() == nil {
				slog.ErrorContext(ctx, "interview scores cut short", "id", id, "err", err)
			}
			// An answer that ends in order would pass for the whole file.
			panic(http.ErrAbortHandler)
		}
	}}, nil
}

func (s *Server) registerInterviewScores(op func(id, method, path, summary string) huma.Operation) {
	me := func(ctx context.Context) int64 { return principal(ctx).User.ID }

	register(s, op("interview-scores", http.MethodGet, "/interviews/{id}/scores", "The interviewers' scores of an interview day, without names while they are hidden"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Scores], error) {
			return out(s.interviews.Scores(ctx, me(ctx), in.ID))
		})
	register(s, op("interview-scoring", http.MethodPatch, "/interviews/{id}/scores", "Change how an interview day is scored: its criteria, its two switches, closed or not; what is absent stays"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body interviews.ScoringChange
		}) (*body[interviews.Scores], error) {
			return out(s.interviews.SaveScoring(ctx, me(ctx), principal(ctx).User.Username, in.ID, in.Body))
		})
	register(s, withBytes("The scores", []string{scoresType}, op("interview-scores-file", http.MethodGet, "/interviews/{id}/scores.xlsx", "The scores as an Excel file, as the table shows them")), Member,
		func(ctx context.Context, in *interviewID) (*huma.StreamResponse, error) {
			return scoresFile(ctx, s.interviews.ScoreFile, me(ctx), in.ID)
		})
	register(s, op("interview-application-set", http.MethodPut, "/interviews/{id}/applicants/{person}/application", "Give an applicant their application, a PDF kept in your Files"), Member,
		func(ctx context.Context, in *interviewFileUpload) (*body[interviews.Day], error) {
			if in.size > interviews.MaxApplication {
				return nil, interviews.ErrFileSize
			}
			return out(s.interviews.SetApplication(ctx, me(ctx), in.ID, in.Person, &capped{r: in.body, left: interviews.MaxApplication, tooLarge: interviews.ErrFileSize}))
		})
	register(s, op("interview-application-drop", http.MethodDelete, "/interviews/{id}/applicants/{person}/application", "Take an applicant's application away"), Member,
		func(ctx context.Context, in *interviewPersonPath) (*body[interviews.Day], error) {
			return out(s.interviews.DropApplication(ctx, me(ctx), in.ID, in.Person))
		})

	register(s, op("interview-sheet", http.MethodGet, "/interview/{token}/applicants/{applicant}/sheet", "An interviewer's own sheet on an applicant they meet; the others' once it is sent"), Public,
		func(ctx context.Context, in *interviewSheetPath) (*body[interviews.Sheet], error) {
			return out(s.interviews.Sheet(ctx, in.Token, in.Applicant))
		})
	register(s, op("interview-sheet-save", http.MethodPut, "/interview/{token}/applicants/{applicant}/sheet", "Save it; done sends it"), Public,
		func(ctx context.Context, in *struct {
			Token     string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
			Applicant int64  `path:"applicant" minimum:"1"`
			Body      interviews.SheetChange
		}) (*body[interviews.Sheet], error) {
			return out(s.interviews.SaveSheet(ctx, in.Token, in.Applicant, in.Body))
		})
	register(s, withBytes("The PDF", []string{"application/pdf"}, op("interview-application", http.MethodGet, "/interview/{token}/applicants/{applicant}/application", "An applicant's application, for an interviewer who meets them")), Public,
		func(ctx context.Context, in *interviewSheetPath) (*huma.StreamResponse, error) {
			r, size, err := s.interviews.Application(ctx, in.Token, in.Applicant)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer r.Close()
				hctx.SetHeader("Content-Type", "application/pdf")
				hctx.SetHeader("Content-Disposition", contentDisposition("inline", "Application.pdf"))
				hctx.SetHeader("Content-Length", strconv.FormatInt(size, 10))
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				hctx.SetStatus(http.StatusOK)
				if n, _ := io.CopyN(hctx.BodyWriter(), r, size); n < size {
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})
}
