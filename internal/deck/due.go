package deck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
)

// The jobs Deck runs on the scheduler (internal/jobs).
const (
	// jobDue tells a card's assignees when it falls due, at that moment
	// (not at the next tick of a five-minute timer).
	jobDue = "deck.due"
	// jobPurge empties boards out of the trash after trashDays.
	jobPurge = "deck.purge"
)

// duePayload names the card and the due time the reminder was set for; a
// reminder whose card has since got another time (or none) does nothing.
type duePayload struct {
	Card int64     `json:"card"`
	Due  time.Time `json:"due"`
}

// RegisterJobs registers Deck's job kinds with the runner.
func (s *Service) RegisterJobs() {
	s.jobs.Register(jobs.Kind{Name: jobDue, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var p duePayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return jobs.Permanent(err)
		}
		return s.remind(ctx, p)
	}})
	s.jobs.Register(jobs.Kind{Name: jobPurge, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := s.Purge(ctx)
		if n > 0 {
			s.log.InfoContext(ctx, "deck: boards purged from the trash", "boards", n)
		}
		return err
	}})
}

// scheduleDue sets (or moves, or cancels) a card's reminder: one job per
// card, keyed by its id, at its due time while it is open. A failure is
// logged; the reminder handler checks the card again anyway.
func (s *Service) scheduleDue(ctx context.Context, c Card) {
	if s.jobs == nil {
		return
	}
	key := strconv.FormatInt(c.ID, 10)
	var err error
	if c.DueAt != nil && c.DoneAt == nil && !c.Archived && c.DueAt.After(s.now()) {
		_, err = s.jobs.Enqueue(context.WithoutCancel(ctx), jobDue, key, duePayload{Card: c.ID, Due: c.DueAt.UTC()}, *c.DueAt)
	} else {
		_, err = s.jobs.Cancel(context.WithoutCancel(ctx), jobDue, key)
	}
	if err != nil {
		s.log.WarnContext(ctx, "deck: due reminder not scheduled", "card", c.ID, "err", err)
	}
}

// remind tells a due card's assignees (each person behind a group or
// team too) that it is due; with nobody assigned, its maker while they can
// read the board; and those
// following the whole board. Nobody who turned the board's notifications
// off is told. Nothing is sent for a card done, archived, deleted, or
// due at another time now.
func (s *Service) remind(ctx context.Context, p duePayload) error {
	c, err := s.q.DeckCardDue(ctx, p.Card)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.Gone || c.Archived || c.DoneAt != nil || c.DueAt == nil || !c.DueAt.Equal(p.Due) {
		return nil
	}
	subs, err := s.q.DeckCardAssignees(ctx, []int64{c.ID})
	if err != nil {
		return err
	}
	var to []int64
	if len(subs) > 0 {
		list := make([]Subject, len(subs))
		for i, r := range subs {
			list[i] = Subject{Kind: r.Kind, ID: r.SubjectID}
		}
		to = s.usersOf(ctx, c.BoardID, list)
	} else if c.OwnerID != nil {
		to = s.usersOf(ctx, c.BoardID, []Subject{{Kind: "user", ID: *c.OwnerID}})
	}
	prefs := s.boardPrefs(ctx, c.BoardID)
	told := map[int64]bool{}
	msg := fmt.Sprintf("The card \"%s\" on \"%s\" is due", c.Title, c.BoardTitle)
	for _, uid := range to {
		told[uid] = true
		s.tell(ctx, prefs, uid, msg, cardLink(c.BoardID, c.ID))
	}
	// Those following the whole board hear of every card falling due.
	for _, uid := range s.watchers(ctx, c.BoardID, prefs, told) {
		s.notify(ctx, uid, msg, cardLink(c.BoardID, c.ID))
	}
	return nil
}

// DueCard is a card with a due date, as Upcoming, the dashboard, Calendar
// and the Copilot list it.
type DueCard struct {
	ID      int64     `json:"id"`
	BoardID int64     `json:"boardId"`
	Title   string    `json:"title"`
	DueAt   time.Time `json:"dueAt"`
	// StartAt: when the work starts (Calendar draws the span to DueAt).
	StartAt    *time.Time `json:"startAt,omitempty"`
	Board      string     `json:"board"`
	BoardColor string     `json:"boardColor"`
	Stack      string     `json:"stack"`
}

// Due lists open cards whose span (start to due, or the due time alone)
// meets the time from..to, on the boards a person may read; mine keeps
// those assigned to them (or to nobody), as Deck's Upcoming cards does.
func (s *Service) Due(ctx context.Context, a Actor, from, to time.Time, mine bool, limit int32) ([]DueCard, error) {
	rows, err := s.q.DeckDueCards(ctx, store.DeckDueCardsParams{FromAt: &from, ToAt: &to, UserID: a.ID, Mine: mine, Lim: limit})
	if err != nil {
		return nil, err
	}
	out := make([]DueCard, 0, len(rows))
	for _, r := range rows {
		out = append(out, DueCard{ID: r.ID, BoardID: r.BoardID, Title: r.Title, DueAt: r.DueAt.UTC(), StartAt: utc(r.StartAt), Board: r.BoardTitle, BoardColor: r.BoardColor, Stack: r.StackTitle})
	}
	return out, nil
}
