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

// DeliverFolder is where deliverables go when no folder is named.
const DeliverFolder = "/Copilot"

// ErrNotDelivered says the person keeps the Copilot out of their files:
// the result stays in the chat. Callers say so; it is not a failure.
var ErrNotDelivered = errors.New("the person keeps the Copilot out of their files")

// Deliver writes data as a new file named name (its extension kept,
// a number added when taken) in folder ("" for DeliverFolder, made when
// missing; a named folder must exist and take new files), as the person.
func Deliver(ctx context.Context, fs *filesvc.Service, c *tool.Call, folder, name string, data []byte) (filesvc.Node, error) {
	if fs == nil || c.Settings[tool.PersonOff("files")] != "" {
		return filesvc.Node{}, ErrNotDelivered
	}
	u := c.Person.Files
	dir := DeliverFolder
	if strings.TrimSpace(folder) != "" {
		dir = cleanPath(folder)
	} else if _, err := fs.Mkdir(ctx, u, dir); err != nil && !errors.Is(err, filesvc.ErrExists) {
		return filesvc.Node{}, err
	}
	d, err := fs.Stat(ctx, u, dir)
	if err != nil || !d.IsDir {
		return filesvc.Node{}, tool.Refuse("there is no folder " + dir + " in your files")
	}
	if !d.Perm.Has(filesvc.PermCreate) {
		return filesvc.Node{}, tool.Refuse("you may not add files to " + dir)
	}
	if err := (module{Deps{Files: fs}}).readable(ctx, u, dir); err != nil {
		return filesvc.Node{}, err
	}
	free, err := fs.FreeName(ctx, u, dir, name)
	if err != nil {
		return filesvc.Node{}, err
	}
	n, _, err := fs.Write(ctx, u, path.Join(dir, free), strings.NewReader(string(data)), int64(len(data)), filesvc.WriteOptions{IfNoneMatch: "*"})
	return n, err
}
