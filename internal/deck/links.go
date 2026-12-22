package deck

import (
	"context"
	"errors"
	"time"

	"hearth/internal/db/store"
)

// Links join two cards, on one board or on two, as Trello's and
// Linear's related items: a link shows on both cards and opens the other.
// A link is stored once for the pair (the smaller id first), so neither
// side can link it twice. Making one needs the right to edit the card
// named in the path and to read the other; each reader sees only the
// linked cards they may read themselves, so a link never shows a card's
// title to someone without its board.

// LinkedCard is a card linked to another, as the card's details list it.
type LinkedCard struct {
	ID         int64      `json:"id"`
	BoardID    int64      `json:"boardId"`
	Title      string     `json:"title"`
	Board      string     `json:"board"`
	BoardColor string     `json:"boardColor"`
	Stack      string     `json:"stack"`
	DueAt      *time.Time `json:"dueAt,omitempty"`
	Done       bool       `json:"done"`
	Archived   bool       `json:"archived"`
}

// CardLinks are the linked cards a can read, and how many more there are
// that a cannot.
type CardLinks struct {
	Cards  []LinkedCard `json:"cards"`
	Hidden int          `json:"hidden"`
}

// Links lists the cards linked to a card, those a may read.
func (s *Service) Links(ctx context.Context, a Actor, g Grant, cardID int64) (CardLinks, error) {
	rows, err := s.q.DeckCardLinks(ctx, cardID)
	if err != nil {
		return CardLinks{}, err
	}
	out := CardLinks{Cards: []LinkedCard{}}
	// One access check per other board, not per card.
	readable := map[int64]bool{g.Board: true}
	for _, r := range rows {
		if r.Gone {
			continue
		}
		ok, seen := readable[r.BoardID]
		if !seen {
			_, err := s.Authorize(ctx, a.ID, Target{Kind: OnBoard, ID: r.BoardID}, NeedRead, false)
			ok = err == nil
			if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
				return CardLinks{}, err
			}
			readable[r.BoardID] = ok
		}
		if !ok {
			out.Hidden++
			continue
		}
		out.Cards = append(out.Cards, LinkedCard{ID: r.ID, BoardID: r.BoardID, Title: r.Title, Board: r.BoardTitle, BoardColor: r.BoardColor,
			Stack: r.StackTitle, DueAt: utc(r.DueAt), Done: r.DoneAt != nil, Archived: r.Archived})
	}
	return out, nil
}

// Link links a card to another that a can read (on any board). Linking
// a pair already linked changes nothing.
func (s *Service) Link(ctx context.Context, a Actor, cardID, otherID int64) error {
	if cardID == otherID {
		return ErrSelfLink
	}
	if _, err := s.Authorize(ctx, a.ID, Target{Kind: OnCard, ID: otherID}, NeedRead, false); err != nil {
		return err
	}
	return s.changeLink(ctx, a, cardID, otherID, true)
}

// Unlink takes a link away; editing the card named is enough.
func (s *Service) Unlink(ctx context.Context, a Actor, cardID, otherID int64) error {
	return s.changeLink(ctx, a, cardID, otherID, false)
}

// changeLink adds or removes the link, records it on both cards' boards
// and tells both boards (each card's count changed). The history names
// the other card only when both are on one board: its members may not
// read the other board.
func (s *Service) changeLink(ctx context.Context, a Actor, cardID, otherID int64, add bool) error {
	var cards []Card
	err := s.tx(ctx, func(q *store.Queries) error {
		var n int64
		var err error
		if add {
			n, err = q.AddDeckCardLink(ctx, store.AddDeckCardLinkParams{A: cardID, B: otherID, AddedBy: &a.ID})
		} else {
			n, err = q.DeleteDeckCardLink(ctx, store.DeleteDeckCardLinkParams{A: cardID, B: otherID})
		}
		if err != nil || n == 0 {
			if err == nil && !add {
				return ErrNotFound
			}
			return err
		}
		for _, id := range []int64{cardID, otherID} {
			if err := q.BumpDeckCard(ctx, id); err != nil {
				return err
			}
		}
		if cards, err = s.cardsByID(ctx, q, cardID, otherID); err != nil {
			return err
		}
		action := "card_linked"
		if !add {
			action = "card_unlinked"
		}
		for i, c := range cards {
			var d map[string]any
			if len(cards) == 2 && cards[1-i].BoardID == c.BoardID {
				d = map[string]any{"title": cards[1-i].Title}
			}
			if err := s.record(ctx, q, c.BoardID, c.ID, a, action, d); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range cards {
		s.publish(ctx, Change{Board: c.BoardID, By: a.ID, Cards: []Card{c}, Detail: c.ID})
	}
	return nil
}
