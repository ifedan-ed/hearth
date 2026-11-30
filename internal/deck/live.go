package deck

import (
	"context"
)

// Event is the event stream's type for Deck's changes.
const Event = "deck"

// Change is what one change did to a board, as every open tab of its
// members hears it: the rows as they now are, and the ids of what went.
// Tabs merge it into what they show (a card older than the one shown, by
// Version, is dropped), so no tab has to ask the server again.
type Change struct {
	Board int64 `json:"board"`
	// By is who made the change (a tab may say "Ada moved ...").
	By int64 `json:"by"`
	// Summary: the board's navigation entry changed (title, colour,
	// archived, deleted, shared); tabs reload their board list.
	Summary bool `json:"summary,omitempty"`
	// Gone: the board is no longer readable by those told (deleted, or
	// their access removed); a tab showing it leaves.
	Gone bool `json:"gone,omitempty"`
	// Reload: too much changed to list (an import, a restore); a tab
	// showing the board reads it again.
	Reload  bool    `json:"reload,omitempty"`
	Cards   []Card  `json:"cards,omitempty"`
	Stacks  []Stack `json:"stacks,omitempty"`
	Labels  []Label `json:"labels,omitempty"`
	Removed struct {
		Cards  []int64 `json:"cards,omitempty"`
		Stacks []int64 `json:"stacks,omitempty"`
		Labels []int64 `json:"labels,omitempty"`
	} `json:"removed"`
	// Detail: this card's comments, attachments or history changed; a tab
	// with its details open reads them again.
	Detail int64 `json:"detail,omitempty"`
	// ACL: the board's sharing changed.
	ACL bool `json:"acl,omitempty"`
}

// publish tells every member of the board. Best effort after the change committed: a
// tab that missed it reads the board fresh when it next opens it.
func (s *Service) publish(ctx context.Context, c Change) {
	if s.hub == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	users, err := s.members(ctx, s.q, c.Board)
	if err != nil {
		s.log.WarnContext(ctx, "deck: members not read for an event", "board", c.Board, "err", err)
		return
	}
	if len(users) == 0 {
		return
	}
	if err := s.hub.Publish(ctx, users, nil, Event, c); err != nil {
		s.log.WarnContext(ctx, "deck: event not sent", "board", c.Board, "err", err)
	}
}
