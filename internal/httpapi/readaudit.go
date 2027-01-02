package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/audit"
	"hearth/internal/readaudit"
)

// Administration, Audit, beyond the log (docs/plans/organisations.md,
// O6): the audit of reads (who opened or downloaded what, for the people
// a policy with "Audit reads" covers), how long audit entries are kept,
// exports of either as CSV or JSON Lines, and the check of the log's hash
// chain. Admins only; every export and check is recorded in the log.

type readsInput struct {
	Before   int64  `query:"before" minimum:"0" default:"0"`
	Username string `query:"username" maxLength:"254"`
	Kind     string `query:"kind" enum:",file,mail,contact,event" default:""`
	Q        string `query:"q" maxLength:"200" doc:"Words in who, what or from where"`
	Offset   int    `query:"offset" minimum:"0" default:"0" doc:"Reads to pass over, for a page further on"`
	Limit    int    `query:"limit" minimum:"1" maximum:"200" default:"100"`
}

type readsOutput struct {
	Body struct {
		Reads []readaudit.Read `json:"reads"`
		Total int64            `json:"total"`
	}
}

type auditSettingsOutput struct {
	Body struct {
		// KeepDays: how long entries are kept (the log's and the
		// reads'); 0 for always.
		KeepDays int `json:"keepDays"`
	}
}

type auditSettingsInput struct {
	Body struct {
		KeepDays int `json:"keepDays" minimum:"0" maximum:"36500"`
	}
}

type auditExportInput struct {
	What   string `query:"what" enum:"log,reads" default:"log"`
	Format string `query:"format" enum:"csv,jsonl" default:"csv"`
	From   string `query:"from" required:"true" pattern:"^[0-9]{4}-[0-9]{2}-[0-9]{2}$" doc:"The first day (UTC)"`
	To     string `query:"to" required:"true" pattern:"^[0-9]{4}-[0-9]{2}-[0-9]{2}$" doc:"The last day (UTC), included"`
}

type auditVerifyOutput struct {
	Body audit.ChainReport
}

func (s *Server) registerReadAudit() {
	tags := []string{"Administration"}

	register(s, huma.Operation{OperationID: "admin-audit-reads", Method: http.MethodGet, Path: "/admin/audit/reads", Tags: tags,
		Summary: "The audit of reads, newest first"}, Admin,
		func(ctx context.Context, in *readsInput) (*readsOutput, error) {
			list, total, err := s.reads.List(ctx, readaudit.Query{Before: in.Before, Username: in.Username, Kind: in.Kind, Words: in.Q, Offset: in.Offset, Limit: in.Limit})
			out := &readsOutput{}
			out.Body.Reads, out.Body.Total = list, total
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-audit-settings", Method: http.MethodGet, Path: "/admin/audit/settings", Tags: tags,
		Summary: "How long audit entries are kept"}, Admin,
		func(ctx context.Context, _ *empty) (*auditSettingsOutput, error) {
			out := &auditSettingsOutput{}
			var err error
			out.Body.KeepDays, err = s.reads.KeepDays(ctx)
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-audit-settings-set", Method: http.MethodPut, Path: "/admin/audit/settings", Tags: tags,
		Summary: "Set how long audit entries are kept (0: always)"}, AdminFresh,
		func(ctx context.Context, in *auditSettingsInput) (*empty, error) {
			return &empty{}, s.reads.SetKeepDays(ctx, actor(principal(ctx)), in.Body.KeepDays)
		})

	register(s, huma.Operation{OperationID: "admin-audit-verify", Method: http.MethodPost, Path: "/admin/audit/verify", Tags: tags,
		Summary: "Check the audit log's hash chain"}, Admin,
		func(ctx context.Context, _ *empty) (*auditVerifyOutput, error) {
			rep, err := s.reads.Verify(ctx, actor(principal(ctx)))
			return &auditVerifyOutput{Body: rep}, err
		})

	register(s, huma.Operation{OperationID: "admin-audit-export", Method: http.MethodGet, Path: "/admin/audit/export", Tags: tags,
		Summary:   "The log or the reads between two days, as CSV or JSON Lines",
		Responses: map[string]*huma.Response{"200": {Description: "The export", Content: map[string]*huma.MediaType{"text/csv": {}, "application/jsonl": {}}}}}, Admin,
		func(ctx context.Context, in *auditExportInput) (*huma.StreamResponse, error) {
			from, err1 := time.Parse(time.DateOnly, in.From)
			to, err2 := time.Parse(time.DateOnly, in.To)
			x := readaudit.Export{What: in.What, Format: in.Format, From: from, To: to.Add(24 * time.Hour)}
			if err1 != nil || err2 != nil {
				x.To = x.From
			}
			if err := x.Check(); err != nil {
				return nil, err
			}
			if err := s.reads.Audited(ctx, actor(principal(ctx)), x); err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				typ := map[string]string{readaudit.FormatCSV: "text/csv; charset=utf-8", readaudit.FormatJSONL: "application/jsonl"}[x.Format]
				hctx.SetHeader("Content-Type", typ)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", x.Name()))
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetStatus(http.StatusOK)
				if err := s.reads.Write(hctx.Context(), hctx.BodyWriter(), x); err != nil {
					s.log.WarnContext(hctx.Context(), "audit export stopped", "err", err)
					// An answer that ends in order would pass for the whole log.
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})
}
