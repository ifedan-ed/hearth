package deck

import (
	"context"

	"hearth/internal/db/store"
)

// labels are a board's labels.
func (s *Service) labels(ctx context.Context, boardID int64) ([]Label, error) {
	rows, err := s.q.DeckLabels(ctx, boardID)
	if err != nil {
		return nil, err
	}
	out := make([]Label, 0, len(rows))
	for _, r := range rows {
		out = append(out, Label{ID: r.ID, BoardID: r.BoardID, Title: r.Title, Color: r.Color})
	}
	return out, nil
}

// LabelEdit is a label's title and colour.
type LabelEdit struct {
	Title string `json:"title" maxLength:"100"`
	Color string `json:"color" maxLength:"7"`
}

func (e LabelEdit) clean() (string, string, error) {
	t, err := title(e.Title, 100)
	if err != nil {
		return "", "", err
	}
	c, err := color(e.Color)
	return t, c, err
}

// CreateLabel adds a label to a board.
func (s *Service) CreateLabel(ctx context.Context, a Actor, g Grant, e LabelEdit) (Label, error) {
	t, c, err := e.clean()
	if err != nil {
		return Label{}, err
	}
	r, err := s.q.CreateDeckLabel(ctx, store.CreateDeckLabelParams{BoardID: g.Board, Title: t, Color: c})
	if err != nil {
		return Label{}, err
	}
	l := Label(r)
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Labels: []Label{l}})
	return l, nil
}

// UpdateLabel renames or recolours a label.
func (s *Service) UpdateLabel(ctx context.Context, a Actor, g Grant, id int64, e LabelEdit) (Label, error) {
	t, c, err := e.clean()
	if err != nil {
		return Label{}, err
	}
	r, err := s.q.UpdateDeckLabel(ctx, store.UpdateDeckLabelParams{ID: id, Title: t, Color: c})
	if err != nil {
		return Label{}, err
	}
	l := Label(r)
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Labels: []Label{l}})
	return l, nil
}

// DeleteLabel removes a label from the board and every card.
func (s *Service) DeleteLabel(ctx context.Context, a Actor, g Grant, id int64) error {
	if err := s.q.DeleteDeckLabel(ctx, id); err != nil {
		return err
	}
	c := Change{Board: g.Board, By: a.ID}
	c.Removed.Labels = []int64{id}
	s.publish(ctx, c)
	return nil
}
