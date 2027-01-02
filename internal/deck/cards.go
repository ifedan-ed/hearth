package deck

import (
	"context"
	"fmt"
	"strings"
	"time"

	"hearth/internal/db/store"
)

// cardsOf turns card rows into Cards with their labels and assignees
// (two queries for any number of cards).
func (s *Service) cardsOf(ctx context.Context, q *store.Queries, rows []store.DeckCardsRow) ([]Card, error) {
	out := make([]Card, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]int64, len(rows))
	at := make(map[int64]int, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		at[r.ID] = i
		c := Card{ID: r.ID, BoardID: r.BoardID, StackID: r.StackID, Title: r.Title, Description: r.Description, Position: r.Position,
			StartAt: utc(r.StartAt), DueAt: utc(r.DueAt), DoneAt: utc(r.DoneAt), Archived: r.Archived, Labels: []int64{}, Assignees: []Subject{}, Comments: r.Comments,
			Attachments: r.Attachments, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(), Version: r.Version}
		if r.OwnerID != nil {
			c.OwnerID = *r.OwnerID
		}
		if r.CoverID != nil {
			c.Cover = *r.CoverID
		}
		out = append(out, c)
	}
	links, err := q.DeckCardLinkCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		out[at[l.CardID]].Links = l.Links
	}
	labels, err := q.DeckCardLabels(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, l := range labels {
		c := &out[at[l.CardID]]
		c.Labels = append(c.Labels, l.LabelID)
	}
	people, err := q.DeckCardAssignees(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, p := range people {
		if p.Name == "" {
			continue // a group or team since deleted
		}
		c := &out[at[p.CardID]]
		c.Assignees = append(c.Assignees, Subject{Kind: p.Kind, ID: p.SubjectID, Name: p.Name})
	}
	return out, nil
}

// utc is a time in UTC (the database hands them back in the server's
// zone), so every answer writes times one way.
func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// cardsByID reads cards as they are now.
func (s *Service) cardsByID(ctx context.Context, q *store.Queries, ids ...int64) ([]Card, error) {
	rows, err := q.DeckCardsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	conv := make([]store.DeckCardsRow, len(rows))
	for i, r := range rows {
		conv[i] = store.DeckCardsRow(r)
	}
	return s.cardsOf(ctx, q, conv)
}

func (s *Service) cardByID(ctx context.Context, q *store.Queries, id int64) (Card, error) {
	cs, err := s.cardsByID(ctx, q, id)
	if err != nil {
		return Card{}, err
	}
	if len(cs) == 0 {
		return Card{}, ErrNotFound
	}
	return cs[0], nil
}

// Card reads one card.
func (s *Service) Card(ctx context.Context, g Grant, id int64) (Card, error) {
	return s.cardByID(ctx, s.q, id)
}

// ArchivedCards are a board's archived cards (the board's "Show archived
// cards").
func (s *Service) ArchivedCards(ctx context.Context, g Grant) ([]Card, error) {
	rows, err := s.q.DeckCards(ctx, store.DeckCardsParams{BoardID: g.Board, Archived: true})
	if err != nil {
		return nil, err
	}
	return s.cardsOf(ctx, s.q, rows)
}

// NewCard is what a card is made with.
type NewCard struct {
	Title       string     `json:"title" maxLength:"255"`
	Description string     `json:"description,omitempty" maxLength:"100000"`
	StartAt     *time.Time `json:"startAt,omitempty"`
	DueAt       *time.Time `json:"dueAt,omitempty"`
	// After: the card it goes right after (0: at the end of the stack).
	After int64 `json:"after,omitempty"`
	// First: at the top of the stack instead.
	First bool `json:"first,omitempty"`
}

// CreateCard adds a card to a stack.
func (s *Service) CreateCard(ctx context.Context, a Actor, g Grant, stackID int64, n NewCard) (Card, error) {
	t, err := title(n.Title, 255)
	if err != nil {
		return Card{}, err
	}
	if !startFits(n.StartAt, n.DueAt) {
		return Card{}, ErrBadStart
	}
	var c Card
	err = s.tx(ctx, func(q *store.Queries) error {
		st, err := lockStack(ctx, q, stackID)
		if err != nil {
			return err
		}
		order, err := cardSlots(ctx, q, stackID)
		if err != nil {
			return err
		}
		pos := last(order)
		if n.First || n.After != 0 {
			after := n.After
			if n.First {
				after = 0
			}
			p, ok, full := place(order, after)
			if !ok {
				return ErrChanged
			}
			if full {
				if order, err = renumberCards(ctx, q, stackID); err != nil {
					return err
				}
				p, _, _ = place(order, after)
			}
			pos = p
		}
		id, err := q.CreateDeckCard(ctx, store.CreateDeckCardParams{BoardID: g.Board, StackID: stackID, Title: t, Description: n.Description,
			Position: pos, OwnerID: &a.ID, DueAt: utc(n.DueAt), StartAt: utc(n.StartAt), CreatedAt: s.now()})
		if err != nil {
			return err
		}
		if c, err = s.cardByID(ctx, q, id); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, id, a, "card_created", map[string]any{"title": t, "stack": st.Title})
	})
	if err != nil {
		return Card{}, err
	}
	s.scheduleDue(ctx, c)
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{c}})
	if b, err := s.q.DeckBoard(ctx, g.Board); err == nil {
		s.tellWatchers(ctx, g.Board, a.ID, nil, fmt.Sprintf("%s added the card \"%s\" on \"%s\"", a.Name, c.Title, b.Title), cardLink(g.Board, c.ID))
	}
	return c, nil
}

// lockStack takes a stack's row lock (its cards' order is then ours
// until the transaction ends) and reads it.
func lockStack(ctx context.Context, q *store.Queries, id int64) (store.DeckStackRow, error) {
	if _, err := q.LockDeckStack(ctx, id); err != nil {
		return store.DeckStackRow{}, err
	}
	return q.DeckStack(ctx, id)
}

func cardSlots(ctx context.Context, q *store.Queries, stackID int64) ([]slot, error) {
	rows, err := q.DeckCardPositions(ctx, stackID)
	if err != nil {
		return nil, err
	}
	out := make([]slot, len(rows))
	for i, r := range rows {
		out[i] = slot{r.ID, r.Position}
	}
	return out, nil
}

func renumberCards(ctx context.Context, q *store.Queries, stackID int64) ([]slot, error) {
	if err := q.RenumberDeckCards(ctx, stackID); err != nil {
		return nil, err
	}
	return cardSlots(ctx, q, stackID)
}

// CardEdit changes a card; absent fields stay.
type CardEdit struct {
	Title       *string `json:"title,omitempty" maxLength:"255"`
	Description *string `json:"description,omitempty" maxLength:"100000"`
	// Version: the card's version the new description was written from. A
	// card changed since then refuses it, so nobody's text is written over
	// unseen; without one the description is taken as it comes (the apps
	// that send none).
	Version int64      `json:"version,omitempty" doc:"The card's version the description was written from; a card changed since refuses it (409)"`
	DueAt   *time.Time `json:"dueAt,omitempty"`
	// ClearDue removes the due date.
	ClearDue bool       `json:"clearDue,omitempty"`
	StartAt  *time.Time `json:"startAt,omitempty"`
	// ClearStart removes the start date.
	ClearStart bool  `json:"clearStart,omitempty"`
	Done       *bool `json:"done,omitempty"`
	Archived   *bool `json:"archived,omitempty"`
}

// startFits says whether a start and a due date go together: either may
// be missing, and the start is never after the due date.
func startFits(start, due *time.Time) bool {
	return start == nil || due == nil || !start.After(*due)
}

// UpdateCard changes a card's title, description, start and due dates,
// done or archived state, recording each in its history.
func (s *Service) UpdateCard(ctx context.Context, a Actor, g Grant, id int64, e CardEdit) (Card, error) {
	var c Card
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.LockDeckCard(ctx, id); err != nil {
			return err
		}
		cur, err := s.cardByID(ctx, q, id)
		if err != nil {
			return err
		}
		next := store.UpdateDeckCardParams{ID: id, Title: cur.Title, Description: cur.Description, DueAt: cur.DueAt, DoneAt: cur.DoneAt, Archived: cur.Archived, StartAt: cur.StartAt}
		var acts []func() error
		act := func(action string, d map[string]any) {
			acts = append(acts, func() error { return s.record(ctx, q, g.Board, id, a, action, d) })
		}
		if e.Title != nil {
			t, err := title(*e.Title, 255)
			if err != nil {
				return err
			}
			if t != cur.Title {
				next.Title = t
				act("card_renamed", map[string]any{"from": cur.Title, "title": t})
			}
		}
		if e.Description != nil && *e.Description != cur.Description {
			if e.Version != 0 && e.Version != cur.Version {
				return ErrDescribed
			}
			next.Description = *e.Description
			act("card_described", nil)
		}
		switch {
		case e.ClearDue && cur.DueAt != nil:
			next.DueAt = nil
			act("card_due_cleared", nil)
		case e.DueAt != nil && (cur.DueAt == nil || !cur.DueAt.Equal(*e.DueAt)):
			d := e.DueAt.UTC()
			next.DueAt = &d
			act("card_due_set", map[string]any{"due": d})
		}
		switch {
		case e.ClearStart && cur.StartAt != nil:
			next.StartAt = nil
			act("card_start_cleared", nil)
		case e.StartAt != nil && (cur.StartAt == nil || !cur.StartAt.Equal(*e.StartAt)):
			d := e.StartAt.UTC()
			next.StartAt = &d
			act("card_start_set", map[string]any{"start": d})
		}
		if !startFits(next.StartAt, next.DueAt) {
			return ErrBadStart
		}
		if e.Done != nil && *e.Done != (cur.DoneAt != nil) {
			if *e.Done {
				now := s.now()
				next.DoneAt = &now
				act("card_done", nil)
			} else {
				next.DoneAt = nil
				act("card_undone", nil)
			}
		}
		if e.Archived != nil && *e.Archived != cur.Archived {
			next.Archived = *e.Archived
			if *e.Archived {
				act("card_archived", nil)
			} else {
				act("card_unarchived", nil)
			}
		}
		if len(acts) == 0 {
			c = cur
			return nil
		}
		if err := q.UpdateDeckCard(ctx, next); err != nil {
			return err
		}
		for _, f := range acts {
			if err := f(); err != nil {
				return err
			}
		}
		c, err = s.cardByID(ctx, q, id)
		return err
	})
	if err != nil {
		return Card{}, err
	}
	s.scheduleDue(ctx, c)
	ch := Change{Board: g.Board, By: a.ID, Cards: []Card{c}, Detail: id}
	s.publish(ctx, ch)
	return c, nil
}

// SetLabels sets a card's labels (those of its board).
func (s *Service) SetLabels(ctx context.Context, a Actor, g Grant, id int64, labels []int64) (Card, error) {
	var c Card
	err := s.tx(ctx, func(q *store.Queries) error {
		cur, err := s.cardByID(ctx, q, id)
		if err != nil {
			return err
		}
		if err := q.ClearDeckCardLabels(ctx, id); err != nil {
			return err
		}
		if err := q.AddDeckCardLabels(ctx, store.AddDeckCardLabelsParams{CardID: id, LabelIds: labels, BoardID: g.Board}); err != nil {
			return err
		}
		if err := q.BumpDeckCard(ctx, id); err != nil {
			return err
		}
		if c, err = s.cardByID(ctx, q, id); err != nil {
			return err
		}
		added, removed := diffIDs(cur.Labels, c.Labels)
		all, err := q.DeckLabels(ctx, g.Board)
		if err != nil {
			return err
		}
		name := map[int64]string{}
		for _, l := range all {
			name[l.ID] = l.Title
		}
		for _, l := range added {
			if err := s.record(ctx, q, g.Board, id, a, "label_added", map[string]any{"label": name[l]}); err != nil {
				return err
			}
		}
		for _, l := range removed {
			if err := s.record(ctx, q, g.Board, id, a, "label_removed", map[string]any{"label": name[l]}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Card{}, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{c}, Detail: id})
	return c, nil
}

// diffIDs is what is in b and not a, and in a and not b.
func diffIDs(a, b []int64) (added, removed []int64) {
	in := func(xs []int64, x int64) bool {
		for _, v := range xs {
			if v == x {
				return true
			}
		}
		return false
	}
	for _, x := range b {
		if !in(a, x) {
			added = append(added, x)
		}
	}
	for _, x := range a {
		if !in(b, x) {
			removed = append(removed, x)
		}
	}
	return added, removed
}

// assignable says whether a subject may be assigned on a board: a person
// who can read it, or a group or team it is shared with.
func (s *Service) assignable(ctx context.Context, q *store.Queries, boardID int64, sub Subject) (bool, error) {
	if sub.Kind == "user" {
		ids, err := q.DeckBoardMembers(ctx, boardID)
		if err != nil {
			return false, err
		}
		for _, id := range ids {
			if id == sub.ID {
				return true, nil
			}
		}
		return false, nil
	}
	rows, err := q.DeckACL(ctx, boardID)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if r.Kind == sub.Kind && r.SubjectID == sub.ID {
			return true, nil
		}
	}
	return false, nil
}

// SetAssignees sets who a card is assigned to. The newly assigned are
// told (Deck: "Ada assigned you to the card ..."). Only they must be able
// to see the board: someone on the card already who has lost it since does
// not stand in the way of the others.
func (s *Service) SetAssignees(ctx context.Context, a Actor, g Grant, id int64, subs []Subject) (Card, error) {
	var c, cur Card
	err := s.tx(ctx, func(q *store.Queries) error {
		var err error
		if cur, err = s.cardByID(ctx, q, id); err != nil {
			return err
		}
		if err := q.ClearDeckAssignees(ctx, id); err != nil {
			return err
		}
		for _, sub := range newSubjects(cur.Assignees, subs) {
			ok, err := s.assignable(ctx, q, g.Board, sub)
			if err != nil {
				return err
			}
			if !ok {
				return ErrNotMember
			}
		}
		for _, sub := range subs {
			if err := q.AddDeckAssignee(ctx, store.AddDeckAssigneeParams{CardID: id, Kind: sub.Kind, SubjectID: sub.ID}); err != nil {
				return err
			}
		}
		if err := q.BumpDeckCard(ctx, id); err != nil {
			return err
		}
		if c, err = s.cardByID(ctx, q, id); err != nil {
			return err
		}
		for _, n := range newSubjects(cur.Assignees, c.Assignees) {
			if err := s.record(ctx, q, g.Board, id, a, "card_assigned", map[string]any{"to": n.Name}); err != nil {
				return err
			}
		}
		for _, n := range newSubjects(c.Assignees, cur.Assignees) {
			if err := s.record(ctx, q, g.Board, id, a, "card_unassigned", map[string]any{"from": n.Name}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Card{}, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{c}, Detail: id})
	if b, err := s.q.DeckBoard(ctx, g.Board); err == nil {
		prefs := s.boardPrefs(ctx, g.Board)
		for _, uid := range s.usersOf(ctx, g.Board, newSubjects(cur.Assignees, c.Assignees)) {
			if uid != a.ID {
				s.tell(ctx, prefs, uid, fmt.Sprintf("%s assigned you to the card \"%s\" on \"%s\"", a.Name, c.Title, b.Title), cardLink(g.Board, id))
			}
		}
	}
	return c, nil
}

// newSubjects are those in b and not in a.
func newSubjects(a, b []Subject) []Subject {
	var out []Subject
	for _, x := range b {
		found := false
		for _, y := range a {
			if x.Kind == y.Kind && x.ID == y.ID {
				found = true
				break
			}
		}
		if !found {
			out = append(out, x)
		}
	}
	return out
}

// usersOf are the people behind subjects (a group's and a team's
// members) who can read the board.
func (s *Service) usersOf(ctx context.Context, boardID int64, subs []Subject) []int64 {
	members, err := s.q.DeckBoardMembers(ctx, boardID)
	if err != nil {
		return nil
	}
	can := map[int64]bool{}
	for _, id := range members {
		can[id] = true
	}
	seen := map[int64]bool{}
	var out []int64
	for _, sub := range subs {
		ids, err := s.q.DeckSubjectUsers(ctx, store.DeckSubjectUsersParams{Kind: sub.Kind, ID: sub.ID})
		if err != nil {
			continue
		}
		for _, id := range ids {
			if can[id] && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

func cardLink(boardID, cardID int64) string {
	return fmt.Sprintf("/deck/board/%d/card/%d", boardID, cardID)
}

// Move is where a card goes: a stack, right after a card there (0: at the
// top). A stack on another board moves the card there (the person needs
// to edit both).
type Move struct {
	StackID int64 `json:"stackId"`
	After   int64 `json:"after"`
}

// MoveCard moves a card within its stack, to another stack, or to a stack
// on another board. On another board its labels are matched by title (the
// others dropped), its assignees kept where they can see that board, and
// its attachments where who added them can: the board's members would read
// that person's file, and they could not see where. The cards whose
// position changed are returned (a whole stack when it had to be
// renumbered), and how many attachments were left off.
func (s *Service) MoveCard(ctx context.Context, a Actor, g Grant, id int64, m Move) ([]Card, int64, error) {
	if m.After == id {
		return nil, 0, ErrChanged
	}
	dest, err := s.q.DeckStack(ctx, m.StackID)
	if err != nil || dest.DeletedAt != nil {
		return nil, 0, ErrNotFound
	}
	to := g.Board
	if dest.BoardID != g.Board {
		// The second board: the path named only the card's own.
		if _, err := s.Authorize(ctx, a.ID, Target{Kind: OnBoard, ID: dest.BoardID}, NeedEdit, false); err != nil {
			return nil, 0, err
		}
		to = dest.BoardID
	}
	var moved []Card
	var left int64
	var from Card
	err = s.tx(ctx, func(q *store.Queries) error {
		var err error
		if from, err = s.cardByID(ctx, q, id); err != nil {
			return err
		}
		// Both stacks' locks, in id order, so two moves between the same
		// stacks never wait on each other in a circle.
		first, second := from.StackID, m.StackID
		if second < first {
			first, second = second, first
		}
		src, err := lockStack(ctx, q, first)
		if err != nil {
			return err
		}
		if second != first {
			if _, err := lockStack(ctx, q, second); err != nil {
				return err
			}
		}
		if src.ID != from.StackID {
			if src, err = q.DeckStack(ctx, from.StackID); err != nil {
				return err
			}
		}
		order, err := cardSlots(ctx, q, m.StackID)
		if err != nil {
			return err
		}
		pos, ok, full := place(without(order, id), m.After)
		if !ok {
			return ErrChanged
		}
		renumbered := false
		if full {
			if order, err = renumberCards(ctx, q, m.StackID); err != nil {
				return err
			}
			pos, _, _ = place(without(order, id), m.After)
			renumbered = true
		}
		if err := q.PlaceDeckCard(ctx, store.PlaceDeckCardParams{ID: id, BoardID: to, StackID: m.StackID, Position: pos}); err != nil {
			return err
		}
		if to != g.Board {
			if left, err = s.carryOver(ctx, q, from, to); err != nil {
				return err
			}
		}
		if from.StackID != m.StackID || to != g.Board {
			d := map[string]any{"from": src.Title, "to": dest.Title}
			if to != g.Board {
				b, err := q.DeckBoard(ctx, to)
				if err != nil {
					return err
				}
				d["board"] = b.Title
			}
			if err := s.record(ctx, q, to, id, a, "card_moved", d); err != nil {
				return err
			}
		}
		ids := []int64{id}
		if renumbered {
			ids = ids[:0]
			for _, o := range order {
				ids = append(ids, o.id)
			}
		}
		moved, err = s.cardsByID(ctx, q, ids...)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	s.publish(ctx, Change{Board: to, By: a.ID, Cards: moved})
	if to != g.Board {
		c := Change{Board: g.Board, By: a.ID}
		c.Removed.Cards = []int64{id}
		s.publish(ctx, c)
	}
	return moved, left, nil
}

// carryOver fits a card moved to another board: labels by title,
// assignees who can see the new board, attachments of those who can. It
// answers how many attachments were left off.
func (s *Service) carryOver(ctx context.Context, q *store.Queries, c Card, to int64) (int64, error) {
	old, err := q.DeckLabels(ctx, c.BoardID)
	if err != nil {
		return 0, err
	}
	fresh, err := q.DeckLabels(ctx, to)
	if err != nil {
		return 0, err
	}
	titles := map[int64]string{}
	for _, l := range old {
		titles[l.ID] = strings.ToLower(l.Title)
	}
	var keep []int64
	for _, l := range fresh {
		for _, have := range c.Labels {
			if titles[have] == strings.ToLower(l.Title) {
				keep = append(keep, l.ID)
			}
		}
	}
	if err := q.ClearDeckCardLabels(ctx, c.ID); err != nil {
		return 0, err
	}
	if err := q.AddDeckCardLabels(ctx, store.AddDeckCardLabelsParams{CardID: c.ID, LabelIds: keep, BoardID: to}); err != nil {
		return 0, err
	}
	if err := q.ClearDeckAssignees(ctx, c.ID); err != nil {
		return 0, err
	}
	for _, sub := range c.Assignees {
		ok, err := s.assignable(ctx, q, to, sub)
		if err != nil {
			return 0, err
		}
		if ok {
			if err := q.AddDeckAssignee(ctx, store.AddDeckAssigneeParams{CardID: c.ID, Kind: sub.Kind, SubjectID: sub.ID}); err != nil {
				return 0, err
			}
		}
	}
	members, err := q.DeckBoardMembers(ctx, to)
	if err != nil {
		return 0, err
	}
	return q.LeaveDeckAttachments(ctx, store.LeaveDeckAttachmentsParams{CardID: c.ID, Members: members})
}

// DeleteCard puts a card in the board's trash (undo: RestoreCard).
func (s *Service) DeleteCard(ctx context.Context, a Actor, g Grant, id int64) error {
	now := s.now()
	err := s.tx(ctx, func(q *store.Queries) error {
		c, err := s.cardByID(ctx, q, id)
		if err != nil {
			return err
		}
		if err := q.SetDeckCardDeleted(ctx, store.SetDeckCardDeletedParams{ID: id, DeletedAt: &now}); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, id, a, "card_deleted", map[string]any{"title": c.Title})
	})
	if err != nil {
		return err
	}
	ch := Change{Board: g.Board, By: a.ID}
	ch.Removed.Cards = []int64{id}
	s.publish(ctx, ch)
	return nil
}

// RestoreCard takes a card out of the trash, back where it was.
func (s *Service) RestoreCard(ctx context.Context, a Actor, g Grant, id int64) (Card, error) {
	var c Card
	err := s.tx(ctx, func(q *store.Queries) error {
		var err error
		if c, err = s.cardByID(ctx, q, id); err != nil {
			return err
		}
		stack, err := q.DeckStack(ctx, c.StackID)
		if err != nil {
			return err
		}
		if stack.DeletedAt != nil {
			return ErrStackGone
		}
		if err := q.SetDeckCardDeleted(ctx, store.SetDeckCardDeletedParams{ID: id}); err != nil {
			return err
		}
		if c, err = s.cardByID(ctx, q, id); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, id, a, "card_restored", map[string]any{"title": c.Title})
	})
	if err != nil {
		return Card{}, err
	}
	s.scheduleDue(ctx, c)
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{c}})
	return c, nil
}
