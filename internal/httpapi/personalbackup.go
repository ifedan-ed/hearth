package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/backup/personal"
	"hearth/internal/storage/external"
)

type personalBackupsOutput struct {
	Body struct {
		Backups []personal.PersonalBackup `json:"backups"`
		Kinds   []external.Kind           `json:"kinds"`
	}
}

type personalBackupOutput struct{ Body personal.PersonalBackup }

type personalBackupCreate struct{ Body personal.PersonalBackupInput }

type personalBackupUpdate struct {
	ID   int64 `path:"id"`
	Body personal.PersonalBackupInput
}

// registerPersonalBackup is Settings, Backups (internal/backup/personal):
// a person's copies of their own files to their own storage. Every
// operation is on the person's own backups only; another's id is "not
// found".
func (s *Server) registerPersonalBackup() {
	tags := []string{"Personal backups"}
	register(s, huma.Operation{OperationID: "personal-backups", Method: http.MethodGet, Path: "/me/backups", Tags: tags,
		Summary: "One's backups to one's own storage, and the kinds of storage"}, Member,
		func(ctx context.Context, _ *empty) (*personalBackupsOutput, error) {
			list, err := s.personal.List(ctx, principal(ctx).User.ID)
			out := &personalBackupsOutput{}
			out.Body.Backups, out.Body.Kinds = list, personal.Kinds()
			return out, err
		})
	create := huma.Operation{OperationID: "personal-backup-create", Method: http.MethodPost, Path: "/me/backups", Tags: tags,
		Summary: "Add a backup of one's files", DefaultStatus: http.StatusCreated}
	register(s, create, MemberFresh,
		func(ctx context.Context, in *personalBackupCreate) (*personalBackupOutput, error) {
			b, err := s.personal.Save(ctx, fuser(principal(ctx)), 0, in.Body)
			return &personalBackupOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "personal-backup-update", Method: http.MethodPut, Path: "/me/backups/{id}", Tags: tags,
		Summary: "Change a backup (secrets left out are kept)"}, MemberFresh,
		func(ctx context.Context, in *personalBackupUpdate) (*personalBackupOutput, error) {
			b, err := s.personal.Save(ctx, fuser(principal(ctx)), in.ID, in.Body)
			return &personalBackupOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "personal-backup-delete", Method: http.MethodDelete, Path: "/me/backups/{id}", Tags: tags,
		Summary: "Remove a backup (the copies at the target stay)"}, MemberFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.personal.Delete(ctx, principal(ctx).User.ID, in.ID)
		})
	register(s, huma.Operation{OperationID: "personal-backup-check", Method: http.MethodPost, Path: "/me/backups/{id}/check", Tags: tags,
		Summary: "Try a backup's target"}, Member,
		func(ctx context.Context, in *idPath) (*checkOutput, error) {
			st, err := s.personal.Check(ctx, principal(ctx).User.ID, in.ID)
			out := &checkOutput{}
			out.Body.Status = st
			return out, err
		})
	register(s, huma.Operation{OperationID: "personal-backup-run", Method: http.MethodPost, Path: "/me/backups/{id}/run", Tags: tags,
		Summary: "Back up now", DefaultStatus: http.StatusAccepted}, Member,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.personal.RunNow(ctx, principal(ctx).User.ID, in.ID)
		})
	register(s, huma.Operation{OperationID: "personal-backup-connect", Method: http.MethodPost, Path: "/me/backups/{id}/connect", Tags: tags,
		Summary: "The provider's consent address (Google Drive, OneDrive)"}, MemberFresh,
		func(ctx context.Context, in *idPath) (*connectOutput, error) {
			u, err := s.mounts.ConnectFor(ctx, "personal-backup", principal(ctx).User.ID, in.ID)
			out := &connectOutput{}
			out.Body.URL = u
			return out, err
		})
}
