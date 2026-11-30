package references

import (
	"context"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Note is a Markdown note on a record or on a collection (a project's
// notes).
type Note struct {
	ID         int64     `json:"id"`
	Item       int64     `json:"item,omitempty"`
	Collection int64     `json:"collection,omitempty"`
	Body       string    `json:"body"`
	Created    time.Time `json:"created"`
	Updated    time.Time `json:"updated"`
}

// maxNote is a note's limit in characters (a long reading summary fits).
const maxNote = 200000

func noteOf(id int64, item, coll *int64, body string, created, updated time.Time) Note {
	n := Note{ID: id, Body: body, Created: created, Updated: updated}
	if item != nil {
		n.Item = *item
	}
	if coll != nil {
		n.Collection = *coll
	}
	return n
}

func (s *Service) itemNotes(ctx context.Context, item int64) ([]Note, error) {
	rows, err := s.q.RefNotesOfItem(ctx, &item)
	if err != nil {
		return nil, err
	}
	out := make([]Note, len(rows))
	for i, r := range rows {
		out[i] = noteOf(r.ID, r.ItemID, r.CollectionID, r.Body, r.CreatedAt, r.UpdatedAt)
	}
	return out, nil
}

// CollectionNotes lists a collection's own notes.
func (s *Service) CollectionNotes(ctx context.Context, coll int64) ([]Note, error) {
	rows, err := s.q.RefNotesOfCollection(ctx, &coll)
	if err != nil {
		return nil, err
	}
	out := make([]Note, len(rows))
	for i, r := range rows {
		out[i] = noteOf(r.ID, r.ItemID, r.CollectionID, r.Body, r.CreatedAt, r.UpdatedAt)
	}
	return out, nil
}

func checkNote(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", fault.Invalid("references_note_empty", "Write something first")
	}
	if len([]rune(body)) > maxNote {
		return "", fault.Invalid("references_note_long", "The note is too long")
	}
	return body, nil
}

// AddNote adds a note to a record (item) or a collection (coll); the
// other is 0. The record's search learns the note's words.
func (s *Service) AddNote(ctx context.Context, a Actor, g Grant, item, coll int64, body string) (Note, error) {
	body, err := checkNote(body)
	if err != nil {
		return Note{}, err
	}
	var out Note
	err = s.tx(ctx, func(q *store.Queries) error {
		p := store.RefCreateNoteParams{LibraryID: g.Library, Body: body, CreatedBy: &a.ID}
		if item > 0 {
			p.ItemID = &item
		} else {
			p.CollectionID = &coll
		}
		r, err := q.RefCreateNote(ctx, p)
		if err != nil {
			return err
		}
		out = noteOf(r.ID, r.ItemID, r.CollectionID, r.Body, r.CreatedAt, r.UpdatedAt)
		if item > 0 {
			return s.reindex(ctx, q, item)
		}
		return nil
	})
	return out, err
}

// EditNote replaces a note's text.
func (s *Service) EditNote(ctx context.Context, id int64, body string) (Note, error) {
	body, err := checkNote(body)
	if err != nil {
		return Note{}, err
	}
	var out Note
	err = s.tx(ctx, func(q *store.Queries) error {
		r, err := q.RefUpdateNote(ctx, store.RefUpdateNoteParams{ID: id, Body: body})
		if err != nil {
			return err
		}
		out = noteOf(r.ID, r.ItemID, r.CollectionID, r.Body, r.CreatedAt, r.UpdatedAt)
		if r.ItemID != nil {
			return s.reindex(ctx, q, *r.ItemID)
		}
		return nil
	})
	return out, err
}

// DeleteNote deletes a note.
func (s *Service) DeleteNote(ctx context.Context, id int64) error {
	return s.tx(ctx, func(q *store.Queries) error {
		n, err := q.RefNote(ctx, id)
		if err != nil {
			return err
		}
		if err := q.RefDeleteNote(ctx, id); err != nil {
			return err
		}
		if n.ItemID != nil {
			return s.reindex(ctx, q, *n.ItemID)
		}
		return nil
	})
}
