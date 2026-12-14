package files

import (
	"context"
	"slices"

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
// (internal/notes, defaultfolder.go), and the Copilot the folder it saves
// into (internal/copilot/tools/files, deliver.go). Removing a whole
// account does not go through here (accounts.go) and is never refused.

// ErrKeptFolder refuses a change that would take a kept folder away. The
// refusal a person sees carries the keeper's own message; errors.Is
// matches it whatever the message (fault compares status and code).
var ErrKeptFolder = fault.New(403, "kept_folder", "This folder is kept where it is: it cannot be deleted, moved or renamed")

// Keeper says why the folder at inner, a path in the person's own files
// ("Notebooks/Notes", no leading slash), is kept; "" when it is not. It is
// asked before any hold is taken, so it may read the person's files.
type Keeper func(ctx context.Context, u User, inner string) (string, error)

// AddKeeper wires in a module that keeps folders (internal/notes,
// internal/copilot). top is the folder at the top of a person's files
// that the keeper keeps, or that holds what it keeps ("Copilot",
// "Notebooks"): its name is reserved (Reserved). Called at start-up
// only. A folder is kept when any keeper keeps it; the first to say so
// gives the refusal its words.
func (s *Service) AddKeeper(top string, k Keeper) {
	s.keepers = append(s.keepers, k)
	s.reserved = append(s.reserved, top)
}

// Reserved is the names of the folders at the top of a person's files
// that modules keep (AddKeeper), in the order they were wired in. Other
// parts refuse to make an ordinary folder of one of these names for
// someone: a folder made by a setting for every new account, say,
// would be kept the moment it existed (internal/starterfolders).
func (s *Service) Reserved() []string { return slices.Clone(s.reserved) }

// checkKept refuses a change that takes the entry at l away from its
// place when a keeper keeps it. Only the person's own files are asked
// about: another person's folder seen through a share, a link's visitor
// and a space's library are never kept for the one asking.
func (s *Service) checkKept(ctx context.Context, u User, l loc) error {
	if len(s.keepers) == 0 || u.scope != nil || l.m.kind != MountHome || l.m.point != "" || l.m.root != "" || l.inner == "" {
		return nil
	}
	for _, keeper := range s.keepers {
		why, err := keeper(ctx, u, l.inner)
		if err != nil {
			return err
		}
		if why != "" {
			return &fault.Error{Status: ErrKeptFolder.Status, Code: ErrKeptFolder.Code, Message: why}
		}
	}
	return nil
}
