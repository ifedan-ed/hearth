package files

import (
	"context"
	"errors"
	"path"
	"strings"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
)

// Delivering what the Copilot makes (Maintainer, 2026-12-02: "a deliverable
// lands in its proper place as a file in his Files"): a page or a chart
// the person asked for is written as a new file, in the folder they
// named or else in their Copilot folder, and the chat shows it as one
// result card. Only ever a new file under a name nothing has (FreeName,
// If-None-Match), so nothing of theirs is changed; changing an existing
// file stays a confirmed action (edit_file, write_svg). A person who keeps
// the Copilot out of their files (Settings, Copilot) gets the result in
// the chat only.
//
// "Named" is decided here, never left to the model (Maintainer, 2026-12-09:
// the Copilot only saves to a folder you name, else the Copilot folder;
// docs/decisions.md). A model given a folder parameter fills it on its
// own: flash cards went into a folder of his that nothing in the chat had
// named. So a folder the model passes is used only when the person named
// it in this chat (namedHere); otherwise the file goes to the Copilot
// folder and the result says so, with where it went.

// DeliverFolder is where deliverables go when no folder is named.
const DeliverFolder = "/Copilot"

// ErrNotDelivered says the person keeps the Copilot out of their files:
// the result stays in the chat. Callers say so; it is not a failure.
var ErrNotDelivered = errors.New("the Copilot is kept out of their files")

// Delivered is a file Deliver wrote, and Where, the sentence the tool's
// result tells the model where it went: "Saved as <path>.", or, when the
// folder the model gave was not one the person named, that it is in the
// Copilot folder instead and how to save elsewhere.
type Delivered struct {
	filesvc.Node
	Where string
}

// Deliver writes data as a new file named name (its extension kept,
// a number added when taken) in folder, as the person. folder is used
// only when the person named it in this chat (namedHere); "" or a folder
// they did not name means DeliverFolder, made when missing. A named
// folder that is missing is made when the person named every missing
// folder on the way (newfolder.go); one that cannot take the file (a
// missing folder they did not name, one they may not add to) means
// DeliverFolder too, and the result says why.
func Deliver(ctx context.Context, fs *filesvc.Service, c *tool.Call, folder, name string, data []byte) (Delivered, error) {
	if fs == nil || c.Off(tool.AreaFiles) {
		return Delivered{}, ErrNotDelivered
	}
	u := c.Person.Files
	dir, passed, why := DeliverFolder, "", ""
	var makes []string
	if strings.TrimSpace(folder) != "" {
		if want := cleanPath(folder); want != DeliverFolder {
			named, err := namedHere(ctx, fs, c, want)
			if err != nil {
				return Delivered{}, err
			}
			if !named {
				passed, why = want, "the person did not name that folder in this chat"
			} else if makes, why, err = deliverable(ctx, fs, c, want); err != nil {
				return Delivered{}, err
			} else if why != "" {
				passed = want
			} else {
				dir = want
			}
		}
	}
	if dir == DeliverFolder {
		makes = []string{DeliverFolder}
	}
	if err := mkdirs(ctx, fs, u, makes); err != nil {
		return Delivered{}, err
	}
	d, err := fs.Stat(ctx, u, dir)
	if err != nil || !d.IsDir {
		return Delivered{}, tool.Refuse("there is no folder " + dir + " in your files")
	}
	if err := takesNew(ctx, fs, u, d); err != nil {
		return Delivered{}, err
	}
	free, err := fs.FreeName(ctx, u, dir, name)
	if err != nil {
		return Delivered{}, err
	}
	n, _, err := fs.Write(ctx, u, path.Join(dir, free), strings.NewReader(string(data)), int64(len(data)), filesvc.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return Delivered{}, err
	}
	where := "Saved as " + n.Path + "."
	if dir != DeliverFolder {
		where = madeLine(makes) + where
	}
	if passed != "" {
		where = "Saved in " + strings.TrimPrefix(n.Path, "/") + " (" + Link(n.Path) + "); name a folder to save elsewhere. " +
			"Not in " + passed + ": " + why + ". Tell them where it went, with its link."
	}
	return Delivered{Node: n, Where: where}, nil
}

// deliverable is, for a folder the person named, the folders to make for
// it (missing ones they named too), or why it cannot take the file ("":
// it can). A failure of the server is an error.
func deliverable(ctx context.Context, fs *filesvc.Service, c *tool.Call, dir string) ([]string, string, error) {
	u := c.Person.Files
	base, missing, err := missingFolders(ctx, fs, u, dir)
	if err == nil {
		err = takesNew(ctx, fs, u, base)
	}
	if msg, refused := tool.Refusal(err); refused {
		return nil, strings.TrimPrefix(msg, "Could not: "), nil
	}
	if err != nil {
		return nil, "", err
	}
	if !saidAll(c.Origin, missing) {
		return nil, "there is no such folder, and a new one is made only when the person names it", nil
	}
	return missing, "", nil
}

// namedHere says whether the person named dir in this chat (named has
// the rule), looking up the files they showed the Copilot as them.
func namedHere(ctx context.Context, fs *filesvc.Service, c *tool.Call, dir string) (bool, error) {
	return named(c.Origin, dir, func(ids []int64) ([]filesvc.Node, error) { return fs.ByIDs(ctx, c.Person.Files, ids) })
}

// named is the rule: dir is named when its name (the last part of its
// path; a whole path written out holds it too) is in one of the person's
// own messages of the chat (tool.Origin.Said: case and accents aside),
// it is the folder they have open in Files, or it is the folder of a
// file or folder they attached or had open beside the panel
// (tool.Origin.Shown; a folder shown is itself). Words the model wrote or
// a tool returned never count: a folder found by a search or listed by
// list_folder is not one the person chose. lookup reads the shown files'
// paths, and is called only when the words have not settled it, so a
// turn pays for it only when a folder was passed at all.
func named(o *tool.Origin, dir string, lookup func(ids []int64) ([]filesvc.Node, error)) (bool, error) {
	if o == nil {
		return false, nil
	}
	if (o.Here != "" && cleanPath(o.Here) == dir) || o.Said(path.Base(dir)) {
		return true, nil
	}
	if len(o.Shown) == 0 {
		return false, nil
	}
	nodes, err := lookup(o.Shown)
	if err != nil {
		return false, err
	}
	for _, n := range nodes {
		in := path.Dir(n.Path)
		if n.IsDir {
			in = n.Path
		}
		if in == dir {
			return true, nil
		}
	}
	return false, nil
}
