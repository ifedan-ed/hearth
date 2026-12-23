package notes

// Tags (docs/notes-syntax/README.md): #tag in a page's text, and the
// page's own list, tags: in its front matter, which is what the web app's
// Add tag writes. The files are the truth; note_tags is the index of both.
// A tag's letters may be of either case; "area/topic" is under "area".

import (
	"context"
	"errors"
	"slices"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notes/doc"
)

// NoteTag is a tag and how many of the pages one can see have it.
type NoteTag struct {
	Tag   string `json:"tag"`
	Count int    `json:"count" doc:"The pages that have it, or one under it"`
}

// NoteTagRenamed is what a rename did.
type NoteTagRenamed struct {
	Tag     string `json:"tag" doc:"The new name as written"`
	Changed int    `json:"changed" doc:"The pages changed"`
	Skipped int    `json:"skipped" doc:"The pages that keep the old name: one may only read them, or they could not be saved"`
}

// ErrBadTag: not something a page's text could hold as a tag.
var ErrBadTag = fault.Invalid("bad_tag", "A tag has letters, digits, - _ and /, and is not a number alone")

// listTags are the tags of a page's own list, without '#', each once.
func listTags(m doc.Meta) []string {
	out := []string{}
	for _, t := range m.Tags {
		t = strings.TrimSpace(strings.TrimPrefix(t, "#"))
		if t != "" && !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, t) }) {
			out = append(out, t)
		}
	}
	return out
}

// changeTags puts a tag in a page's own list and takes one out ("" for
// neither).
func (s *Service) changeTags(ctx context.Context, u files.User, id, add, remove string) error {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	f, _, err := s.readFile(ctx, u, n)
	if err != nil {
		return err
	}
	var m doc.Meta
	for _, t := range f.Meta.Tags {
		if !strings.EqualFold(strings.TrimPrefix(t, "#"), strings.TrimPrefix(remove, "#")) {
			m.Tags = append(m.Tags, t)
		}
	}
	if add != "" {
		t, ok := doc.CleanTag(add)
		if !ok {
			return ErrBadTag
		}
		m.Tags = append(m.Tags, t)
	}
	tags := listTags(m)
	return s.setMeta(ctx, u, id, doc.MetaChange{Tags: &tags})
}

// tagUnder is the part of tag below of ("/topic" of "area/topic" under
// "area"; "" for the tag itself), whatever the case.
func tagUnder(tag, of string) (rest string, ok bool) {
	if len(tag) < len(of) || !strings.EqualFold(tag[:len(of)], of) || len(tag) > len(of) && tag[len(of)] != '/' {
		return "", false
	}
	return tag[len(of):], true
}

// taggedPage is a page one can see that has tags.
type taggedPage struct {
	id   string
	node files.Node
	tags []string
}

// taggedPages are the pages with tags u can see, in one's own notebooks
// and those shared with one.
func (s *Service) taggedPages(ctx context.Context, u files.User) ([]taggedPage, error) {
	keys, err := s.files.StorageKeys(ctx, u)
	if err != nil {
		return nil, err
	}
	rows, err := s.q().NoteTagsIn(ctx, keys)
	if err != nil {
		return nil, err
	}
	var out []taggedPage
	var ids []int64
	for _, r := range rows {
		if n := len(out); n == 0 || out[n-1].id != r.PageID {
			out = append(out, taggedPage{id: r.PageID, node: files.Node{ID: r.FileID}})
			ids = append(ids, r.FileID)
		}
		p := &out[len(out)-1]
		p.tags = append(p.tags, r.Tag)
	}
	vis, err := s.files.ByIDs(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	seen := make(map[int64]files.Node, len(vis))
	for _, n := range vis {
		seen[n.ID] = n
	}
	kept := out[:0]
	for _, p := range out {
		if n, ok := seen[p.node.ID]; ok {
			p.node = n
			kept = append(kept, p)
		}
	}
	return kept, nil
}

// TagList lists the tags of the pages u can see, by name, each spelled as
// most pages spell it.
func (s *Service) TagList(ctx context.Context, u files.User) ([]NoteTag, error) {
	pages, err := s.taggedPages(ctx, u)
	if err != nil {
		return nil, err
	}
	spelled := map[string]map[string]int{}
	for _, p := range pages {
		for _, t := range p.tags {
			k := strings.ToLower(t)
			if spelled[k] == nil {
				spelled[k] = map[string]int{}
			}
			spelled[k][t]++
		}
	}
	count := map[string]int{}
	for _, p := range pages {
		has := map[string]bool{}
		for _, t := range p.tags {
			// The tag and those it is under, where they are tags of
			// their own: opening one shows as many pages as it says.
			for k := strings.ToLower(t); k != ""; k = k[:max(0, strings.LastIndexByte(k, '/'))] {
				if spelled[k] != nil && !has[k] {
					has[k] = true
					count[k]++
				}
			}
		}
	}
	out := make([]NoteTag, 0, len(spelled))
	for k, ways := range spelled {
		best := ""
		for w, n := range ways {
			if best == "" || n > ways[best] || n == ways[best] && w < best {
				best = w
			}
		}
		out = append(out, NoteTag{Tag: best, Count: count[k]})
	}
	slices.SortFunc(out, func(a, b NoteTag) int { return strings.Compare(strings.ToLower(a.Tag), strings.ToLower(b.Tag)) })
	return out, nil
}

// RenameTag gives a tag, and those under it, another name on every page u
// may edit: in the text and in the pages' own lists. A name already in use
// makes the two one tag. Every page is a change of its file like any
// other, with its earlier version kept.
func (s *Service) RenameTag(ctx context.Context, u files.User, from, to string) (NoteTagRenamed, error) {
	from = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(from), "#"))
	to, ok := doc.CleanTag(to)
	if !ok || from == "" {
		return NoteTagRenamed{}, ErrBadTag
	}
	out := NoteTagRenamed{Tag: to}
	pages, err := s.taggedPages(ctx, u)
	if err != nil {
		return out, err
	}
	for _, p := range pages {
		if !slices.ContainsFunc(p.tags, func(t string) bool { _, ok := tagUnder(t, from); return ok }) {
			continue
		}
		if !canEdit(p.node) {
			out.Skipped++
			continue
		}
		err := s.renameTagIn(ctx, u, p.id, from, to)
		if errors.Is(err, ErrChanged) {
			// Saved by someone in between: read it again, once.
			err = s.renameTagIn(ctx, u, p.id, from, to)
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			s.log.WarnContext(ctx, "notes: a tag was not renamed", "page", p.id, "err", err)
			out.Skipped++
			continue
		}
		out.Changed++
	}
	switch {
	case out.Changed == 0 && out.Skipped == 0:
		return out, ErrNotFound
	case out.Changed == 0:
		return out, files.ErrForbidden
	}
	return out, nil
}

// renameTagIn renames a tag on one page.
func (s *Service) renameTagIn(ctx context.Context, u files.User, id, from, to string) error {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	f, n, err := s.readFile(ctx, u, n)
	if err != nil {
		return err
	}
	name := func(t string) string {
		if rest, ok := tagUnder(t, from); ok {
			return to + rest
		}
		return t
	}
	mc := doc.MetaChange{}
	if old := listTags(f.Meta); slices.ContainsFunc(old, func(t string) bool { return name(t) != t }) {
		var m doc.Meta
		for _, t := range old {
			m.Tags = append(m.Tags, name(t))
		}
		tags := listTags(m)
		mc.Tags = &tags
	}
	d, text := doc.RenameTags(f.Doc, name)
	if _, err := s.write(ctx, u, id, n, f, d, mc); err != nil {
		return err
	}
	if text {
		// The text changed under any open editor, as from outside: they
		// load the page again.
		s.reindexed(ctx, id)
	}
	return nil
}
