package notes

import (
	"context"
	"sort"
	"strings"

	"hearth/internal/files"
)

// A notebook's public link (shares, notebooklinks.go): the visitor's page
// shows the notebook as Notes lays it out, read-only, rather than a
// folder of .md files. LinkOutline gives that page its sections and
// pages in Notes' order; the page's text comes through the link's own
// content address, as any file of the link.

// LinkOutline is a notebook (or one section) as a link's visitor sees it.
type LinkOutline struct {
	Sections []LinkSection `json:"sections"`
}

// LinkSection is one section and its pages.
type LinkSection struct {
	Name  string     `json:"name"`
	Color string     `json:"color,omitempty"`
	Pages []LinkPage `json:"pages"`
}

// LinkPage is one page: its title, its file's path inside the link, and
// how deep it sits under other pages (0: at the section's top).
type LinkPage struct {
	Title string `json:"title"`
	Path  string `json:"path"`
	Level int    `json:"level"`
}

// LinkOutline lists what a link to a notebook or a section shows. u is
// the link's scoped user (the shared folder at "/"), rootID the shared
// folder's id and kind what it is ("notebook" or "section", FolderKind);
// name is the section's own name when the link is to one. Pages filed in
// a section from elsewhere are left out: their files are not inside the
// link.
func (s *Service) LinkOutline(ctx context.Context, u files.User, rootID int64, kind, name string) (LinkOutline, error) {
	out := LinkOutline{Sections: []LinkSection{}}
	if kind == "section" {
		pages, err := s.linkPages(ctx, u, "/")
		if err != nil {
			return out, err
		}
		out.Sections = append(out.Sections, LinkSection{Name: name, Pages: pages})
		return out, nil
	}
	_, children, err := s.files.List(ctx, u, "/")
	if err != nil {
		return out, err
	}
	settings, err := s.settingsOf(ctx, []int64{rootID})
	if err != nil {
		return out, err
	}
	st := settings[rootID]
	type dir struct {
		sec  LinkSection
		path string
		key  string
	}
	var dirs []dir
	for _, c := range subfolders(children) {
		ss := st.Sections[c.Name]
		dirs = append(dirs, dir{sec: LinkSection{Name: c.Name, Color: ss.Color}, path: c.Path, key: ss.Order})
	}
	sortOrdered(dirs, func(d dir) orderedItem { return orderedItem{key: d.key, name: d.sec.Name} })
	for _, d := range dirs {
		if d.sec.Pages, err = s.linkPages(ctx, u, d.path); err != nil {
			return out, err
		}
		out.Sections = append(out.Sections, d.sec)
	}
	return out, nil
}

// linkPages are a section folder's pages in reading order (inTreeOrder,
// as the section's list in Notes), then any page the index has not read
// yet (a file a sync client just put there), by name.
func (s *Service) linkPages(ctx context.Context, u files.User, dir string) ([]LinkPage, error) {
	var found []listed
	if err := s.sectionFiles(ctx, u, dir, "", 0, &found); err != nil {
		return nil, err
	}
	byID := map[int64]listed{}
	ids := make([]int64, 0, len(found))
	for _, f := range found {
		byID[f.node.ID] = f
		ids = append(ids, f.node.ID)
	}
	rows, err := s.q().NotePagesByFiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	pathOf := map[string]string{}
	indexed := map[int64]bool{}
	for _, r := range rows {
		pathOf[r.ID] = byID[r.FileID].node.Path
		indexed[r.FileID] = true
	}
	out := []LinkPage{}
	for _, p := range s.inTreeOrder(rows, byID) {
		out = append(out, LinkPage{Title: p.Title, Path: pathOf[p.ID], Level: p.Level})
	}
	var rest []LinkPage
	for _, f := range found {
		if !indexed[f.node.ID] {
			rest = append(rest, LinkPage{Title: titleOf(f.node.Name), Path: f.node.Path})
		}
	}
	sort.SliceStable(rest, func(i, j int) bool { return strings.ToLower(rest[i].Title) < strings.ToLower(rest[j].Title) })
	return append(out, rest...), nil
}
