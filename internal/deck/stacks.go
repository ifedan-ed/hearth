package deck

import (
	"context"
	"time"

	"hearth/internal/db/store"
)

// CreateStack adds a stack at the end of a board.
func (s *Service) CreateStack(ctx context.Context, a Actor, g Grant, name string) (Stack, error) {
	t, err := title(name, 100)
	if err != nil {
		return Stack{}, err
	}
	var st Stack
	err = s.tx(ctx, func(q *store.Queries) error {
		if _, err := q.LockDeckBoard(ctx, g.Board); err != nil {
			return err
		}
		order, err := stackSlots(ctx, q, g.Board)
		if err != nil {
			return err
		}
		r, err := q.CreateDeckStack(ctx, store.CreateDeckStackParams{BoardID: g.Board, Title: t, Position: last(order)})
		if err != nil {
			return err
		}
		st = stackOf(store.DeckStackRow(r))
		return s.record(ctx, q, g.Board, 0, a, "stack_created", map[string]any{"title": t})
	})
	if err != nil {
		return Stack{}, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Stacks: []Stack{st}})
	return st, nil
}

func stackSlots(ctx context.Context, q *store.Queries, boardID int64) ([]slot, error) {
	rows, err := q.DeckStackPositions(ctx, boardID)
	if err != nil {
		return nil, err
	}
	out := make([]slot, len(rows))
	for i, r := range rows {
		out[i] = slot{r.ID, r.Position}
	}
	return out, nil
}

// RenameStack renames a stack.
func (s *Service) RenameStack(ctx context.Context, a Actor, g Grant, id int64, name string) (Stack, error) {
	t, err := title(name, 100)
	if err != nil {
		return Stack{}, err
	}
	var st Stack
	err = s.tx(ctx, func(q *store.Queries) error {
		if err := q.RenameDeckStack(ctx, store.RenameDeckStackParams{ID: id, Title: t}); err != nil {
			return err
		}
		r, err := q.DeckStack(ctx, id)
		st = stackOf(r)
		return err
	})
	if err == nil {
		s.publish(ctx, Change{Board: g.Board, By: a.ID, Stacks: []Stack{st}})
	}
	return st, err
}

// MoveStack puts a stack right after another (after 0: first). Every
// stack whose position changed is returned (all of them when the board
// had to be renumbered).
func (s *Service) MoveStack(ctx context.Context, a Actor, g Grant, id, after int64) ([]Stack, error) {
	if after == id {
		return nil, ErrChanged
	}
	var moved []Stack
	err := s.tx(ctx, func(q *store.Queries) error {
		if _, err := q.LockDeckBoard(ctx, g.Board); err != nil {
			return err
		}
		order, err := stackSlots(ctx, q, g.Board)
		if err != nil {
			return err
		}
		pos, ok, full := place(without(order, id), after)
		if !ok {
			return ErrChanged
		}
		renumbered := false
		if full {
			if err := q.RenumberDeckStacks(ctx, g.Board); err != nil {
				return err
			}
			if order, err = stackSlots(ctx, q, g.Board); err != nil {
				return err
			}
			pos, _, _ = place(without(order, id), after)
			renumbered = true
		}
		if err := q.SetDeckStackPosition(ctx, store.SetDeckStackPositionParams{ID: id, Position: pos}); err != nil {
			return err
		}
		rows, err := q.DeckStacks(ctx, store.DeckStacksParams{BoardID: g.Board, Deleted: false})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if renumbered || r.ID == id {
				moved = append(moved, stackOf(store.DeckStackRow(r)))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Stacks: moved})
	return moved, nil
}

// DeleteStack puts a stack, with its cards, in the board's trash
// (undo: RestoreStack).
func (s *Service) DeleteStack(ctx context.Context, a Actor, g Grant, id int64) error {
	now := s.now()
	err := s.tx(ctx, func(q *store.Queries) error {
		r, err := q.DeckStack(ctx, id)
		if err != nil {
			return err
		}
		if err := q.SetDeckStackDeleted(ctx, store.SetDeckStackDeletedParams{ID: id, DeletedAt: &now}); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, 0, a, "stack_deleted", map[string]any{"title": r.Title})
	})
	if err != nil {
		return err
	}
	c := Change{Board: g.Board, By: a.ID}
	c.Removed.Stacks = []int64{id}
	s.publish(ctx, c)
	return nil
}

// RestoreStack takes a stack, with its cards, out of the trash.
func (s *Service) RestoreStack(ctx context.Context, a Actor, g Grant, id int64) error {
	err := s.tx(ctx, func(q *store.Queries) error {
		r, err := q.DeckStack(ctx, id)
		if err != nil {
			return err
		}
		if err := q.SetDeckStackDeleted(ctx, store.SetDeckStackDeletedParams{ID: id}); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, 0, a, "stack_restored", map[string]any{"title": r.Title})
	})
	if err == nil {
		s.publish(ctx, Change{Board: g.Board, By: a.ID, Reload: true})
	}
	return err
}

// ArchiveStackCards archives every live card of a stack (Deck's "Archive
// all cards").
func (s *Service) ArchiveStackCards(ctx context.Context, a Actor, g Grant, id int64) (int, error) {
	var ids []int64
	err := s.tx(ctx, func(q *store.Queries) error {
		var err error
		if ids, err = q.ArchiveDeckStackCards(ctx, id); err != nil {
			return err
		}
		r, err := q.DeckStack(ctx, id)
		if err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, 0, a, "stack_cards_archived", map[string]any{"title": r.Title, "count": len(ids)})
	})
	if err != nil {
		return 0, err
	}
	c := Change{Board: g.Board, By: a.ID}
	c.Removed.Cards = ids
	s.publish(ctx, c)
	return len(ids), nil
}

// Trash is a board's deleted stacks and cards, to restore.
type Trash struct {
	Stacks []TrashItem `json:"stacks"`
	Cards  []TrashItem `json:"cards"`
}

// TrashItem is one deleted stack or card.
type TrashItem struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	StackID   int64     `json:"stackId,omitempty"`
	DeletedAt time.Time `json:"deletedAt"`
}

// Deleted lists a board's trash.
func (s *Service) Deleted(ctx context.Context, g Grant) (Trash, error) {
	t := Trash{Stacks: []TrashItem{}, Cards: []TrashItem{}}
	stacks, err := s.q.DeckStacks(ctx, store.DeckStacksParams{BoardID: g.Board, Deleted: true})
	if err != nil {
		return t, err
	}
	for _, r := range stacks {
		t.Stacks = append(t.Stacks, TrashItem{ID: r.ID, Title: r.Title, DeletedAt: *r.DeletedAt})
	}
	cards, err := s.q.DeckDeletedCards(ctx, g.Board)
	if err != nil {
		return t, err
	}
	for _, r := range cards {
		t.Cards = append(t.Cards, TrashItem{ID: r.ID, Title: r.Title, StackID: r.StackID, DeletedAt: *r.DeletedAt})
	}
	return t, nil
}
