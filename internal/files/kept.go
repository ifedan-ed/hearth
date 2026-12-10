package files

import (
	"context"

	"hearth/internal/fault"
)

// Kept folders (docs/decisions.md, 2026-12-09, "Notes' default folder is
// kept in Files too"): a module may name folders in a person's own files
// that stay where they are, whoever asks and through whichever door (the
// web's Files, WebDAV, the sync API, the API's files endpoints). Deleting
// one (to the trash or for good), moving or renaming it, or putting
// something in its place (a move or copy with overwrite) is refused with
// ErrKeptFolder; what is inside stays free to change, move in and out. Notes
// keeps its default folder and the folders holding it this way
// (internal/notes, defaultfolder.go). Removing a whole account does not
// go through here (accounts.go) and is never refused.

// ErrKeptFolder refuses a change that would take a kept folder away. The
// refusal a person sees carries the keeper's own message; errors.Is
// matches it whatever the message (fault compares status and code).
var ErrKeptFolder = fault.New(403, "kept_folder", "This folder is kept where it is: it cannot be deleted, moved or renamed")

// Keeper says why the folder at inner, a path in the person's own files
// ("Notebooks/Notes", no leading slash), is kept; "" when it is not. It is
// asked before any hold is taken, so it may read the person's files.
type Keeper func(ctx context.Context, u User, inner string) (string, error)

// SetKeeper wires in the module that keeps folders (internal/notes).
// Called at start-up only.
func (s *Service) SetKeeper(k Keeper) { s.keeper = k }

// checkKept refuses a change that takes the entry at l away from its
// place when the keeper keeps it. Only the person's own files are asked
// about: another person's folder seen through a share, a link's visitor
// and a space's library are never kept for the one asking.
func (s *Service) checkKept(ctx context.Context, u User, l loc) error {
	if s.keeper == nil || u.scope != nil || l.m.kind != MountHome || l.m.point != "" || l.m.root != "" || l.inner == "" {
		return nil
	}
	why, err := s.keeper(ctx, u, l.inner)
	if err != nil || why == "" {
		return err
	}
	return &fault.Error{Status: ErrKeptFolder.Status, Code: ErrKeptFolder.Code, Message: why}
}
