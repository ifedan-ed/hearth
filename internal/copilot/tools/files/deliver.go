package files

import (
	"context"
	"errors"
	"path"
	"strings"

	"hearth/internal/copilot/tool"
	"hearth/internal/fault"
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
//
// Every tool that makes a new file where the model says goes through this
// one rule (2026-12-10: create_file took the model's path as given and
// proposed flash cards at the top of his files). Those that save at once
// call Deliver. Those that show a card first (create_file, write_svg,
// save_answer, write_document, save_figure, save_image, copy_files) call
// Settle in their proposal, so the card shows the place the rule gives.
// A change to an existing file is not a choice of folder and does not
// come here.
//
// The Copilot folder itself (Maintainer, 2026-12-10: "default is Copilot;
// the folder is auto created and undeletable; I can tell it where to
// store files"): everyone has it without asking. It is made when a
// person opens the Copilot (internal/copilot, OpenFolder) and again,
// when missing, whenever the rule lands a file in it (Ensure), and the
// files layer keeps it where it is through every door (Keeper, a
// files.Keeper): it cannot be deleted, renamed or moved; what is in it
// can.

// DeliverFolder is where deliverables go when no folder is named.
const DeliverFolder = "/Copilot"

// argNotIn is the argument Settle keeps the folder the model gave and the
// person did not name under, from the proposal to the confirmed run, so
// the result can say the file is not there (Moved).
const argNotIn = "not_in"

// ErrNotDelivered says the person keeps the Copilot out of their files:
// the result stays in the chat. Callers say so; it is not a failure.
var ErrNotDelivered = errors.New("the Copilot is kept out of their files")

// NotSaved is what the model is told when Files refused a result the chat
// holds (the person's quota is full): the result is shown all the same.
// ok is false for the server's own failure.
func NotSaved(err error) (text string, ok bool) {
	f, ok := fault.As(err)
	if !ok {
		return "", false
	}
	return "It is in this chat only: it could not be saved to their files (" + f.Message + "). Tell them so.", true
}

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
// folder that is missing is made when the person named it (deliverable).
func Deliver(ctx context.Context, fs *filesvc.Service, c *tool.Call, folder, name string, data []byte) (Delivered, error) {
	if fs == nil || c.Off(tool.AreaFiles) {
		return Delivered{}, ErrNotDelivered
	}
	u := c.Person.Files
	dir, passed, err := place(ctx, fs, c, folder)
	if err != nil {
		return Delivered{}, err
	}
	// A named folder that is missing is made when the person named every
	// missing folder on the way (newfolder.go); one that cannot take the
	// file goes to the Copilot folder, and the result says why.
	var makes []string
	why := ""
	if dir != DeliverFolder {
		if makes, why, err = deliverable(ctx, fs, c, dir); err != nil {
			return Delivered{}, err
		}
		if why != "" {
			if err := Ensure(ctx, fs, u); err != nil {
				return Delivered{}, err
			}
			dir, passed, makes = DeliverFolder, dir, nil
		}
	}
	if err := mkdirs(ctx, fs, u, makes); err != nil {
		return Delivered{}, err
	}
	if _, err := NewIn(ctx, fs, u, dir); err != nil {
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
	where := madeLine(makes) + "Saved as " + n.Path + "."
	switch {
	case why != "":
		where = "Saved in " + strings.TrimPrefix(n.Path, "/") + " (" + Link(n.Path) + "); name a folder to save elsewhere. " +
			"Not in " + passed + ": " + why + ". Tell them where it went, with its link."
	case passed != "":
		where = moved(n.Path, passed)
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

// place is the rule itself: the folder a new file goes in, and passed,
// the folder the model gave when the person did not name it ("" when it
// gave none, or the one used). The Copilot folder is made when the file
// goes there and it is missing; nothing else is written.
func place(ctx context.Context, fs *filesvc.Service, c *tool.Call, folder string) (dir, passed string, err error) {
	dir = DeliverFolder
	if want := cleanPath(folder); strings.TrimSpace(folder) != "" && want != DeliverFolder {
		ok, err := namedHere(ctx, fs, c, want)
		if err != nil {
			return "", "", err
		}
		if ok {
			return want, "", nil
		}
		passed = want
	}
	return dir, passed, Ensure(ctx, fs, c.Person.Files)
}

// Settle is the rule for a tool that shows a card before it writes: the
// folder its new file goes in, given the folder the model passed ("" for
// none). In the proposal that is the folder itself when the person named
// it in this chat, else DeliverFolder; the tool writes the answer back
// into its arguments, so the card shows it and the confirmed run uses it.
// On the confirmed run (tool.Call.Confirmed) the folder in the arguments
// is the one the card showed and the person said yes to, and is used as
// it stands: that second proposal has no chat behind it to judge "named"
// by.
func Settle(ctx context.Context, fs *filesvc.Service, c *tool.Call, folder string) (string, error) {
	if c.Confirmed {
		return cleanPath(folder), nil
	}
	dir, passed, err := place(ctx, fs, c, folder)
	if err != nil {
		return "", err
	}
	// Never the model's own word for it: only what the rule found.
	delete(c.Args, argNotIn)
	if passed != "" {
		c.Args[argNotIn] = passed
	}
	return dir, nil
}

// NewIn checks that dir takes a new file from the person: it is a folder
// of theirs, they may add to it, and it is not encrypted end to end.
func NewIn(ctx context.Context, fs *filesvc.Service, u filesvc.User, dir string) (filesvc.Node, error) {
	d, err := fs.Stat(ctx, u, dir)
	if err != nil || !d.IsDir {
		return d, tool.Refuse("there is no folder " + dir + " in your files")
	}
	if !d.Perm.Has(filesvc.PermCreate) {
		return d, tool.Refuse("you may not add files to " + dir)
	}
	return d, (module{Deps{Files: fs}}).readable(ctx, u, dir)
}

// Ensure makes the person's Copilot folder when it is missing: one
// statement that finds it there every other time.
func Ensure(ctx context.Context, fs *filesvc.Service, u filesvc.User) error {
	if _, err := fs.Mkdir(ctx, u, DeliverFolder); err != nil && !errors.Is(err, filesvc.ErrExists) {
		return err
	}
	return nil
}

// keptWhy is the files layer's refusal for the Copilot folder.
const keptWhy = "This is the Copilot's folder: it cannot be deleted, moved or renamed"

// Keeper is the files layer's Keeper (files.AddKeeper) for the Copilot
// folder: the folder of that name at the top of a person's own files
// stays where it is, whichever door asks (Files, WebDAV, the sync API).
// What is inside it is free, and so is a file that happens to bear the
// name: only a folder is kept. inner is a path in their files, without
// the leading slash; every other path pays a string test, this one a
// look at what is there.
func Keeper(fs *filesvc.Service) filesvc.Keeper {
	return func(ctx context.Context, u filesvc.User, inner string) (string, error) {
		if "/"+inner != DeliverFolder {
			return "", nil
		}
		n, err := fs.Stat(ctx, u, DeliverFolder)
		if errors.Is(err, filesvc.ErrNotFound) || err == nil && !n.IsDir {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return keptWhy, nil
	}
}

// Moved is what a card's tool adds to its result when Settle put the
// file in the Copilot folder instead of the folder the model gave: where
// it is, with its link, and that the person names a folder to save
// elsewhere. "" when the folder asked for was used.
func Moved(c *tool.Call, saved string) string {
	passed := c.Args.Str(argNotIn)
	if passed == "" {
		return ""
	}
	return moved(saved, passed)
}

// Told is a card's tool's result text: done, then Moved's sentence when
// the file was put in the Copilot folder instead of where the model said.
func Told(c *tool.Call, done, saved string) string {
	if m := Moved(c, saved); m != "" {
		return done + " " + m
	}
	return done
}

// moved is the sentence for a file saved in the Copilot folder (saved,
// its path) and not in passed.
func moved(saved, passed string) string {
	if passed == "/" {
		passed = "the top of their files"
	}
	return "Saved in " + strings.TrimPrefix(saved, "/") + " (" + Link(saved) + "); name a folder to save elsewhere. " +
		"Not in " + passed + ": the person did not name that folder in this chat. Tell them where it went, with its link."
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
