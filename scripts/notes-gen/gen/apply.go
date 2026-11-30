package gen

import (
	"context"
	"fmt"
	"path"
	"sort"
	"sync"
)

// Target is a Hearth to put a world into, through the doors today's Notes
// has: Notes' own calls for what lives in its database (notebooks,
// sections, colours, order, placements) and Files for the page files and
// resources (as a sync client writes them; Notes' observer indexes each
// page as it lands). Two implementations: the HTTP API (scripts/notes-gen
// load) and the services in-process (servicetarget).
type Target interface {
	// CreateNotebook makes a notebook (Notes adds its "General" section)
	// and answers its id and that section's id.
	CreateNotebook(ctx context.Context, name string) (notebook, general int64, err error)
	CreateSection(ctx context.Context, notebook int64, name string) (int64, error)
	// SetColor sets a notebook's or section's colour (kind "notebook" or
	// "section").
	SetColor(ctx context.Context, kind string, id int64, color string) error
	// Mkdir makes a folder in the person's Files.
	Mkdir(ctx context.Context, path string) error
	// WriteFile writes a file in the person's Files, replacing none.
	WriteFile(ctx context.Context, path string, data []byte) error
	// Order puts a section's pages in an order: pages, by id, with the
	// positions the world gives them (today's Notes writes the order
	// into the pages' front matter; the legacy target writes the
	// positions where Notes kept them before syntax v2).
	Order(ctx context.Context, pages []string, positions []float64) error
	// Place files a page in another section too.
	Place(ctx context.Context, page string, section int64) error
}

// Loaded is where a world went: the ids Hearth gave its notebooks and
// sections, by name, for the specs and benchmarks to open.
type Loaded struct {
	Notebooks map[string]LoadedNotebook `json:"notebooks"`
}

// LoadedNotebook is one notebook's id and its sections' ids by name.
type LoadedNotebook struct {
	ID       int64            `json:"id"`
	Sections map[string]int64 `json:"sections"`
}

// Apply puts w into t: folders and colours first, then resources, then
// pages (several writes at once, up to parallel), then order and
// placements, which need the pages indexed.
func Apply(ctx context.Context, w World, t Target, parallel int) (Loaded, error) {
	out := Loaded{Notebooks: map[string]LoadedNotebook{}}
	type write struct {
		path string
		data []byte
	}
	var writes []write
	for _, nb := range w.Notebooks {
		id, general, err := t.CreateNotebook(ctx, nb.Name)
		if err != nil {
			return out, fmt.Errorf("notebook %q: %w", nb.Name, err)
		}
		ln := LoadedNotebook{ID: id, Sections: map[string]int64{"General": general}}
		if nb.Color != "" {
			if err := t.SetColor(ctx, "notebook", id, nb.Color); err != nil {
				return out, err
			}
		}
		for _, s := range nb.Sections {
			sid, ok := ln.Sections[s.Name]
			if !ok {
				if sid, err = t.CreateSection(ctx, id, s.Name); err != nil {
					return out, fmt.Errorf("section %q: %w", s.Name, err)
				}
				ln.Sections[s.Name] = sid
			}
			if s.Color != "" {
				if err := t.SetColor(ctx, "section", sid, s.Color); err != nil {
					return out, err
				}
			}
			for _, p := range s.Pages {
				writes = append(writes, write{PagePath(nb.Name, s.Name, p), p.Content})
			}
		}
		if len(nb.Resources) > 0 {
			dir := path.Join("/Notebooks", nb.Name, "_resources")
			if err := t.Mkdir(ctx, dir); err != nil {
				return out, err
			}
			// Resources go first, so a page never shows a missing picture.
			res := make([]write, 0, len(nb.Resources))
			for _, r := range nb.Resources {
				res = append(res, write{path.Join(dir, r.Name), r.Data})
			}
			writes = append(res, writes...)
		}
		out.Notebooks[nb.Name] = ln
	}

	// The writes, parallel at most at once.
	errs := make(chan error, 1)
	jobs := make(chan write)
	var wg sync.WaitGroup
	for range max(1, parallel) {
		wg.Go(func() {
			for j := range jobs {
				if err := t.WriteFile(ctx, j.path, j.data); err != nil {
					select {
					case errs <- fmt.Errorf("%s: %w", j.path, err):
					default:
					}
				}
			}
		})
	}
	for _, j := range writes {
		select {
		case err := <-errs:
			close(jobs)
			wg.Wait()
			return out, err
		case jobs <- j:
		}
	}
	close(jobs)
	wg.Wait()
	select {
	case err := <-errs:
		return out, err
	default:
	}

	// Order and placements, by page id (pages without front matter have
	// no id known here and are given neither).
	for _, nb := range w.Notebooks {
		for _, s := range nb.Sections {
			var ids []string
			var pos []float64
			for _, p := range s.Pages {
				if p.ID != "" && p.Position != 0 {
					ids = append(ids, p.ID)
					pos = append(pos, p.Position)
				}
			}
			if len(ids) > 0 {
				sortByPosition(ids, pos)
				if err := t.Order(ctx, ids, pos); err != nil {
					return out, fmt.Errorf("order of %q: %w", s.Name, err)
				}
			}
			for _, p := range s.Pages {
				for _, where := range p.AlsoIn {
					nbName, secName := path.Split(where)
					sid := out.Notebooks[path.Clean(nbName)].Sections[secName]
					if sid == 0 {
						return out, fmt.Errorf("%q is filed in %q, which the world does not have", p.Title, where)
					}
					if err := t.Place(ctx, p.ID, sid); err != nil {
						return out, fmt.Errorf("placing %q: %w", p.Title, err)
					}
				}
			}
		}
	}
	return out, nil
}

// sortByPosition sorts page ids by their positions, keeping ties in order.
func sortByPosition(ids []string, pos []float64) {
	idx := make([]int, len(ids))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return pos[idx[a]] < pos[idx[b]] })
	is, ps := append([]string(nil), ids...), append([]float64(nil), pos...)
	for k, i := range idx {
		ids[k], pos[k] = is[i], ps[i]
	}
}
