package deck

import (
	"context"
	"encoding/json"
	"time"

	"hearth/internal/db/store"
)

// Activity is one entry of a board's or card's history.
type Activity struct {
	ID     int64  `json:"id"`
	CardID int64  `json:"cardId,omitempty"`
	Actor  Person `json:"actor"`
	Action string `json:"action" doc:"board_created, card_created, card_moved, ... (the web app words them)"`
	// Details are the words the entry shows: titles before and after, the
	// stacks moved between, the label or person.
	Details map[string]any `json:"details"`
	At      time.Time      `json:"at"`
}

// record writes one history entry in the transaction of the change.
func (s *Service) record(ctx context.Context, q *store.Queries, boardID, cardID int64, a Actor, action string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	p := store.AddDeckActivityParams{BoardID: boardID, Action: action, Details: raw}
	if cardID != 0 {
		p.CardID = &cardID
	}
	if a.ID != 0 {
		p.ActorID = &a.ID
	}
	return q.AddDeckActivity(ctx, p)
}

// History is a board's history (cardID 0) or one card's, newest first,
// before an entry id (0: from the newest).
func (s *Service) History(ctx context.Context, g Grant, cardID, before int64, limit int32) ([]Activity, error) {
	rows, err := s.q.DeckActivity(ctx, store.DeckActivityParams{BoardID: g.Board, CardID: cardID, Before: before, Lim: limit})
	if err != nil {
		return nil, err
	}
	out := make([]Activity, 0, len(rows))
	for _, r := range rows {
		a := Activity{ID: r.ID, Action: r.Action, At: r.At, Details: map[string]any{}}
		if r.CardID != nil {
			a.CardID = *r.CardID
		}
		if r.ActorID != nil {
			a.Actor = Person{ID: *r.ActorID, Name: r.ActorName}
		}
		_ = json.Unmarshal(r.Details, &a.Details)
		out = append(out, a)
	}
	return out, nil
}
