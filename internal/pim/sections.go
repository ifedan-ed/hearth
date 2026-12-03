package pim

// A task list's sections (Tasks, as Todoist has them). The list keeps
// their names in order (pim_collections.task_sections), so an empty one
// stays; each task names its own in X-HEARTH-SECTION, so it travels with
// the task to every client. A section a task names that the list lacks
// (written by another Hearth, or before the list knew it) is added to the
// end when Hearth writes the task, and shown by the web at the end until
// then.

import (
	"context"
	"strings"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// maxSections bounds a list's sections (a screen of headings, not a store).
const maxSections = 200

// noteSection adds a section a task was just put in to its list's
// sections, if it is not there (one statement, which does nothing when it
// is).
func (s *Service) noteSection(ctx context.Context, list Collection, name *string) error {
	if name == nil || strings.TrimSpace(*name) == "" {
		return nil
	}
	return s.q.AddTaskSection(ctx, store.AddTaskSectionParams{ID: list.ID, Name: strings.TrimSpace(*name)})
}

// SetSections makes a list's sections the names given, in that order.
// renames maps an old name to its new one: the tasks in it are rewritten.
// Tasks in a section no longer there leave it (they stay in the list).
func (s *Service) SetSections(ctx context.Context, u User, list Collection, names []string, renames map[string]string) (Collection, error) {
	if list.Access < AccessWrite || !list.Has(CompTodo) {
		return Collection{}, ErrForbidden
	}
	if len(names) > maxSections {
		return Collection{}, fault.Invalid("sections", "Too many sections")
	}
	keep := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || len(n) > 100 {
			return Collection{}, fault.Invalid("section", "A section needs a name of up to 100 characters")
		}
		if seen[strings.ToLower(n)] {
			return Collection{}, fault.Invalid("section_twice", "Two sections have the same name")
		}
		seen[strings.ToLower(n)] = true
		keep = append(keep, n)
	}
	tasks, err := s.Tasks(ctx, u, []Collection{list})
	if err != nil {
		return Collection{}, err
	}
	for _, t := range tasks {
		if t.Section == "" {
			continue
		}
		to := t.Section
		if r, ok := renames[t.Section]; ok {
			to = strings.TrimSpace(r)
		}
		if !seen[strings.ToLower(to)] {
			to = ""
		}
		if to == t.Section {
			continue
		}
		if _, err := s.editTask(ctx, u, list, t.URI, t.ETag, func(c *ical.Component, _ *zones) error {
			setSection(c, to)
			stamp(c, timeNow())
			return nil
		}); err != nil {
			return Collection{}, err
		}
	}
	if err := s.q.SetTaskSections(ctx, store.SetTaskSectionsParams{ID: list.ID, Sections: keep}); err != nil {
		return Collection{}, err
	}
	out, err := s.Collection(ctx, u, list.ID)
	if err == nil {
		s.collectionEvent(ctx, out, "pim.collection")
	}
	return out, err
}
