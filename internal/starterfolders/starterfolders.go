// Package starterfolders makes the folders every new account starts with
// (Administration, Files, "Folders for new accounts"; Documents, Photos,
// Music and Videos until an admin changes the list).
//
// They are ordinary folders at the top of the person's own files: no
// flag, no protection, deleted and renamed like any other. What makes
// them "starter" folders is only when they are made: once, right after
// the account is saved, by whichever path made it (users.OnMade). The
// account is recorded before the first folder is made
// (starter_folders_made), so the making never runs twice and a folder
// its owner deleted never comes back. Accounts that existed before the
// setting get nothing.
//
// The names a module keeps at the top of everyone's files (the Copilot's
// folder, Notes' Notebooks: files.Service.Reserved) are refused: such a
// folder would be kept, not ordinary, the moment it existed. Folders an
// app makes when first used and leaves ordinary (Photos' backups go to
// /Photos, Mail attachments, Copilot uploads, Forms, References, Deck)
// may be listed: the app then finds its folder already there and uses
// it, so nothing is made twice.
package starterfolders

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/users"
)

// MaxFolders is the most names the list takes: a starting point for a
// person's files, not a tree.
const MaxFolders = 20

// NewAccountFolders is the admins' list of folders for new accounts.
type NewAccountFolders struct {
	// Names are the folders made at the top of a new member's files, in
	// this order. Empty: none.
	Names []string `json:"names" maxItems:"20" doc:"Folders made at the top of each new member's files; empty for none"`
}

// Service reads and writes the list and makes the folders.
type Service struct {
	pool  *pgxpool.Pool
	files *files.Service
	log   *slog.Logger
}

// New makes the Service.
func New(pool *pgxpool.Pool, fs *files.Service, log *slog.Logger) *Service {
	return &Service{pool: pool, files: fs, log: log}
}

// Settings reads the list.
func (s *Service) Settings(ctx context.Context) (NewAccountFolders, error) {
	names, err := store.New(s.pool).GetStarterFolderSettings(ctx)
	if db.NotFound(err) {
		// Only a database emptied by the tests lacks the row the migration
		// writes (Documents, Photos, Music, Videos): their accounts start with empty files,
		// as before the setting, unless a test sets a list.
		return NewAccountFolders{Names: []string{}}, nil
	}
	if err != nil {
		return NewAccountFolders{}, err
	}
	return NewAccountFolders{Names: names}, nil
}

// SetSettings checks and saves the list, in the audit log, and answers it
// as saved (names trimmed and normalised).
func (s *Service) SetSettings(ctx context.Context, actor audit.Actor, v NewAccountFolders) (NewAccountFolders, error) {
	names, err := s.check(v.Names)
	if err != nil {
		return NewAccountFolders{}, err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SetStarterFolderSettings(ctx, names); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, "admin.starter_folders_changed", audit.Target{}, map[string]any{"names": names})
	})
	return NewAccountFolders{Names: names}, err
}

// check refuses a list that cannot be made as it stands: a name no file
// may have, a reserved one, the same name twice (in any case: Windows
// and macOS clients would see one folder), or too many. It answers the
// names trimmed and in NFC, the form the files layer stores.
func (s *Service) check(in []string) ([]string, error) {
	if len(in) > MaxFolders {
		return nil, fault.Invalid("too_many_folders", "At most 20 folders")
	}
	reserved := s.files.Reserved()
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		name := norm.NFC.String(strings.TrimSpace(raw))
		if !files.ValidName(name) {
			return nil, fault.Invalid("invalid_folder_name", "Not a valid folder name: "+raw)
		}
		if isReserved(name, reserved) {
			return nil, fault.Invalid("reserved_folder_name", name+" is kept for Hearth's own use")
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, fault.Invalid("duplicate_folder_name", name+" is listed twice")
		}
		seen[key] = true
		out = append(out, name)
	}
	return out, nil
}

// Make gives the account userID its folders, the first time it is asked
// for that account (users.OnMade) and never again. Guests get none: they
// work in what is shared with them. A folder already there (made by an
// app first, or a name now reserved) is left as it is; a failure is
// logged and the account stays as it was made, since the person can
// make any folder themselves.
func (s *Service) Make(ctx context.Context, userID int64) {
	if err := s.make(ctx, userID); err != nil {
		s.log.WarnContext(ctx, "starter folders: not made", "user", userID, "err", err)
	}
}

func (s *Service) make(ctx context.Context, userID int64) error {
	q := store.New(s.pool)
	row, err := q.GetUser(ctx, userID)
	if err != nil {
		return err
	}
	if row.Kind == users.KindGuest {
		return nil
	}
	set, err := s.Settings(ctx)
	if err != nil || len(set.Names) == 0 {
		return err
	}
	// Recorded first: a second call, or one after a failure half way,
	// makes nothing, so a folder deleted in between stays deleted.
	if n, err := q.ClaimStarterFolders(ctx, userID); err != nil || n == 0 {
		return err
	}
	u := files.User{ID: row.ID, Username: row.Username}
	reserved := s.files.Reserved()
	for _, name := range set.Names {
		if isReserved(name, reserved) {
			continue
		}
		// As the person's own new folder: their encryption policy
		// applies, and where it requires end-to-end folders, which the
		// server cannot make for them, none is made.
		if _, err := s.files.MkdirPerson(ctx, u, "/"+name, false); errors.Is(err, files.ErrE2EERequired) {
			return nil
		} else if err != nil && !errors.Is(err, files.ErrExists) {
			return err
		}
	}
	return nil
}

// isReserved says whether name is one of the reserved names, in any case.
func isReserved(name string, reserved []string) bool {
	for _, r := range reserved {
		if strings.EqualFold(name, r) {
			return true
		}
	}
	return false
}
