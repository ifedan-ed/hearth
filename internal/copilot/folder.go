package copilot

import (
	"context"

	filestool "hearth/internal/copilot/tools/files"
)

// The Copilot folder (Maintainer, 2026-12-10: "default is Copilot; the folder
// is auto created and undeletable; I can tell it where to store files";
// docs/decisions.md). Whatever the Copilot makes goes into /Copilot in
// the person's files unless they said where (tools/files, deliver.go).
// Everyone has the folder without asking: OpenFolder makes it when a
// person opens the Copilot, and a save makes it again should it ever be
// missing. The files layer keeps it where it is (filestool.Keeper, wired
// in by New).

// OpenFolder makes the person's Copilot folder if it is missing. Called
// when they open the Copilot (the first page of their chats) and when
// they change their Copilot settings. Not for a person who keeps the
// Copilot out of their files (Settings, Copilot, Uses): nothing can be
// saved for them, so no folder appears; it is made once they switch
// Files on, or at the first opening after. It asks Files once for each
// person while the server runs: the folder cannot be deleted, so found
// or made once it is there. A failure is logged and tried again at the
// next opening; it never fails the opening.
func (s *Service) OpenFolder(ctx context.Context, p Person) {
	if s.files == nil || p.Files.Guest {
		return
	}
	if _, done := s.folders.Load(p.ID); done {
		return
	}
	u, err := s.personal(ctx, p.ID)
	if err != nil || !u.UseFiles {
		return
	}
	if err := filestool.Ensure(ctx, s.files, p.Files); err != nil {
		s.log.WarnContext(ctx, "copilot: the Copilot folder was not made", "user", p.ID, "err", err)
		return
	}
	s.folders.Store(p.ID, true)
}

// saveFolder is where one of the person's own Save buttons puts a file
// (Save as under an answer, Save to Files on a page, a picture, a
// presentation, a report or an infographic): the folder they chose, or,
// with none chosen, their Copilot folder, made if missing ("default is
// Copilot"). The press is theirs, so this holds also for a person who
// keeps the Copilot's tools out of their files.
func (s *Service) saveFolder(ctx context.Context, p Person, folder string) (string, error) {
	if folder != "" {
		return folder, nil
	}
	return filestool.DeliverFolder, filestool.Ensure(ctx, s.files, p.Files)
}
