package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// The notebook's settings file, /Notebooks/<notebook>/_notebook.json
// (docs/notes-v2.md, B2; docs/notes-syntax/README.md, "The notebook's
// settings file"): the notebook's colour, kind and place among the
// notebooks, and each section's colour and place among the sections. Losing it loses
// colours and order, nothing else. It replaces note_folders, which is
// read only for a notebook whose file does not say yet.
//
// The file is the truth; note_notebooks holds it as last read (indexed
// on every write through any door, like a page). Keys Hearth does not
// know (those later steps add, or another tool's) are kept as they were.

// SettingsFile is the settings file's name in a notebook's folder.
const SettingsFile = "_notebook.json"

// Settings is what Notes reads from a settings file.
type Settings struct {
	Color string `json:"color,omitempty"`
	Order string `json:"order,omitempty"`
	// Kind is what sort of notebook it is: empty for an ordinary one,
	// KindDiary for a diary (one page a day, titled with its date).
	Kind     string                     `json:"kind,omitempty"`
	Sections map[string]SectionSettings `json:"sections,omitempty"`
}

// SectionSettings is one section's look and place, by its folder's name.
type SectionSettings struct {
	Color string `json:"color,omitempty"`
	Order string `json:"order,omitempty"`
}

// isSettings: the storage path is a notebook's settings file.
func isSettings(key, p string) bool {
	parts := strings.Split(p, "/")
	return strings.HasPrefix(key, "home:") && len(parts) == 3 && parts[0] == Root && parts[2] == SettingsFile
}

// parseSettings reads a settings file (an unreadable one says nothing).
func parseSettings(b []byte) Settings {
	var st Settings
	_ = json.Unmarshal(b, &st)
	return st
}

// indexNotebookFile reads a notebook's settings file after a write and
// keeps it in note_notebooks.
func (s *Service) indexNotebookFile(ctx context.Context, u files.User, key, inner string) error {
	scoped, err := s.files.StorageUser(ctx, u, key, files.PermRead)
	if err != nil {
		return err
	}
	b, n, err := s.readPage(ctx, scoped, "/"+inner)
	if err != nil {
		return err
	}
	folder, err := s.q().NoteEntry(ctx, n.ID)
	if err != nil || folder.ParentID == nil {
		return err
	}
	return s.indexNotebook(ctx, *folder.ParentID, n.ID, n.ETag, b)
}

// indexNotebook keeps one notebook's settings as read.
func (s *Service) indexNotebook(ctx context.Context, folderID, fileID int64, etag string, b []byte) error {
	st := parseSettings(b)
	raw, _ := json.Marshal(st)
	return s.q().UpsertNoteNotebook(ctx, store.UpsertNoteNotebookParams{FolderID: folderID, FileID: fileID, Settings: raw, Etag: etag})
}

// settingsOf are the settings of these notebook folders as indexed.
func (s *Service) settingsOf(ctx context.Context, ids []int64) (map[int64]Settings, error) {
	rows, err := s.q().NoteNotebooks(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[int64]Settings{}
	for _, r := range rows {
		var st Settings
		_ = json.Unmarshal(r.Settings, &st)
		out[r.FolderID] = st
	}
	return out, nil
}

// changeSettings reads a notebook's settings file, lets change edit its
// keys, and writes it back (conditionally: a refused write is read again,
// up to three times), keeping every key it did not touch as it was.
// nb is the notebook folder in u's tree.
func (s *Service) changeSettings(ctx context.Context, u files.User, nb files.Node, change func(raw map[string]json.RawMessage) error) error {
	p := path.Join(nb.Path, SettingsFile)
	for range 3 {
		raw := map[string]json.RawMessage{}
		opt := files.WriteOptions{IfNoneMatch: "*"}
		b, n, err := s.readPage(ctx, u, p)
		switch {
		case err == nil:
			if len(bytes.TrimSpace(b)) > 0 {
				if err := json.Unmarshal(b, &raw); err != nil {
					return errors.New("the notebook's settings file is not JSON; it was left as it is")
				}
			}
			opt = files.WriteOptions{IfMatch: n.ETag}
		case !errors.Is(err, files.ErrNotFound):
			return err
		}
		if err := change(raw); err != nil {
			return err
		}
		out, err := json.MarshalIndent(raw, "", "  ")
		if err != nil {
			return err
		}
		out = append(out, '\n')
		if bytes.Equal(out, b) {
			return nil
		}
		wn, _, err := s.files.Write(ctx, u, p, bytes.NewReader(out), int64(len(out)), opt)
		if errors.Is(err, files.ErrPrecondition) || errors.Is(err, files.ErrExists) {
			continue
		}
		if err != nil {
			return err
		}
		return s.indexNotebook(ctx, nb.ID, wn.ID, wn.ETag, out)
	}
	return ErrChanged
}

// setKey sets (or, with an empty value, removes) a string key of an
// object held raw.
func setKey(obj map[string]json.RawMessage, key, value string) {
	if value == "" {
		delete(obj, key)
		return
	}
	b, _ := json.Marshal(value)
	obj[key] = b
}

// sectionsOf is the "sections" object of raw settings, each section's
// object kept raw (keys Hearth does not know stay).
func sectionsOf(raw map[string]json.RawMessage) map[string]map[string]json.RawMessage {
	out := map[string]map[string]json.RawMessage{}
	var secs map[string]json.RawMessage
	_ = json.Unmarshal(raw["sections"], &secs)
	for name, v := range secs {
		m := map[string]json.RawMessage{}
		_ = json.Unmarshal(v, &m)
		out[name] = m
	}
	return out
}

// putSections writes the sections back into raw settings (none: the key
// goes).
func putSections(raw map[string]json.RawMessage, secs map[string]map[string]json.RawMessage) {
	for name, m := range secs {
		if len(m) == 0 {
			delete(secs, name)
		}
	}
	if len(secs) == 0 {
		delete(raw, "sections")
		return
	}
	b, _ := json.Marshal(secs)
	raw["sections"] = b
}

// sortedByOrder sorts items by their order keys where both have one;
// items without come after those with, by their legacy position (the
// database's, before syntax v2), then by name.
type orderedItem struct {
	key      string
	position float64
	name     string
}

func lessOrdered(a, b orderedItem) bool {
	switch {
	case a.key != "" && b.key != "":
		if a.key != b.key {
			return a.key < b.key
		}
	case a.key != "":
		return true
	case b.key != "":
		return false
	case a.position != b.position:
		return a.position < b.position
	}
	return strings.ToLower(a.name) < strings.ToLower(b.name)
}

// sortOrdered sorts a slice by a key function giving orderedItems.
func sortOrdered[T any](xs []T, item func(T) orderedItem) {
	sort.SliceStable(xs, func(i, j int) bool { return lessOrdered(item(xs[i]), item(xs[j])) })
}
