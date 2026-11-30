package deck

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
)

// Kind of thing an operation names in its path; each belongs to one board.
type Kind string

// The things access is checked on.
const (
	OnBoard      Kind = "board"
	OnStack      Kind = "stack"
	OnCard       Kind = "card"
	OnLabel      Kind = "label"
	OnComment    Kind = "comment"
	OnAttachment Kind = "attachment"
)

// Target is the thing an operation acts on.
type Target struct {
	Kind Kind
	ID   int64
}

// Authorize decides whether a person may act on a target with a right:
// the board it belongs to, their rights there, and whether the target or
// its board is deleted (only restoring may name something deleted:
// deleted). Someone who cannot read the board is told it does not exist,
// so ids reveal nothing; a reader who lacks the right is refused. An
// archived board is read-only except for managing it (unarchiving).
func (s *Service) Authorize(ctx context.Context, userID int64, t Target, need Need, deleted bool) (Grant, error) {
	boardID, gone, err := s.boardOf(ctx, t)
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	row, err := s.q.DeckBoardAccess(ctx, store.DeckBoardAccessParams{UserID: userID, BoardID: boardID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	owner := row.OwnerID == userID
	if !owner && !row.Member {
		return Grant{}, ErrNotFound
	}
	// A deleted board hides everything on it; only the board itself can be
	// named, to restore it.
	if row.DeletedAt != nil && !(deleted && t.Kind == OnBoard) {
		return Grant{}, ErrNotFound
	}
	if gone && !deleted {
		return Grant{}, ErrNotFound
	}
	p := Perm{Owner: owner, Edit: owner || row.CanEdit, Share: owner || row.CanShare, Manage: owner || row.CanManage}
	if !p.has(need) {
		return Grant{}, ErrForbidden
	}
	if row.Archived && need == NeedEdit {
		return Grant{}, ErrArchived
	}
	return Grant{Board: boardID, Perm: p, Archived: row.Archived}, nil
}

// boardOf is the board a target belongs to, and whether the target
// itself is deleted (a card in a deleted stack counts as deleted).
func (s *Service) boardOf(ctx context.Context, t Target) (int64, bool, error) {
	switch t.Kind {
	case OnBoard:
		return t.ID, false, nil
	case OnStack:
		r, err := s.q.DeckStackBoard(ctx, t.ID)
		return r.BoardID, r.Deleted, err
	case OnCard:
		r, err := s.q.DeckCardBoard(ctx, t.ID)
		return r.BoardID, r.Deleted, err
	case OnLabel:
		id, err := s.q.DeckLabelBoard(ctx, t.ID)
		return id, false, err
	case OnComment:
		r, err := s.q.DeckCommentBoard(ctx, t.ID)
		return r.BoardID, r.Deleted, err
	case OnAttachment:
		r, err := s.q.DeckAttachmentBoard(ctx, t.ID)
		return r.BoardID, r.Deleted, err
	}
	return 0, false, pgx.ErrNoRows
}

// members are the people who may read a board (the live events go to
// them).
func (s *Service) members(ctx context.Context, q *store.Queries, boardID int64) ([]int64, error) {
	return q.DeckBoardMembers(ctx, boardID)
}
