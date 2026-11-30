package notes

import (
	"context"
	"strings"

	"hearth/internal/files"
	"hearth/internal/notes/doc"
)

// linkWriter maps a link's address for a block a save writes anew: a link
// in the old form, note:<id>, becomes a link by name (wiki:<target>), the
// shortest target that is unique in the linking page's notebook, or the
// path from /Notebooks for a page in another notebook (docs/notes-v2.md,
// B2, "Links"). A link to a page that is gone, or in another person's
// storage (no name the linking page's owner could write), stays as it is;
// every other address too.
func (s *Service) linkWriter(ctx context.Context, from entryOf) func(string) string {
	memo := map[string]string{}
	return func(href string) string {
		id, ok := strings.CutPrefix(href, doc.NoteScheme)
		if !ok || id == "" {
			return href
		}
		if v, ok := memo[href]; ok {
			return v
		}
		out := href
		if t := s.nameFor(ctx, from, id); t != "" {
			out = doc.WikiScheme + t
		}
		memo[href] = out
		return out
	}
}

// nameFor is the target a page at from writes for the page id, or "".
func (s *Service) nameFor(ctx context.Context, from entryOf, id string) string {
	q := s.q()
	row, err := q.NotePage(ctx, id)
	if err != nil || row.StorageKey != from.key {
		return ""
	}
	full := strings.TrimSuffix(strings.TrimPrefix(row.Path, Root+"/"), ".md") // Notebook/Section/.../Title
	esc := escapeTarget
	nb := notebookOf(from.path)
	if notebookOf(row.Path) != nb {
		return esc(full)
	}
	inNB := strings.TrimPrefix(full, strings.TrimPrefix(nb, Root+"/")+"/") // Section/.../Title
	title := row.Title
	// The title alone when it names this page and no other (it then
	// resolves to it); else the path from the notebook.
	if strings.ContainsAny(title, "/") {
		return esc(inNB)
	}
	if s.resolve(ctx, q, from.key, from.path, title) == id {
		return esc(title)
	}
	return esc(inNB)
}

// escapeTarget writes a target with the characters that mean something
// inside [[ ]] escaped ('#' starts an anchor, '|' the shown text).
func escapeTarget(t string) string {
	return strings.NewReplacer(`\`, `\\`, "#", `\#`, "|", `\|`, "[", `\[`, "]", `\]`, "^", `\^`).Replace(t)
}

// ResolveFrom is the page a [[target]] in page from names, as the index
// resolves it (the editor follows a link with it): "" when no page does
// yet, ErrNotFound when u cannot see the page from or the one it names.
func (s *Service) ResolveFrom(ctx context.Context, u files.User, from, target string) (string, error) {
	row, _, err := s.pageAt(ctx, u, from)
	if err != nil {
		return "", err
	}
	id := s.resolve(ctx, s.q(), row.StorageKey, row.Path, target)
	if id == "" {
		// A link whose target was renamed still knows the page by id.
		links, err := s.q().NoteLinksFrom(ctx, from)
		if err != nil {
			return "", err
		}
		for _, l := range links {
			if t, _ := doc.Target(l.Target); t == target && l.ToID != "" {
				id = l.ToID
				break
			}
		}
	}
	if id == "" {
		return "", nil
	}
	if _, _, err := s.pageAt(ctx, u, id); err != nil {
		return "", err
	}
	return id, nil
}
