package files

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
)

// New folders (Maintainer, 2026-12-10: asked to put flash cards in a new
// subfolder, /Intern Year/Flashcards, the Copilot answered that it had
// no tool to make a folder and that a file in a missing folder is
// refused). Two ways in:
//
//   - create_folder (file_actions, offered on demand, so a plain question
//     carries nothing more), a confirmed action like the other changes to
//     files, for a folder on its own;
//   - the tools that save a new file (create_file, save_answer,
//     write_document, save_figure, save_image, copy and move, and the
//     ones that save at once through Deliver) make the folder they save
//     into when it is missing, in the same confirmation, and their card
//     says so ("New folder"). Only a folder the person named: every
//     missing folder on the way must be in their own words in this chat
//     (tool.Origin.Said), never one the model made up. The folder rule
//     itself (deliver.go, Settle: which folder a new file may go in) comes
//     first; Into then takes the folder it gave.
//
// The card's decision is kept in the call's arguments (argNewFolders), as
// edit_file keeps the version it showed: the confirmed run proposes again
// with no chat to judge "named" by (tool.Call.Confirmed), and makes
// exactly the folders the card listed, no others.

// argNewFolders holds the folders a card will make, outermost first.
const argNewFolders = "new_folders"

// missingFolders is, for dir, the folder there that its missing part
// goes in (base) and the folders to make, outermost first (none when dir
// is there). A file on the way is refused, and so is a folder the
// person's switches keep from the Copilot (files.User.Kept).
func missingFolders(ctx context.Context, fs *filesvc.Service, u filesvc.User, dir string) (filesvc.Node, []string, error) {
	var missing []string
	for p := dir; ; p = path.Dir(p) {
		n, err := fs.Stat(ctx, u, p)
		if err == nil {
			if !n.IsDir {
				return n, nil, tool.Refuse(p + " is a file, not a folder")
			}
			slices.Reverse(missing)
			return n, missing, nil
		}
		if !errors.Is(err, filesvc.ErrNotFound) || p == "/" || u.Kept() != "" {
			// Kept from the Copilot (a switch hides it) is not missing:
			// it is never made anew, and the refusal says why.
			return n, nil, err
		}
		missing = append(missing, p)
	}
}

// takesNew refuses a folder the person may not add to, or one encrypted
// end to end.
func takesNew(ctx context.Context, fs *filesvc.Service, u filesvc.User, d filesvc.Node) error {
	if !d.Perm.Has(filesvc.PermCreate) {
		return tool.Refuse("you may not add files to " + d.Path)
	}
	return (module{Deps{Files: fs}}).readable(ctx, u, d.Path)
}

// saidAll says whether the person wrote the name of every folder in dirs
// in this chat.
func saidAll(o *tool.Origin, dirs []string) bool {
	for _, d := range dirs {
		if !o.Said(path.Base(d)) {
			return false
		}
	}
	return true
}

// Into checks that dir takes a new file from the person, for a tool that
// shows a card before it writes: an existing folder they may add to, or
// a missing one whose every missing folder the person named in this chat
// and whose nearest existing folder they may add to. For a missing one
// the answer is the folder as it will be (its path, the rights of the
// folder it goes in), and the folders to make are recorded for the card
// (NewFolderField) and the confirmed run (MakeFolders).
func Into(ctx context.Context, fs *filesvc.Service, c *tool.Call, dir string) (filesvc.Node, error) {
	dir = cleanPath(dir)
	u := c.Person.Files
	agreed := c.Args.Strs(argNewFolders)
	delete(c.Args, argNewFolders) // never the model's own list
	base, missing, err := missingFolders(ctx, fs, u, dir)
	if err != nil {
		return base, err
	}
	if err := takesNew(ctx, fs, u, base); err != nil {
		return base, err
	}
	if len(missing) == 0 {
		return base, nil
	}
	ok := saidAll(c.Origin, missing)
	if c.Confirmed {
		// The confirmed run: the folders the card listed, and only those.
		ok = !slices.ContainsFunc(missing, func(m string) bool { return !slices.Contains(agreed, m) })
	}
	if !ok {
		return base, tool.Refuse("there is no folder " + dir + "; a new folder is made only when the person names it")
	}
	c.Args[argNewFolders] = anyList(missing)
	return filesvc.Node{Path: dir, Name: path.Base(dir), IsDir: true, Perm: base.Perm}, nil
}

// NewFolderField is the card's line for the folders Into will make, and
// false when there are none.
func NewFolderField(c *tool.Call) (tool.ActionField, bool) {
	dirs := c.Args.Strs(argNewFolders)
	if len(dirs) == 0 {
		return tool.ActionField{}, false
	}
	label := "New folder"
	if len(dirs) > 1 {
		label = "New folders"
	}
	return tool.ActionField{Label: label, Value: strings.Join(dirs, "\n")}, true
}

// WithNewFolder puts NewFolderField first on a card's fields, when Into
// will make a folder.
func WithNewFolder(c *tool.Call, fields []tool.ActionField) []tool.ActionField {
	if f, ok := NewFolderField(c); ok {
		return append([]tool.ActionField{f}, fields...)
	}
	return fields
}

// MakeFolders makes the folders Into recorded, on the confirmed run,
// before the file is written; one made meanwhile is fine. The answer is
// the sentence for the tool's result ("" when none were to be made).
func MakeFolders(ctx context.Context, fs *filesvc.Service, c *tool.Call) (string, error) {
	dirs := c.Args.Strs(argNewFolders)
	if err := mkdirs(ctx, fs, c.Person.Files, dirs); err != nil {
		return "", err
	}
	return madeLine(dirs), nil
}

// mkdirs makes dirs in order (outermost first).
func mkdirs(ctx context.Context, fs *filesvc.Service, u filesvc.User, dirs []string) error {
	for _, d := range dirs {
		if _, err := fs.Mkdir(ctx, u, d); err != nil && !errors.Is(err, filesvc.ErrExists) {
			return err
		}
	}
	return nil
}

// madeLine says which folders were made.
func madeLine(dirs []string) string {
	switch len(dirs) {
	case 0:
		return ""
	case 1:
		return "Made the folder " + dirs[0] + ". "
	}
	return "Made the folders " + strings.Join(dirs, ", ") + ". "
}

// createFolder is create_folder: a new folder (and any missing folders
// above it) on the person's yes. Any place they may add to: the card
// shows where, and nothing is written before the yes.
func (m module) createFolder() *tool.Tool {
	return &tool.Tool{
		Name:  "create_folder",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Make a folder",
		Kind:  tool.Action,
		Description: "Make a new folder in the person's files, with any missing folders above it. " +
			"To save a new file into a new folder the person named, give that folder to the saving tool instead: it makes the folder in the same confirmation.",
		Params:  `{"type":"object","properties":{"path":{"type":"string","description":"The new folder, e.g. /Intern Year/Flashcards"}},"required":["path"]}`,
		Access:  tool.Access{Area: "files", Check: "files.Service as the person: create permission on the folder it goes in; never over an existing item; end-to-end folders refused"},
		Cites:   []string{"folder"},
		Timeout: time.Minute, MaxResult: 1000,
		Label: func(a tool.Args) string { return "Making the folder " + path.Base(cleanPath(a.Str("path"))) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			p, missing, err := m.newFolder(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields := []tool.ActionField{{Label: "In", Value: path.Dir(p)}, {Label: "Name", Value: path.Base(p)}}
			if len(missing) > 1 {
				fields = append(fields, tool.ActionField{Label: "Also made", Value: strings.Join(missing[:len(missing)-1], "\n")})
			}
			return tool.Proposal{Summary: "Make the folder " + path.Base(p), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p, missing, err := m.newFolder(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			if err := mkdirs(ctx, m.Files, c.Person.Files, missing); err != nil {
				return tool.Result{}, err
			}
			n, err := m.Files.Stat(ctx, c.Person.Files, p)
			if err != nil {
				return tool.Result{}, err
			}
			line, err := m.cite(ctx, c, n)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: made " + line, Note: "made " + n.Name, Link: Link(n.Path)}, nil
		},
	}
}

// newFolder is create_folder's folder and the folders to make for it,
// outermost first, refusing one that is there already.
func (m module) newFolder(ctx context.Context, c *tool.Call) (string, []string, error) {
	p := cleanPath(c.Args.Str("path"))
	if p == "/" {
		return p, nil, tool.Refuse("path must name the new folder, e.g. /Notes/2026")
	}
	base, missing, err := missingFolders(ctx, m.Files, c.Person.Files, p)
	if err != nil {
		return p, nil, err
	}
	if len(missing) == 0 {
		return p, nil, tool.Refuse(p + " exists already")
	}
	if err := takesNew(ctx, m.Files, c.Person.Files, base); err != nil {
		return p, nil, err
	}
	c.Args["path"] = p
	return p, missing, nil
}
