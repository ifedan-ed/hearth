package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/backup"
)

type backupStatusOutput struct{ Body backup.Overview }

type backupPlaceInput struct{ Body backup.PlaceChange }

type backupPlacePath struct {
	ID int64 `path:"id" minimum:"1"`
}

type backupPlaceChangeInput struct {
	backupPlacePath
	Body backup.PlaceChange
}

// backupAt names the place whose backups are read; left out, the first.
type backupAt struct {
	Place int64 `query:"place"`
}

type backupSettingsInput struct{ Body backup.Plan }

type backupRunSummary struct {
	Run     string    `json:"run"`
	Started time.Time `json:"started"`
}

type backupRunsOutput struct {
	Body struct {
		Runs []backupRunSummary `json:"runs"`
	}
}

type backupRunPath struct {
	backupAt
	Run string `path:"run" maxLength:"40"`
}

type backupRunOutput struct{ Body backup.RunDetail }

type backupBrowseInput struct {
	backupAt
	Run     string `path:"run" maxLength:"40"`
	Storage string `query:"storage" maxLength:"40" required:"true"`
	Path    string `query:"path" maxLength:"4096"`
}

type backupBrowseOutput struct {
	Body struct {
		Entries []backup.SnapshotEntry `json:"entries"`
	}
}

type backupMailInput struct{ Body backup.MailPlan }

type backupRestoreInput struct{ Body backup.RestoreAsk }

type backupKitOutput struct {
	ContentDisposition string `header:"Content-Disposition"`
	Body               backup.RestoreKit
}

// registerBackup is Administration, Backups (internal/backup): where
// backups go, when, what is kept, the weekly test, restores and the
// restore kit. Changes need a recent confirmation; so does the kit, which
// holds the places' secrets.
func (s *Server) registerBackup() {
	tags := []string{"Backups"}
	status := func(ctx context.Context) (*backupStatusOutput, error) {
		st, err := s.backup.Status(ctx)
		return &backupStatusOutput{Body: st}, err
	}
	register(s, huma.Operation{OperationID: "admin-backups", Method: http.MethodGet, Path: "/admin/backups", Tags: tags,
		Summary: "The backup's settings, what it holds, the next runs and the history"}, Admin,
		func(ctx context.Context, _ *empty) (*backupStatusOutput, error) { return status(ctx) })
	register(s, huma.Operation{OperationID: "admin-backups-place-add", Method: http.MethodPost, Path: "/admin/backups/places", Tags: tags,
		Summary: "Add a place backups go to"}, AdminFresh,
		func(ctx context.Context, in *backupPlaceInput) (*backupStatusOutput, error) {
			if err := s.backup.SavePlace(ctx, 0, in.Body); err != nil {
				return nil, err
			}
			return status(ctx)
		})
	register(s, huma.Operation{OperationID: "admin-backups-place-change", Method: http.MethodPut, Path: "/admin/backups/places/{id}", Tags: tags,
		Summary: "Change a place backups go to (secrets left out are kept)"}, AdminFresh,
		func(ctx context.Context, in *backupPlaceChangeInput) (*backupStatusOutput, error) {
			if err := s.backup.SavePlace(ctx, in.ID, in.Body); err != nil {
				return nil, err
			}
			return status(ctx)
		})
	register(s, huma.Operation{OperationID: "admin-backups-place-remove", Method: http.MethodDelete, Path: "/admin/backups/places/{id}", Tags: tags,
		Summary: "Back up to a place no more (what is stored there stays)"}, AdminFresh,
		func(ctx context.Context, in *backupPlacePath) (*backupStatusOutput, error) {
			if err := s.backup.RemovePlace(ctx, in.ID); err != nil {
				return nil, err
			}
			return status(ctx)
		})
	register(s, huma.Operation{OperationID: "admin-backups-settings", Method: http.MethodPut, Path: "/admin/backups/settings", Tags: tags,
		Summary: "The schedule, what is kept, the weekly test, the key copy and the limits"}, AdminFresh,
		func(ctx context.Context, in *backupSettingsInput) (*backupStatusOutput, error) {
			if _, err := s.backup.SetSchedule(ctx, in.Body); err != nil {
				return nil, err
			}
			return status(ctx)
		})
	register(s, huma.Operation{OperationID: "admin-backups-check", Method: http.MethodPost, Path: "/admin/backups/places/{id}/check", Tags: tags,
		Summary: "Try a place: make its repositories if new and open them"}, Admin,
		func(ctx context.Context, in *backupPlacePath) (*checkOutput, error) {
			st, err := s.backup.Check(ctx, in.ID)
			out := &checkOutput{}
			out.Body.Status = st
			return out, err
		})
	queued := func(op huma.Operation) huma.Operation { op.DefaultStatus = http.StatusAccepted; return op }
	register(s, queued(huma.Operation{OperationID: "admin-backups-run", Method: http.MethodPost, Path: "/admin/backups/run", Tags: tags,
		Summary: "Back up now"}), Admin,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.backup.BackUpNow(ctx, principal(ctx).User.ID)
		})
	register(s, huma.Operation{OperationID: "admin-backups-mail", Method: http.MethodPut, Path: "/admin/backups/mail", Tags: tags,
		Summary: "Whether and when Hearth Mail's mail is backed up"}, AdminFresh,
		func(ctx context.Context, in *backupMailInput) (*backupStatusOutput, error) {
			if err := s.backup.SetMail(ctx, in.Body); err != nil {
				return nil, err
			}
			return status(ctx)
		})
	register(s, queued(huma.Operation{OperationID: "admin-backups-mail-run", Method: http.MethodPost, Path: "/admin/backups/mail/run", Tags: tags,
		Summary: "Back up the mail now"}), Admin,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.backup.BackUpMailNow(ctx, principal(ctx).User.ID)
		})
	register(s, queued(huma.Operation{OperationID: "admin-backups-test", Method: http.MethodPost, Path: "/admin/backups/test", Tags: tags,
		Summary: "Run the restore test now, at the place whose turn it is"}), Admin,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.backup.TestNow(ctx, principal(ctx).User.ID)
		})
	register(s, huma.Operation{OperationID: "admin-backups-runs", Method: http.MethodGet, Path: "/admin/backups/runs", Tags: tags,
		Summary: "The finished backups at a place, newest first"}, Admin,
		func(ctx context.Context, in *backupAt) (*backupRunsOutput, error) {
			snaps, err := s.backup.Runs(ctx, in.Place)
			out := &backupRunsOutput{}
			out.Body.Runs = make([]backupRunSummary, 0, len(snaps))
			for _, sn := range snaps {
				out.Body.Runs = append(out.Body.Runs, backupRunSummary{Run: sn.Tag("run"), Started: sn.Time})
			}
			return out, err
		})
	register(s, huma.Operation{OperationID: "admin-backups-run-info", Method: http.MethodGet, Path: "/admin/backups/runs/{run}", Tags: tags,
		Summary: "One backup: its parts, and whose files it holds"}, Admin,
		func(ctx context.Context, in *backupRunPath) (*backupRunOutput, error) {
			info, err := s.backup.RunInfo(ctx, in.Place, in.Run)
			return &backupRunOutput{Body: info}, err
		})
	register(s, huma.Operation{OperationID: "admin-backups-browse", Method: http.MethodGet, Path: "/admin/backups/runs/{run}/browse", Tags: tags,
		Summary: "A folder of a person's files, a team folder or a library in one backup"}, Admin,
		func(ctx context.Context, in *backupBrowseInput) (*backupBrowseOutput, error) {
			list, err := s.backup.Browse(ctx, in.Place, in.Run, in.Storage, in.Path)
			out := &backupBrowseOutput{}
			out.Body.Entries = list
			return out, err
		})
	register(s, queued(huma.Operation{OperationID: "admin-backups-restore", Method: http.MethodPost, Path: "/admin/backups/restore", Tags: tags,
		Summary: "Restore a person's files or one folder into a new folder of a person's files"}), AdminFresh,
		func(ctx context.Context, in *backupRestoreInput) (*empty, error) {
			return &empty{}, s.backup.QueueRestore(ctx, principal(ctx).User.ID, in.Body)
		})
	register(s, huma.Operation{OperationID: "admin-backups-kit", Method: http.MethodGet, Path: "/admin/backups/kit", Tags: tags,
		Summary: "The restore kit: every place the backup is at and how to open it, for restoring without this server"}, AdminFresh,
		func(ctx context.Context, _ *empty) (*backupKitOutput, error) {
			k, err := s.backup.Kit(ctx)
			if err != nil {
				return nil, err
			}
			return &backupKitOutput{ContentDisposition: `attachment; filename="hearth-restore-kit.json"`, Body: k}, nil
		})
}
