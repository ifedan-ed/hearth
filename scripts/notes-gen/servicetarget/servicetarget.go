// Package servicetarget puts a generated world (scripts/notes-gen/gen)
// into Notes and Files in-process, as one person: the Go tests and
// benchmarks use it where the browser specs use the HTTP API. The same
// doors as the API (Notes' calls, Files' writes with Notes' observer
// indexing each page), so what lands is what people's notebooks hold.
//
// With Legacy set it lands as Notes before syntax v2 kept it instead:
// order, placements and colours in the database (note_pages.position,
// note_placements, note_folders), written with the SQL that Notes used,
// not in the files. That is the state `hearth notes migrate` starts
// from, so its tests start there.
//
// Its own package, not part of gen, so gen stays free of internal/notes
// (gen is imported by tests inside other packages; Notes' own tests use
// this from package notes_test).
package servicetarget

import (
	"bytes"
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/scripts/notes-gen/gen"
)

// Target is gen.Target on the services.
type Target struct {
	Notes *notes.Service
	Files *files.Service
	User  files.User
	// Legacy writes order, placements and colours as Notes did before
	// syntax v2, through Pool.
	Legacy bool
	Pool   *pgxpool.Pool
}

var _ gen.Target = Target{}

func (t Target) CreateNotebook(ctx context.Context, name string) (int64, int64, error) {
	nb, err := t.Notes.CreateNotebook(ctx, t.User, name)
	if err != nil {
		return 0, 0, err
	}
	if len(nb.Sections) == 0 {
		return 0, 0, errors.New("a notebook came without its first section")
	}
	return nb.ID, nb.Sections[0].ID, nil
}

func (t Target) CreateSection(ctx context.Context, notebook int64, name string) (int64, error) {
	s, err := t.Notes.CreateSection(ctx, t.User, notebook, name)
	return s.ID, err
}

func (t Target) SetColor(ctx context.Context, kind string, id int64, color string) error {
	if t.Legacy {
		_, err := t.Pool.Exec(ctx, `INSERT INTO note_folders (file_id, color, position) VALUES ($1, $2, 0)
			ON CONFLICT (file_id) DO UPDATE SET color = EXCLUDED.color`, id, color)
		return err
	}
	_, err := t.Notes.UpdateFolder(ctx, t.User, id, kind, notes.NoteStyle{Color: &color})
	return err
}

func (t Target) Mkdir(ctx context.Context, p string) error {
	_, err := t.Files.Mkdir(ctx, t.User, p)
	if errors.Is(err, files.ErrExists) {
		return nil
	}
	return err
}

func (t Target) WriteFile(ctx context.Context, p string, data []byte) error {
	_, _, err := t.Files.Write(ctx, t.User, p, bytes.NewReader(data), int64(len(data)), files.WriteOptions{IfNoneMatch: "*"})
	return err
}

func (t Target) Order(ctx context.Context, pages []string, positions []float64) error {
	if t.Legacy {
		for i, id := range pages {
			if _, err := t.Pool.Exec(ctx, `UPDATE note_pages SET position = $2 WHERE id = $1`, id, positions[i]); err != nil {
				return err
			}
		}
		return nil
	}
	prev := ""
	for _, id := range pages {
		after := prev
		if _, err := t.Notes.ChangePage(ctx, t.User, id, notes.NotePageChange{After: &after}); err != nil {
			return err
		}
		prev = id
	}
	return nil
}

func (t Target) Place(ctx context.Context, page string, section int64) error {
	if t.Legacy {
		_, err := t.Pool.Exec(ctx, `INSERT INTO note_placements (page_id, section_id, added_by) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
			page, section, t.User.ID)
		return err
	}
	return t.Notes.Place(ctx, t.User, page, section)
}
