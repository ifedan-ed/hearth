package shares

import (
	"context"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notes"
)

// Links to notebooks (Maintainer, 2026-12-12). A public link, or a link sent
// by mail, to a notebook or one of its sections gives viewing only: the
// link's page shows the notes read-only (it has no notes editor), and
// what a visitor uploaded through it landed as a loose file in a section
// folder, where Notes does not show it. Shares with people, groups and
// teams keep every right: they open in the recipient's own Notes.
//
// The rule is held at making and changing a link (Create, Update), and
// again at every opening (open), so a folder moved into /Notebooks with
// an edit link on it gives no more than viewing either. Migration 00231
// lowered the links made before.

// ErrNotebookLink refuses edit or upload rights on a link to a notebook.
var ErrNotebookLink = fault.Invalid("notebook_link_view_only", "Links to a notebook or a section are view only")

// notebookKind says whether a file id is a notebook's or a section's
// folder ("notebook", "section" or ""), as its owner keeps it, and the
// folder above it (a section's notebook).
func (s *Service) notebookKind(ctx context.Context, fileID int64) (string, *int64, error) {
	e, err := store.New(s.pool).GetEntryByID(ctx, fileID)
	if err != nil {
		return "", nil, err
	}
	return notes.FolderKind(e.StorageKey, e.Path, e.IsDir), e.ParentID, nil
}

// viewOnly refuses a link to a notebook or section with any right but
// reading. Shares that are not links pass.
func (s *Service) viewOnly(ctx context.Context, typ string, fileID int64, perm files.Perm) error {
	if !isLink(typ) || perm == files.PermRead {
		return nil
	}
	kind, _, err := s.notebookKind(ctx, fileID)
	if err != nil {
		return err
	}
	if kind != "" {
		return ErrNotebookLink
	}
	return nil
}

// LinksViewOnly says whether links to the item at p are view only (a
// notebook or a section): the sharing panel then offers no other access.
func (s *Service) LinksViewOnly(ctx context.Context, actor files.User, p string) (bool, error) {
	n, err := s.files.Stat(ctx, actor, p)
	if err != nil {
		return false, err
	}
	if !n.IsDir {
		return false, nil
	}
	kind, _, err := s.notebookKind(ctx, n.ID)
	return kind != "", err
}

// NotesReach is where a signed-in visitor of a notebook's link finds
// the same notebook in their own Notes: the share of it that reaches
// them (to them, or to a group or team they are in), and the section
// when the link is to one.
type NotesReach struct {
	ShareID int64
	Section int64
}

// ReachInNotes answers, for a person signed in who opens a link, whether
// the link is to a notebook (or a section of one) that is also shared
// with them directly: then it opens in their Notes with the rights of
// that share, not on the link's read-only page. The link must be live
// (lookup); its password is not asked, as they reach the notebook
// anyway. The owner, and anyone the notebook is not shared with, stay on
// the link's page.
func (s *Service) ReachInNotes(ctx context.Context, userID int64, token string) (NotesReach, bool, error) {
	sh, err := s.lookup(ctx, token)
	if err != nil || !isLink(sh.ShareType) {
		return NotesReach{}, false, nil
	}
	kind, parent, err := s.notebookKind(ctx, sh.FileID)
	if err != nil || kind == "" {
		return NotesReach{}, false, err
	}
	book, out := sh.FileID, NotesReach{}
	if kind == "section" {
		if parent == nil {
			return NotesReach{}, false, nil
		}
		book, out.Section = *parent, sh.FileID
	}
	rows, err := store.New(s.pool).SharesForUser(ctx, userID)
	if err != nil {
		return NotesReach{}, false, err
	}
	// Notes lists a notebook shared as a whole (a section shared alone is
	// no notebook there); of several shares of it, the one with most rights.
	best := int32(-1)
	for _, r := range rows {
		if r.FileID == book && r.Permissions > best {
			best, out.ShareID = r.Permissions, r.ID
		}
	}
	return out, best >= 0, nil
}
