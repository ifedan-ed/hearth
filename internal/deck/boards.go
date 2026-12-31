package deck

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/db/store"
)

// trashDays is how long a deleted board waits in the trash (undo, the
// navigation's Deleted boards) before deck.purge removes it.
const trashDays = 30

// The labels a new board starts with, as Deck's.
var defaultLabels = []Label{
	{Title: "Finished", Color: "31cc7c"},
	{Title: "To review", Color: "317ccc"},
	{Title: "Action needed", Color: "ff7a66"},
	{Title: "Later", Color: "f1db50"},
}

var reColor = regexp.MustCompile(`^[0-9a-f]{6}$`)

// color reads a colour as "#0082c9" or "0082C9".
func color(c string) (string, error) {
	c = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(c), "#"))
	if !reColor.MatchString(c) {
		return "", ErrBadColor
	}
	return c, nil
}

// title trims a title and checks its length (max in characters).
func title(t string, max int) (string, error) {
	t = strings.Join(strings.Fields(t), " ")
	if t == "" {
		return "", ErrBadTitle
	}
	if utf8.RuneCountInString(t) > max {
		r := []rune(t)
		t = string(r[:max])
	}
	return t, nil
}

// Boards are the boards a person may read: their own, those shared with
// them, archived ones and those in the trash (the navigation sorts them).
func (s *Service) Boards(ctx context.Context, a Actor) ([]Board, error) {
	rows, err := s.q.DeckBoardsOf(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Board, 0, len(rows))
	for _, r := range rows {
		p := Perm{Owner: r.Owned, Edit: r.Owned || r.CanEdit, Share: r.Owned || r.CanShare, Manage: r.Owned || r.CanManage}
		// Someone else's board in the trash is gone for them; only its owner
		// can bring it back.
		if r.DeletedAt != nil && !r.Owned && !p.Manage {
			continue
		}
		out = append(out, Board{ID: r.ID, Title: r.Title, Color: r.Color, Archived: r.Archived, DeletedAt: r.DeletedAt,
			Owner: Person{ID: r.OwnerID, Name: r.OwnerName}, Perm: p, Shared: r.Shares > 0, UpdatedAt: r.UpdatedAt})
	}
	return out, nil
}

// NewBoard is what a board is made with.
type NewBoard struct {
	Title string `json:"title" maxLength:"100"`
	Color string `json:"color" maxLength:"7" doc:"#rrggbb"`
}

// CreateBoard makes a board owned by a, with Deck's four labels and no
// stacks.
func (s *Service) CreateBoard(ctx context.Context, a Actor, nb NewBoard) (Board, error) {
	t, err := title(nb.Title, 100)
	if err != nil {
		return Board{}, err
	}
	c, err := color(nb.Color)
	if err != nil {
		return Board{}, err
	}
	var id int64
	err = s.tx(ctx, func(q *store.Queries) error {
		if id, err = q.CreateDeckBoard(ctx, store.CreateDeckBoardParams{OwnerID: a.ID, Title: t, Color: c}); err != nil {
			return err
		}
		for _, l := range defaultLabels {
			if _, err := q.CreateDeckLabel(ctx, store.CreateDeckLabelParams{BoardID: id, Title: l.Title, Color: l.Color}); err != nil {
				return err
			}
		}
		return s.record(ctx, q, id, 0, a, "board_created", map[string]any{"title": t})
	})
	if err != nil {
		return Board{}, err
	}
	return s.board(ctx, a, id)
}

// board is one board as a sees it.
func (s *Service) board(ctx context.Context, a Actor, id int64) (Board, error) {
	list, err := s.Boards(ctx, a)
	if err != nil {
		return Board{}, err
	}
	for _, b := range list {
		if b.ID == id {
			return b, nil
		}
	}
	return Board{}, ErrNotFound
}

// BoardView is everything a board's first paint needs, in one answer:
// the board, its live stacks and cards (archived cards come apart, on
// request), its labels, its sharing, and the people its cards can be
// assigned to.
type BoardView struct {
	Board  Board   `json:"board"`
	Stacks []Stack `json:"stacks"`
	Cards  []Card  `json:"cards"`
	Labels []Label `json:"labels"`
	ACL    []ACL   `json:"acl"`
	// People are everyone who can read the board, by name (owner, people
	// shared with, members of the groups and teams shared with).
	People []Person `json:"people"`
	// Notify is what the reader is told about the board (NotifyAll,
	// NotifyMine or NotifyNone).
	Notify string `json:"notify" enum:"all,mine,none"`
}

// View reads a board for its screen.
func (s *Service) View(ctx context.Context, a Actor, g Grant) (BoardView, error) {
	var v BoardView
	var err error
	if v.Board, err = s.board(ctx, a, g.Board); err != nil {
		return v, err
	}
	stacks, err := s.q.DeckStacks(ctx, store.DeckStacksParams{BoardID: g.Board, Deleted: false})
	if err != nil {
		return v, err
	}
	v.Stacks = make([]Stack, 0, len(stacks))
	for _, r := range stacks {
		v.Stacks = append(v.Stacks, stackOf(store.DeckStackRow(r)))
	}
	rows, err := s.q.DeckCards(ctx, store.DeckCardsParams{BoardID: g.Board, Archived: false})
	if err != nil {
		return v, err
	}
	if v.Cards, err = s.cardsOf(ctx, s.q, rows); err != nil {
		return v, err
	}
	if v.Labels, err = s.labels(ctx, g.Board); err != nil {
		return v, err
	}
	if v.ACL, err = s.acl(ctx, g.Board); err != nil {
		return v, err
	}
	if v.People, err = s.people(ctx, g.Board); err != nil {
		return v, err
	}
	v.Notify, err = s.NotifySetting(ctx, a, g)
	return v, err
}

// BoardEdit changes a board; absent fields stay.
type BoardEdit struct {
	Title    *string `json:"title,omitempty" maxLength:"100"`
	Color    *string `json:"color,omitempty" maxLength:"7"`
	Archived *bool   `json:"archived,omitempty"`
}

// UpdateBoard renames, recolours, archives or unarchives a board.
func (s *Service) UpdateBoard(ctx context.Context, a Actor, g Grant, e BoardEdit) (Board, error) {
	err := s.tx(ctx, func(q *store.Queries) error {
		if _, err := q.LockDeckBoard(ctx, g.Board); err != nil {
			return err
		}
		cur, err := q.DeckBoard(ctx, g.Board)
		if err != nil {
			return err
		}
		t, c, arch := cur.Title, cur.Color, cur.Archived
		if e.Title != nil {
			if t, err = title(*e.Title, 100); err != nil {
				return err
			}
		}
		if e.Color != nil {
			if c, err = color(*e.Color); err != nil {
				return err
			}
		}
		if e.Archived != nil {
			arch = *e.Archived
		}
		if err := q.UpdateDeckBoard(ctx, store.UpdateDeckBoardParams{ID: g.Board, Title: t, Color: c, Archived: arch}); err != nil {
			return err
		}
		switch {
		case arch != cur.Archived && arch:
			return s.record(ctx, q, g.Board, 0, a, "board_archived", nil)
		case arch != cur.Archived:
			return s.record(ctx, q, g.Board, 0, a, "board_unarchived", nil)
		case t != cur.Title:
			return s.record(ctx, q, g.Board, 0, a, "board_renamed", map[string]any{"from": cur.Title, "title": t})
		}
		return nil
	})
	if err != nil {
		return Board{}, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Summary: true})
	return s.board(ctx, a, g.Board)
}

// DeleteBoard puts a board in the trash: gone for everyone at once, back
// with RestoreBoard until deck.purge removes it after trashDays.
func (s *Service) DeleteBoard(ctx context.Context, a Actor, g Grant) error {
	now := s.now()
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.SetDeckBoardDeleted(ctx, store.SetDeckBoardDeletedParams{ID: g.Board, DeletedAt: &now}); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, 0, a, "board_deleted", nil)
	})
	if err == nil {
		s.publish(ctx, Change{Board: g.Board, By: a.ID, Summary: true, Gone: true})
	}
	return err
}

// RestoreBoard takes a board out of the trash.
func (s *Service) RestoreBoard(ctx context.Context, a Actor, g Grant) (Board, error) {
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.SetDeckBoardDeleted(ctx, store.SetDeckBoardDeletedParams{ID: g.Board}); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, 0, a, "board_restored", nil)
	})
	if err != nil {
		return Board{}, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Summary: true, Reload: true})
	return s.board(ctx, a, g.Board)
}

// Purge removes boards that have been in the trash longer than trashDays
// (the deck.purge job).
func (s *Service) Purge(ctx context.Context) (int64, error) {
	cut := s.now().Add(-trashDays * 24 * time.Hour)
	return s.q.PurgeDeckBoards(ctx, &cut)
}

// DuplicateBoard copies a board for a, as Deck's clone: its labels,
// stacks and live cards (with their descriptions, labels, dates,
// assignees who can see the copy, and the attachments a can open in
// their own Files, as a's), not its sharing, comments or history. A file
// someone else attached that a cannot open is left off: the copy is a's
// to share, and that file was only ever shared with the first board. The
// copy is a's, named "<title> (copy)".
func (s *Service) DuplicateBoard(ctx context.Context, a Actor, g Grant) (Board, error) {
	src, err := s.Export(ctx, a, g)
	if err != nil {
		return Board{}, err
	}
	src.Title = trimTo(src.Title, 93) + " (copy)"
	src.ACL = nil
	for i := range src.Stacks {
		for j := range src.Stacks[i].Cards {
			src.Stacks[i].Cards[j].Comments = nil
		}
	}
	id, err := s.importBoard(ctx, a, src, true)
	if err != nil {
		return Board{}, err
	}
	return s.board(ctx, a, id)
}

func trimTo(t string, n int) string {
	r := []rune(t)
	if len(r) > n {
		return string(r[:n])
	}
	return t
}

// stackOf turns a stack row into a Stack.
func stackOf(r store.DeckStackRow) Stack {
	return Stack{ID: r.ID, BoardID: r.BoardID, Title: r.Title, Position: r.Position}
}
