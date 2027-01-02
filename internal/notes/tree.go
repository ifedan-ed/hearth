package notes

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// NoteSection is a section of a notebook: a folder of pages. Its colour
// and order come from the notebook's settings file.
type NoteSection struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
	Order string `json:"order,omitempty" doc:"Its place among the sections (a key compared as text)"`
	// Default marks the person's default folder (defaultfolder.go).
	Default bool `json:"default,omitempty" doc:"The default folder: new notes made outside a folder go here; it cannot be deleted or renamed"`
}

// Notebook is a notebook as one person sees it: their own (in
// /Notebooks) or shared with them (a shared notebook folder, wherever its
// share sits in their Files).
type Notebook struct {
	ID       int64         `json:"id"`
	Name     string        `json:"name"`
	Color    string        `json:"color"`
	Order    string        `json:"order,omitempty" doc:"Its place among the notebooks (a key compared as text)"`
	Path     string        `json:"path" doc:"Where it is in the person's Files"`
	Shared   bool          `json:"shared" doc:"Shared with this person by someone else"`
	Owner    string        `json:"owner,omitempty"`
	CanEdit  bool          `json:"canEdit"`
	Sections []NoteSection `json:"sections"`
	Perm     files.Perm    `json:"permissions"`
	// Default marks the notebook holding the default folder.
	Default bool `json:"default,omitempty" doc:"Holds the default folder; it cannot be deleted or renamed"`
	// Kind is from the notebook's settings file: empty for an ordinary
	// notebook, "diary" for a diary.
	Kind string `json:"kind,omitempty" doc:"diary: a diary, one page a day named by its date (2026-12-23); absent: an ordinary notebook"`
}

// KindDiary marks a diary in a notebook's settings file. A diary is an
// ordinary notebook folder with one page a day, named by its date
// (diary.go); nothing else about its files differs, so a sync client or
// another tool sees plain Markdown pages, in the order of their days.
const KindDiary = "diary"

// visibleDir is a folder of the given kind ("notebook" or "section") that
// u can see, by its id.
func (s *Service) visibleDir(ctx context.Context, u files.User, id int64, kind string) (files.Node, store.NoteEntryRow, error) {
	ns, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, store.NoteEntryRow{}, err
	}
	if len(ns) == 0 {
		return files.Node{}, store.NoteEntryRow{}, ErrNotFound
	}
	e, err := s.q().NoteEntry(ctx, id)
	if err != nil {
		return files.Node{}, store.NoteEntryRow{}, ErrNotFound
	}
	if kindOf(e.StorageKey, e.Path, e.IsDir) != kind {
		if kind == "notebook" {
			return files.Node{}, e, ErrNotNotebook
		}
		return files.Node{}, e, ErrNotSection
	}
	return ns[0], e, nil
}

// subfolders are a folder's folders that hold pages (not _resources, not
// hidden ones).
func subfolders(children []files.Node) []files.Node {
	var out []files.Node
	for _, c := range children {
		if c.IsDir && c.Name != resourceDir && !strings.HasPrefix(c.Name, ".") {
			out = append(out, c)
		}
	}
	return out
}

// Notebooks lists one's notebooks and those shared with one, each with its
// sections. Folders made in Files (or by a sync client) show at once.
func (s *Service) Notebooks(ctx context.Context, u files.User) ([]Notebook, error) {
	var out []Notebook
	if _, children, err := s.files.List(ctx, u, "/"+Root); err == nil {
		for _, c := range subfolders(children) {
			out = append(out, Notebook{ID: c.ID, Name: c.Name, Path: c.Path, Perm: c.Perm, Shared: c.Mount != "", Owner: c.Owner})
		}
	} else if !errors.Is(err, files.ErrNotFound) {
		return nil, err
	}
	// Notebooks shared with one: shares whose folder is someone's notebook.
	_, top, err := s.files.List(ctx, u, "/")
	if err != nil {
		return nil, err
	}
	for _, c := range top {
		if c.Mount != files.MountShare || !c.IsDir {
			continue
		}
		e, err := s.q().NoteEntry(ctx, c.ID)
		if err != nil || kindOf(e.StorageKey, e.Path, e.IsDir) != "notebook" {
			continue
		}
		out = append(out, Notebook{ID: c.ID, Name: c.Name, Path: c.Path, Perm: c.Perm, Shared: true, Owner: c.Owner})
	}
	ids := []int64{}
	for i := range out {
		nb := &out[i]
		nb.CanEdit = nb.Perm.Has(files.PermCreate | files.PermUpdate)
		ids = append(ids, nb.ID)
		_, children, err := s.files.List(ctx, u, nb.Path)
		if err != nil {
			s.log.WarnContext(ctx, "notes: notebook unreadable", "path", nb.Path, "err", err)
			continue
		}
		for _, c := range subfolders(children) {
			nb.Sections = append(nb.Sections, NoteSection{ID: c.ID, Name: c.Name})
			ids = append(ids, c.ID)
		}
	}
	// Colours and order: the settings files, else what the database
	// held before syntax v2 (note_folders), until the migration writes it.
	nbIDs := make([]int64, len(out))
	for i := range out {
		nbIDs[i] = out[i].ID
	}
	settings, err := s.settingsOf(ctx, nbIDs)
	if err != nil {
		return nil, err
	}
	legacy, err := s.q().NoteFolders(ctx, ids)
	if err != nil {
		return nil, err
	}
	old := map[int64]store.NoteFolder{}
	for _, f := range legacy {
		old[f.FileID] = f
	}
	for i := range out {
		nb := &out[i]
		st, hasFile := settings[nb.ID]
		nb.Color, nb.Order = st.Color, st.Order
		if st.Kind == KindDiary {
			nb.Kind = KindDiary
		}
		if !hasFile {
			nb.Color = old[nb.ID].Color
		}
		if nb.Sections == nil {
			nb.Sections = []NoteSection{}
		}
		for j := range nb.Sections {
			sc := &nb.Sections[j]
			if ss, ok := st.Sections[sc.Name]; ok {
				sc.Color, sc.Order = ss.Color, ss.Order
			} else if !hasFile {
				sc.Color = old[sc.ID].Color
			}
		}
		sortOrdered(nb.Sections, func(x NoteSection) orderedItem {
			return orderedItem{key: x.Order, position: old[x.ID].Position, name: x.Name}
		})
	}
	sortOrdered(out, func(x Notebook) orderedItem {
		return orderedItem{key: x.Order, position: old[x.ID].Position, name: x.Name}
	})
	// One's own notebooks before those shared with one, each group in
	// its own order.
	sort.SliceStable(out, func(a, b int) bool { return !out[a].Shared && out[b].Shared })
	if out == nil {
		out = []Notebook{}
	}
	markDefault(out)
	return out, nil
}

// FirstSection is the name of the section a new notebook starts with.
const FirstSection = "General"

// DaysSection is the section a new diary keeps its days in.
const DaysSection = "Days"

// CreateNotebook makes a notebook in one's /Notebooks, with one section.
func (s *Service) CreateNotebook(ctx context.Context, u files.User, name string) (Notebook, error) {
	return s.CreateNotebookOf(ctx, u, name, "")
}

// CreateNotebookOf makes a notebook of a kind: "" for an ordinary one,
// KindDiary for a diary, whose kind its settings file then says.
func (s *Service) CreateNotebookOf(ctx context.Context, u files.User, name, kind string) (Notebook, error) {
	if kind != "" && kind != KindDiary {
		return Notebook{}, fault.Invalid("notebook_kind", "Choose a notebook or a diary")
	}
	name, err := cleanName(name)
	if err != nil {
		return Notebook{}, err
	}
	if _, err := s.files.Mkdir(ctx, u, "/"+Root); err != nil && !errors.Is(err, files.ErrExists) {
		return Notebook{}, err
	}
	if name == resourceDir {
		return Notebook{}, ErrBadName
	}
	nb, err := s.files.Mkdir(ctx, u, "/"+Root+"/"+name)
	if err != nil {
		return Notebook{}, err
	}
	first := FirstSection
	if kind == KindDiary {
		first = DaysSection
	}
	sec, err := s.files.Mkdir(ctx, u, nb.Path+"/"+first)
	if err != nil {
		return Notebook{}, err
	}
	if kind != "" {
		if err := s.changeSettings(ctx, u, nb, func(raw map[string]json.RawMessage) error {
			setKey(raw, "kind", kind)
			return nil
		}); err != nil {
			return Notebook{}, err
		}
	}
	return Notebook{ID: nb.ID, Name: nb.Name, Path: nb.Path, Perm: nb.Perm, CanEdit: true, Kind: kind,
		Sections: []NoteSection{{ID: sec.ID, Name: sec.Name}}}, nil
}

// NoteStyle is a notebook's or section's look and place.
type NoteStyle struct {
	Name  string  `json:"name,omitempty" maxLength:"120" doc:"A new name; empty keeps it"`
	Color *string `json:"color,omitempty" maxLength:"20" pattern:"^(#[0-9a-fA-F]{6})?$"`
	// After moves it: to just after the notebook or section with this id,
	// or to the top with 0.
	After *int64 `json:"after,omitempty" doc:"Put it after the notebook or section with this id; 0 puts it first"`
}

// UpdateFolder renames a notebook or section and sets its colour and
// place, in the notebook's settings file. kind is "notebook" or
// "section".
func (s *Service) UpdateFolder(ctx context.Context, u files.User, id int64, kind string, st NoteStyle) (files.Node, error) {
	n, e, err := s.visibleDir(ctx, u, id, kind)
	if err != nil {
		return n, err
	}
	if !n.Perm.Has(files.PermUpdate) {
		return n, files.ErrForbidden
	}
	oldName := n.Name
	if st.Name != "" && st.Name != n.Name {
		name, err := cleanName(st.Name)
		if err != nil || name == resourceDir {
			return n, ErrBadName
		}
		if n.Mount != "" {
			return n, fault.New(403, "shared_notebook", "Only the owner renames a shared notebook")
		}
		if err := s.refuseDefault(ctx, u, id); err != nil {
			return n, err
		}
		if n, _, err = s.files.Move(ctx, u, n.Path, path.Join(path.Dir(n.Path), name), false, nil); err != nil {
			return n, err
		}
		s.refile(context.WithoutCancel(ctx), u, e, path.Dir(e.Path)+"/"+n.Name)
	}
	renamed := kind == "section" && n.Name != oldName
	if st.Color == nil && st.After == nil && !renamed {
		return n, nil
	}
	nb := n
	if kind == "section" {
		parent, err := s.files.Stat(ctx, u, path.Dir(n.Path))
		if err != nil {
			return n, err
		}
		nb = parent
	}
	key := ""
	if st.After != nil {
		if key, err = s.folderKey(ctx, u, nb, n, kind, *st.After); err != nil {
			return n, err
		}
	}
	err = s.changeSettings(ctx, u, nb, func(raw map[string]json.RawMessage) error {
		if kind == "notebook" {
			if st.Color != nil {
				setKey(raw, "color", *st.Color)
			}
			if st.After != nil {
				setKey(raw, "order", key)
			}
			return nil
		}
		secs := sectionsOf(raw)
		sec := secs[oldName]
		if renamed {
			delete(secs, oldName)
		}
		if sec == nil {
			sec = map[string]json.RawMessage{}
		}
		if st.Color != nil {
			setKey(sec, "color", *st.Color)
		}
		if st.After != nil {
			setKey(sec, "order", key)
		}
		secs[n.Name] = sec
		putSections(raw, secs)
		return nil
	})
	return n, err
}

// folderKey is the order key that puts folder n just after the sibling
// with id after (0: first): among the notebooks, or among nb's sections.
// Siblings with no key yet get theirs in the same write (the list's
// order as shown), so the move is one change of one file.
func (s *Service) folderKey(ctx context.Context, u files.User, nb, n files.Node, kind string, after int64) (string, error) {
	books, err := s.Notebooks(ctx, u)
	if err != nil {
		return "", err
	}
	var sib []orderedItem
	var ids []int64
	for _, b := range books {
		if kind == "notebook" {
			if b.ID != n.ID && !b.Shared {
				sib = append(sib, orderedItem{key: b.Order, name: b.Name})
				ids = append(ids, b.ID)
			}
			continue
		}
		if b.ID != nb.ID {
			continue
		}
		for _, sc := range b.Sections {
			if sc.ID != n.ID {
				sib = append(sib, orderedItem{key: sc.Order, name: sc.Name})
				ids = append(ids, sc.ID)
			}
		}
	}
	at := 0
	if after != 0 {
		at = -1
		for i, id := range ids {
			if id == after {
				at = i + 1
			}
		}
		if at < 0 {
			return "", ErrNotFound
		}
	}
	keys, missing := placeKeys(sib, at)
	if missing && kind == "section" {
		// Give every section of the notebook its key first.
		all := make([]string, len(sib))
		for i := range sib {
			all[i] = sib[i].name
		}
		spread := spreadKeys(len(sib))
		if err := s.changeSettings(ctx, u, nb, func(raw map[string]json.RawMessage) error {
			secs := sectionsOf(raw)
			for i, name := range all {
				m := secs[name]
				if m == nil {
					m = map[string]json.RawMessage{}
				}
				setKey(m, "order", spread[i])
				secs[name] = m
			}
			putSections(raw, secs)
			return nil
		}); err != nil {
			return "", err
		}
		for i := range sib {
			sib[i].key = spread[i]
		}
		keys, _ = placeKeys(sib, at)
	} else if missing {
		for i, id := range ids {
			k := spreadKeys(len(ids))[i]
			for _, b := range books {
				if b.ID == id {
					if err := s.changeSettings(ctx, u, b.node(), func(raw map[string]json.RawMessage) error { setKey(raw, "order", k); return nil }); err != nil {
						return "", err
					}
				}
			}
			sib[i].key = k
		}
		keys, _ = placeKeys(sib, at)
	}
	return keys, nil
}

// node is the notebook's folder as a files node (for its settings file).
func (nb Notebook) node() files.Node { return files.Node{ID: nb.ID, Path: nb.Path, Name: nb.Name} }

// DeleteFolder sends a notebook or section to the trash (a notebook shared
// with one is left instead, as deleting a share does in Files). The
// default folder and its notebook are refused (ErrDefaultFolder).
func (s *Service) DeleteFolder(ctx context.Context, u files.User, id int64, kind string) error {
	n, _, err := s.visibleDir(ctx, u, id, kind)
	if err != nil {
		return err
	}
	if err := s.refuseDefault(ctx, u, id); err != nil {
		return err
	}
	return s.files.Delete(ctx, u, n.Path, nil)
}

// CreateSection makes a section in a notebook.
func (s *Service) CreateSection(ctx context.Context, u files.User, notebookID int64, name string) (NoteSection, error) {
	nb, _, err := s.visibleDir(ctx, u, notebookID, "notebook")
	if err != nil {
		return NoteSection{}, err
	}
	name, err = cleanName(name)
	if err != nil || name == resourceDir {
		return NoteSection{}, ErrBadName
	}
	n, err := s.files.Mkdir(ctx, u, nb.Path+"/"+name)
	if err != nil {
		return NoteSection{}, err
	}
	return NoteSection{ID: n.ID, Name: n.Name}, nil
}
