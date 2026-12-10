package notes

import (
	"context"
	"errors"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// The default folder (docs/decisions.md, 2026-12-09, "Notes' default
// folder"): as in Apple Notes, every person has one folder that new notes
// made outside a folder go into, and it is never deleted or renamed. It is
// the section named DefaultName in the person's own notebook named
// DefaultName; failing that, the first section of that name in their own
// notebooks, in the order the list shows them (what the native apps made
// before Hearth said which folder was the default). A notebook shared with
// one by someone else is never one's default, whatever its name.
//
// Hearth is the one definition: the notebooks list marks the folder and
// its notebook with `default: true`, and the apps read that flag rather
// than work it out themselves. The files layer asks the same definition
// (keeps), so Files, WebDAV, the sync apps and the API's files endpoints
// refuse what Notes refuses.

// DefaultName is the name of the default notebook and of its section.
const DefaultName = "Notes"

// ErrDefaultFolder refuses deleting or renaming the default folder or its
// notebook through Notes. Moving pages out of it, or emptying it, stays
// allowed. Through the files layer the same refusal is files.ErrKeptFolder
// (403 kept_folder) with keptDefault's words.
var ErrDefaultFolder = fault.Conflict("default_folder", "Notes is the default folder: it cannot be deleted or renamed")

// markDefault finds the default folder in books, a person's notebooks in
// the order the list shows them, and sets Default on it and on its
// notebook. It answers the notebook's and the section's positions, or
// -1, -1 when the person has none yet.
func markDefault(books []Notebook) (int, int) {
	find := func(i int) int {
		for j, sc := range books[i].Sections {
			if sc.Name == DefaultName {
				return j
			}
		}
		return -1
	}
	at, sec := -1, -1
	for i, nb := range books {
		if nb.Shared {
			continue
		}
		j := find(i)
		if j < 0 {
			continue
		}
		if nb.Name == DefaultName {
			at, sec = i, j
			break
		}
		if at < 0 {
			at, sec = i, j
		}
	}
	if at >= 0 {
		books[at].Default = true
		books[at].Sections[sec].Default = true
	}
	return at, sec
}

// NoteDefault names the default folder: its notebook and its section.
type NoteDefault struct {
	NotebookID int64 `json:"notebookId"`
	SectionID  int64 `json:"sectionId"`
}

// DefaultFolder is the person's default folder, made when missing: the
// section Notes in the notebook Notes under their /Notebooks (the
// notebook too when it is not there). Two calls at once make it once: a
// folder that appeared meanwhile is taken as it is.
func (s *Service) DefaultFolder(ctx context.Context, u files.User) (NoteDefault, error) {
	books, err := s.Notebooks(ctx, u)
	if err != nil {
		return NoteDefault{}, err
	}
	if i, j := markDefault(books); i >= 0 {
		return NoteDefault{NotebookID: books[i].ID, SectionID: books[i].Sections[j].ID}, nil
	}
	nb, err := s.mkdirOnce(ctx, u, "/"+Root)
	if err == nil {
		nb, err = s.mkdirOnce(ctx, u, "/"+Root+"/"+DefaultName)
	}
	if err != nil {
		return NoteDefault{}, err
	}
	if nb.Mount != "" {
		// Someone else's notebook named Notes sits where one's own would:
		// one's own cannot be made beside it.
		return NoteDefault{}, ErrDefaultTaken
	}
	sec, err := s.mkdirOnce(ctx, u, nb.Path+"/"+DefaultName)
	if err != nil {
		return NoteDefault{}, err
	}
	return NoteDefault{NotebookID: nb.ID, SectionID: sec.ID}, nil
}

// ErrDefaultTaken: the default folder cannot be made because a notebook
// shared with one, named Notes, has its place in one's /Notebooks.
var ErrDefaultTaken = fault.Conflict("default_taken", "A shared notebook named Notes is in the way: rename or move it in Files")

// mkdirOnce makes a folder, or answers the one already there.
func (s *Service) mkdirOnce(ctx context.Context, u files.User, p string) (files.Node, error) {
	n, err := s.files.Mkdir(ctx, u, p)
	if errors.Is(err, files.ErrExists) {
		return s.files.Stat(ctx, u, p)
	}
	return n, err
}

// refuseDefault answers ErrDefaultFolder when the notebook or section id is
// u's default folder or the notebook holding it.
func (s *Service) refuseDefault(ctx context.Context, u files.User, id int64) error {
	books, err := s.Notebooks(ctx, u)
	if err != nil {
		return err
	}
	if i, j := markDefault(books); i >= 0 && (books[i].ID == id || books[i].Sections[j].ID == id) {
		return ErrDefaultFolder
	}
	return nil
}

// The words of the files layer's refusals (files.ErrKeptFolder), by what the
// folder is to the default.
const (
	keptDefault  = "This is Notes' default folder: it cannot be deleted, moved or renamed"
	keptNotebook = "This notebook holds Notes' default folder: it cannot be deleted, moved or renamed"
	keptRoot     = "Notebooks holds Notes' default folder: it cannot be deleted, moved or renamed"
)

// keeps is the files layer's Keeper (files.AddKeeper): the person's
// default folder, its notebook and /Notebooks stay where they are, so
// deleting, moving or renaming any of them through any door is refused
// (a folder above the default takes it along). inner is a path in the
// person's own files. Only a path that could be one of them is looked
// up: /Notebooks, a notebook in it, or a section named DefaultName, so
// every other change pays a string test.
func (s *Service) keeps(ctx context.Context, u files.User, inner string) (string, error) {
	parts := strings.Split(inner, "/")
	if parts[0] != Root || len(parts) > 3 || len(parts) == 3 && parts[2] != DefaultName {
		return "", nil
	}
	books, err := s.Notebooks(ctx, u)
	if err != nil {
		return "", err
	}
	for _, nb := range books {
		if !nb.Default {
			continue
		}
		for _, sc := range nb.Sections {
			if !sc.Default {
				continue
			}
			switch "/" + inner {
			case nb.Path + "/" + sc.Name:
				return keptDefault, nil
			case nb.Path:
				return keptNotebook, nil
			case "/" + Root:
				return keptRoot, nil
			}
		}
	}
	return "", nil
}
