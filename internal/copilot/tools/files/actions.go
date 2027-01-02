package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
	"hearth/internal/shares"
	"hearth/internal/textdiff"
	"hearth/internal/users"
)

// The file actions, offered on demand (tool.OnDemand): edit a text
// file, make a folder (newfolder.go), rename, move, copy, tag (and favourite), share (with people,
// groups, by mail, or a link with its options) and delete to the trash.
// Each is a proposal showing exactly what will happen (the difference
// line by line, from and to, every name, who gets what rights) that the
// person confirms with one click; nothing changes before that. Every
// call goes through files.Service and shares.Service as the person, so
// the rights are the web app's: the proposal refuses what they may not
// do, and the service refuses it again when it runs.

// Sharing deps: who can be named in a share, through the users service
// the sharing panel uses.
type Sharing struct {
	Shares *shares.Service
	Users  *users.Service
}

// maxShownDiff bounds the difference shown on the card; the edit itself
// is never cut.
const maxShownDiff = 8000

// maxItems bounds one proposal's files (a batch is one proposal).
const maxItems = 200

// Actions is the file actions module.
func Actions(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "file_actions",
		Tools: []*tool.Tool{m.edit(), m.rename(), m.move(false), m.move(true), m.tag(), m.share(), m.remove(), m.createFolder()},
		OnDemand: &tool.OnDemand{Summary: "edit a text file; make folders; rename, move, copy, tag, share or delete files and folders",
			Hints: []string{"edit", "rename", "move", "copy", "tag", "favourite", "favorite", "share", "delete", "trash", "subfolder", "new folder"}}}
}

// node is an item of the person's that must exist, outside folders
// encrypted end to end.
func (m module) node(ctx context.Context, u filesvc.User, p string) (filesvc.Node, error) {
	if p == "/" {
		return filesvc.Node{}, tool.Refuse("the top folder itself cannot be changed")
	}
	n, err := m.Files.Stat(ctx, u, p)
	if errors.Is(err, filesvc.ErrNotFound) {
		return n, tool.Refuse("there is no " + p + " in your files")
	}
	if err != nil {
		return n, err
	}
	return n, m.readable(ctx, u, p)
}

// many are the paths a batch names, cleaned, each once, and written back.
func many(c *tool.Call) ([]string, error) {
	var out []string
	for _, p := range c.Args.Strs("paths") {
		if p = cleanPath(p); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, tool.Refuse("paths names nothing")
	}
	if len(out) > maxItems {
		return nil, tool.Refuse(fmt.Sprintf("at most %d items at once", maxItems))
	}
	c.Args["paths"] = anyList(out)
	return out, nil
}

func anyList(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// listed is items for the card, one a line, folders marked.
func listed(ns []filesvc.Node) string {
	var lines []string
	for _, n := range ns {
		if n.IsDir {
			lines = append(lines, n.Path+" (folder, with everything in it)")
		} else {
			lines = append(lines, n.Path)
		}
	}
	return strings.Join(lines, "\n")
}

func (m module) edit() *tool.Tool {
	return &tool.Tool{
		Name:  "edit_file",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Edit a file",
		Kind:  tool.Action,
		Description: "Change a text file of the person's (Markdown, text, HTML, CSV, code, SVG): either edits (each find occurs once and is replaced) " +
			"or the whole new content. The previous text stays as a version.",
		Params: `{"type":"object","properties":{"path":{"type":"string"},` + tool.EditsParam + `,"content":{"type":"string"}},"required":["path"]}`,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: write permission on the file; written only over the version shown (If-Match); end-to-end folders refused"},
		Cites:  []string{"file"},
		// A step's other reads may read this file.
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Editing " + path.Base(cleanPath(a.Str("path"))) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			n, old, now, err := m.edited(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			diff := textdiff.Unified(old, now, 2)
			removed, added := textdiff.Counts(old, now)
			if r := []rune(diff); len(r) > maxShownDiff {
				diff = string(r[:maxShownDiff]) + "\n[... the rest of the changes are made as well]"
			}
			return tool.Proposal{Summary: "Edit " + n.Name, Fields: []tool.ActionField{
				{Label: "File", Value: n.Path},
				{Label: "Lines", Value: fmt.Sprintf("%d removed, %d added; the old text stays as a version", removed, added)},
				{Label: "Changes", Value: diff}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			n, _, now, err := m.edited(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			saved, _, err := m.Files.Write(ctx, c.Person.Files, n.Path, strings.NewReader(now), int64(len(now)), filesvc.WriteOptions{IfMatch: n.ETag})
			if errors.Is(err, filesvc.ErrPrecondition) {
				return tool.Result{}, tool.Refuse(n.Name + " changed while waiting; read it again and propose the edit anew")
			}
			if err != nil {
				return tool.Result{}, err
			}
			line, err := m.cite(ctx, c, saved)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: edited " + line, Note: "edited " + saved.Name, Link: Link(saved.Path)}, nil
		},
	}
}

// edited is a file to edit, its text now and the text after the edit.
// The first proposal records the version it was made from ("etag"):
// when the file has changed since (someone saved it meanwhile), the
// confirmed edit is refused rather than written over their change, and
// the person never confirms one difference to get another.
func (m module) edited(ctx context.Context, c *tool.Call) (filesvc.Node, string, string, error) {
	p := cleanPath(c.Args.Str("path"))
	n, err := m.node(ctx, c.Person.Files, p)
	if err != nil {
		return n, "", "", err
	}
	if n.IsDir {
		return n, "", "", tool.Refuse(n.Name + " is a folder")
	}
	if err := textKind(n.Name); err != nil {
		return n, "", "", err
	}
	if !n.Perm.Has(filesvc.PermUpdate) {
		return n, "", "", tool.Refuse("you may not change " + n.Name)
	}
	if n.Size > maxText {
		return n, "", "", tool.Refuse(n.Name + " is too large to edit here (" + size(n.Size) + ")")
	}
	if seen := c.Args.Str("etag"); seen != "" && seen != n.ETag {
		return n, "", "", tool.Refuse(n.Name + " changed after this edit was proposed; read it again and propose the edit anew")
	}
	rc, n, err := m.Files.Read(ctx, c.Person.Files, p, 0, -1)
	if err != nil {
		return n, "", "", err
	}
	data, err := io.ReadAll(io.LimitReader(rc, maxText+1))
	rc.Close()
	if err != nil {
		return n, "", "", err
	}
	old := string(data)
	if !utf8.ValidString(old) || strings.ContainsRune(old, 0) {
		return n, "", "", tool.Refuse(n.Name + " is not a text file (its bytes are not UTF-8 text); it is edited in its own editor")
	}
	now, err := tool.EditText(old, c.Args, "content", "the file")
	if err != nil {
		return n, "", "", err
	}
	// The new text passes the same check a new file does (an SVG is
	// cleaned by svgsafe), so an edit cannot write what create_file
	// would refuse.
	if now, _, err = asText(n.Name, now); err != nil {
		return n, "", "", err
	}
	if now == old {
		return n, "", "", tool.Refuse("the edit changes nothing")
	}
	c.Args["path"], c.Args["etag"] = n.Path, n.ETag
	return n, old, now, nil
}

func (m module) rename() *tool.Tool {
	return &tool.Tool{
		Name:        "rename_file",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Rename",
		Kind:        tool.Action,
		Description: "Rename a file or folder of the person's in place.",
		Params:      `{"type":"object","properties":{"path":{"type":"string"},"name":{"type":"string","description":"The new name, without a folder"}},"required":["path","name"]}`,
		Access:      tool.Access{Area: "files", Check: "files.Service as the person: delete on the item and create in its folder (Move); never over another item; end-to-end folders refused"},
		Cites:       []string{"file", "folder"},
		Timeout:     time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Renaming " + path.Base(cleanPath(a.Str("path"))) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			n, to, err := m.renamed(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Rename " + n.Name + " to " + path.Base(to), Fields: []tool.ActionField{
				{Label: "Folder", Value: path.Dir(n.Path)}, {Label: "From", Value: n.Name}, {Label: "To", Value: path.Base(to)}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			n, to, err := m.renamed(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			moved, _, err := m.Files.Move(ctx, c.Person.Files, n.Path, to, false, nil)
			if err != nil {
				return tool.Result{}, err
			}
			line, err := m.cite(ctx, c, moved)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: renamed to " + line, Note: "renamed", Link: Link(moved.Path)}, nil
		},
	}
}

// renamed is an item to rename and the path it gets.
func (m module) renamed(ctx context.Context, c *tool.Call) (filesvc.Node, string, error) {
	n, err := m.node(ctx, c.Person.Files, cleanPath(c.Args.Str("path")))
	if err != nil {
		return n, "", err
	}
	name := c.Args.Str("name")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return n, "", tool.Refuse("the new name must be a name without / or \\")
	}
	if name == n.Name {
		return n, "", tool.Refuse("that is its name already")
	}
	if !n.Perm.Has(filesvc.PermDelete) {
		return n, "", tool.Refuse("you may not rename " + n.Name)
	}
	to := path.Join(path.Dir(n.Path), name)
	if _, err := m.Files.Stat(ctx, c.Person.Files, to); err == nil && !strings.EqualFold(to, n.Path) {
		return n, "", tool.Refuse(name + " exists already in " + path.Dir(n.Path))
	}
	c.Args["path"] = n.Path
	return n, to, nil
}

func (m module) move(copying bool) *tool.Tool {
	name, title, verb, check := "move_files", "Move", "Move", "delete on each item and create in the folder"
	into := ""
	if copying {
		name, title, verb, check = "copy_files", "Copy", "Copy", "read on each item and create in the folder"
		into = " The copies go in the person's Copilot folder unless they named the folder."
	}
	return &tool.Tool{
		Name:        name,
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       title,
		Kind:        tool.Action,
		Description: verb + " files and folders of the person's into a folder (to). Never over an item of the same name. A missing folder the person named is made first." + into,
		Params:      `{"type":"object","properties":{"paths":{"type":"array","items":{"type":"string"}},"to":{"type":"string","description":"The folder"}},"required":["paths","to"]}`,
		Access:      tool.Access{Area: "files", Check: "files.Service as the person: " + check + "; never over another item; end-to-end folders refused"},
		Cites:       []string{"file", "folder"},
		Timeout:     2 * time.Minute, MaxResult: 4000,
		Label: func(a tool.Args) string { return strings.TrimSuffix(verb, "e") + "ing to " + cleanPath(a.Str("to")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			items, dest, err := m.moving(ctx, c, copying)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: verb + " " + tool.Count(len(items), "item") + " to " + dest.Path, Fields: WithNewFolder(c, []tool.ActionField{
				{Label: "To the folder", Value: dest.Path}, {Label: tool.Count(len(items), "item"), Value: listed(items)}})}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			items, dest, err := m.moving(ctx, c, copying)
			if err != nil {
				return tool.Result{}, err
			}
			newDirs, err := MakeFolders(ctx, m.Files, c)
			if err != nil {
				return tool.Result{}, err
			}
			var lines []string
			for i, n := range items {
				to := path.Join(dest.Path, n.Name)
				var made filesvc.Node
				if copying {
					made, _, err = m.Files.Copy(ctx, c.Person.Files, n.Path, to, false, nil)
				} else {
					made, _, err = m.Files.Move(ctx, c.Person.Files, n.Path, to, false, nil)
				}
				if err != nil {
					// What was done stays done; the model hears which.
					msg, ok := tool.Refusal(err)
					if !ok {
						return tool.Result{}, err
					}
					return tool.Result{Text: newDirs + fmt.Sprintf("Done for %d of %d; then %s: %s", i, len(items), n.Path, msg), Note: fmt.Sprintf("%d of %d", i, len(items)), Link: Link(dest.Path)}, nil
				}
				line, err := m.cite(ctx, c, made)
				if err != nil {
					return tool.Result{}, err
				}
				lines = append(lines, line)
			}
			return tool.Result{Text: newDirs + Told(c, "Done:\n"+strings.Join(lines, "\n"), dest.Path), Note: tool.Count(len(items), "item"), Link: Link(dest.Path)}, nil
		},
	}
}

// moving are the items of a move or copy and the folder they go to.
func (m module) moving(ctx context.Context, c *tool.Call, copying bool) ([]filesvc.Node, filesvc.Node, error) {
	paths, err := many(c)
	if err != nil {
		return nil, filesvc.Node{}, err
	}
	to := cleanPath(c.Args.Str("to"))
	if copying {
		// A copy is a new file where the model says, so the rule
		// decides the folder (deliver.go): the one given when the
		// person named it, else the Copilot folder. A move makes
		// nothing new and goes where the card says.
		if to, err = Settle(ctx, m.Files, c, to); err != nil {
			return nil, filesvc.Node{}, err
		}
	}
	// A missing folder the person named is made on the yes (newfolder.go).
	dest, err := Into(ctx, m.Files, c, to)
	if err != nil {
		return nil, dest, err
	}
	c.Args["to"] = dest.Path
	var items []filesvc.Node
	for _, p := range paths {
		n, err := m.node(ctx, c.Person.Files, p)
		if err != nil {
			return nil, dest, err
		}
		if !copying && !n.Perm.Has(filesvc.PermDelete) {
			return nil, dest, tool.Refuse("you may not move " + n.Path)
		}
		if n.IsDir && (dest.Path == n.Path || strings.HasPrefix(dest.Path+"/", n.Path+"/")) {
			return nil, dest, tool.Refuse(n.Path + " cannot go into itself")
		}
		if !copying && path.Dir(n.Path) == dest.Path {
			return nil, dest, tool.Refuse(n.Path + " is in " + dest.Path + " already")
		}
		if _, err := m.Files.Stat(ctx, c.Person.Files, path.Join(dest.Path, n.Name)); err == nil {
			return nil, dest, tool.Refuse(dest.Path + " has a " + n.Name + " already")
		}
		items = append(items, n)
	}
	return items, dest, nil
}

func (m module) tag() *tool.Tool {
	return &tool.Tool{
		Name:        "tag_files",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Tag",
		Kind:        tool.Action,
		Description: "Add or remove tags on files and folders of the person's, or mark them as favourites (favourite true) or not (false).",
		Params: `{"type":"object","properties":{"paths":{"type":"array","items":{"type":"string"}},"add":{"type":"array","items":{"type":"string"}},` +
			`"remove":{"type":"array","items":{"type":"string"}},"favourite":{"type":"boolean"}},"required":["paths"]}`,
		Access:  tool.Access{Area: "files", Check: "files.Service as the person: tags and favourites on items they can see"},
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Tagging " + tool.Count(len(a.Strs("paths")), "item") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			items, err := m.tagging(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields := []tool.ActionField{{Label: tool.Count(len(items), "item"), Value: listed(items)}}
			if add := c.Args.Strs("add"); len(add) > 0 {
				fields = append(fields, tool.ActionField{Label: "Add tags", Value: strings.Join(add, ", ")})
			}
			if rm := c.Args.Strs("remove"); len(rm) > 0 {
				fields = append(fields, tool.ActionField{Label: "Remove tags", Value: strings.Join(rm, ", ")})
			}
			if fav, ok := c.Args["favourite"]; ok {
				fields = append(fields, tool.ActionField{Label: "Favourite", Value: map[bool]string{true: "yes", false: "no"}[fav == true]})
			}
			return tool.Proposal{Summary: "Tag " + tool.Count(len(items), "item"), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			items, err := m.tagging(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			for _, n := range items {
				for _, t := range c.Args.Strs("add") {
					if _, err := m.Files.SetTag(ctx, c.Person.Files, n.Path, t, true); err != nil {
						return tool.Result{}, err
					}
				}
				for _, t := range c.Args.Strs("remove") {
					if _, err := m.Files.SetTag(ctx, c.Person.Files, n.Path, t, false); err != nil {
						return tool.Result{}, err
					}
				}
				if fav, ok := c.Args["favourite"]; ok {
					if _, err := m.Files.SetFavourite(ctx, c.Person.Files, n.Path, fav == true); err != nil {
						return tool.Result{}, err
					}
				}
			}
			return tool.Result{Text: "Done: tagged " + tool.Count(len(items), "item") + ".", Note: tool.Count(len(items), "item")}, nil
		},
	}
}

// tagging are the items of a tagging, once its changes are checked.
func (m module) tagging(ctx context.Context, c *tool.Call) ([]filesvc.Node, error) {
	paths, err := many(c)
	if err != nil {
		return nil, err
	}
	fav, hasFav := c.Args["favourite"]
	if hasFav {
		if _, ok := fav.(bool); !ok {
			return nil, tool.Refuse("favourite is true or false")
		}
	}
	if len(c.Args.Strs("add"))+len(c.Args.Strs("remove")) == 0 && !hasFav {
		return nil, tool.Refuse("give tags to add or remove, or favourite")
	}
	for _, t := range append(c.Args.Strs("add"), c.Args.Strs("remove")...) {
		if len([]rune(t)) > 64 {
			return nil, tool.Refuse("a tag is at most 64 characters")
		}
	}
	var items []filesvc.Node
	for _, p := range paths {
		n, err := m.node(ctx, c.Person.Files, p)
		if err != nil {
			return nil, err
		}
		items = append(items, n)
	}
	return items, nil
}

// shareRights are the rights a share gives, as the model names them.
var shareRights = map[string]filesvc.Perm{
	"view": filesvc.PermRead,
	"edit": filesvc.PermRead | filesvc.PermUpdate | filesvc.PermCreate | filesvc.PermDelete,
}

func (m module) share() *tool.Tool {
	return &tool.Tool{
		Name:  "share_file",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Share",
		Kind:  tool.Action,
		Description: "Share a file or folder of the person's: with people or groups of this server (by name), by mail to addresses, " +
			"or as a public link (link true) with an expiry day, a password or downloads hidden. permission: view (default) or edit.",
		Params: `{"type":"object","properties":{"path":{"type":"string"},"people":{"type":"array","items":{"type":"string"}},` +
			`"groups":{"type":"array","items":{"type":"string"}},"emails":{"type":"array","items":{"type":"string"}},"link":{"type":"boolean"},` +
			`"permission":{"type":"string","enum":["view","edit"]},"expires":{"type":"string","description":"YYYY-MM-DD"},` +
			`"password":{"type":"string"},"hide_download":{"type":"boolean"},"note":{"type":"string"}},"required":["path"]}`,
		Access:  tool.Access{Area: "files", Check: "shares.Service as the person: share permission on the item, never more rights than they have; people and groups from the sharing panel's directory"},
		Needs:   func() bool { return m.Sharing.Shares != nil && m.Sharing.Users != nil },
		Timeout: time.Minute, MaxResult: 3000,
		Label: func(a tool.Args) string { return "Sharing " + path.Base(cleanPath(a.Str("path"))) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			n, reqs, who, err := m.sharing(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields := []tool.ActionField{{Label: "Item", Value: n.Path}}
			fields = append(fields, who...)
			r := reqs[0]
			rights := "view"
			if r.Permissions != nil && r.Permissions.Has(filesvc.PermUpdate) {
				rights = "view and edit"
			}
			fields = append(fields, tool.ActionField{Label: "They may", Value: rights})
			if r.Expires != nil {
				fields = append(fields, tool.ActionField{Label: "Expires", Value: r.Expires.In(c.Person.Location()).Format("Monday 2 January 2006")})
			}
			if r.Password != nil {
				fields = append(fields, tool.ActionField{Label: "Link password", Value: *r.Password})
			}
			if r.HideDownload != nil && *r.HideDownload {
				fields = append(fields, tool.ActionField{Label: "Downloads", Value: "hidden"})
			}
			if r.Note != nil {
				fields = append(fields, tool.ActionField{Label: "Note", Value: *r.Note})
			}
			return tool.Proposal{Summary: "Share " + n.Name, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			n, reqs, _, err := m.sharing(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			var lines []string
			link := ""
			for i, r := range reqs {
				sh, err := m.Sharing.Shares.Create(ctx, c.Person.Files, r)
				if err != nil {
					msg, ok := tool.Refusal(err)
					if !ok {
						return tool.Result{}, err
					}
					lines = append(lines, fmt.Sprintf("Not shared with share %d of %d: %s", i+1, len(reqs), msg))
					continue
				}
				switch r.Type {
				case shares.TypeLink:
					link = sh.URL
					lines = append(lines, "Link: "+sh.URL)
				default:
					lines = append(lines, "Shared with "+sh.WithName)
				}
			}
			res := tool.Result{Text: "Done: " + n.Path + "\n" + strings.Join(lines, "\n"), Note: tool.Count(len(reqs), "share"), Link: Link(n.Path)}
			if link != "" {
				res.Link = link
			}
			return res, nil
		},
	}
}

// sharing are a share's item, the shares to make (one per person, group
// or address, and the link) and the card's lines naming who gets them.
// Names are found as the sharing panel finds them; a name that matches
// several people is refused with their user names.
func (m module) sharing(ctx context.Context, c *tool.Call) (filesvc.Node, []shares.Request, []tool.ActionField, error) {
	n, err := m.node(ctx, c.Person.Files, cleanPath(c.Args.Str("path")))
	if err != nil {
		return n, nil, nil, err
	}
	if !n.Perm.Has(filesvc.PermShare) {
		return n, nil, nil, tool.Refuse("you may not share " + n.Name)
	}
	c.Args["path"] = n.Path
	perm := shareRights["view"]
	if p := c.Args.Str("permission"); p != "" {
		var ok bool
		if perm, ok = shareRights[p]; !ok {
			return n, nil, nil, tool.Refuse("permission is view or edit")
		}
	}
	if !n.IsDir {
		perm &^= filesvc.PermCreate | filesvc.PermDelete
	}
	if perm&^n.Perm != 0 {
		return n, nil, nil, tool.Refuse("you may only share " + n.Name + " to view: you cannot edit it yourself")
	}
	base := shares.Request{Path: n.Path, Permissions: &perm}
	if e := c.Args.Str("expires"); e != "" {
		day, ok := tool.ParseDay(e, c.Person.Location())
		if !ok {
			return n, nil, nil, tool.Refuse("expires is a day, YYYY-MM-DD")
		}
		end := tool.DayEnd(day).Add(59 * time.Second)
		if end.Before(time.Now()) {
			return n, nil, nil, tool.Refuse("expires is in the past")
		}
		base.Expires = &end
	}
	if note := c.Args.Str("note"); note != "" {
		base.Note = &note
	}
	var reqs []shares.Request
	var who []tool.ActionField
	add := func(r shares.Request, label, value string) {
		reqs = append(reqs, r)
		who = append(who, tool.ActionField{Label: label, Value: value})
	}
	for _, name := range c.Args.Strs("people") {
		p, err := m.person(ctx, c, name)
		if err != nil {
			return n, nil, nil, err
		}
		r := base
		r.Type, r.WithID = shares.TypeUser, p.ID
		shown := p.DisplayName
		if shown == "" {
			shown = p.Username
		}
		add(r, "With", shown+" ("+p.Username+")")
	}
	if names := c.Args.Strs("groups"); len(names) > 0 {
		groups, err := m.Sharing.Users.ListGroups(ctx)
		if err != nil {
			return n, nil, nil, err
		}
		for _, name := range names {
			i := slices.IndexFunc(groups, func(g users.GroupInfo) bool { return strings.EqualFold(g.Name, name) })
			if i < 0 {
				return n, nil, nil, tool.Refuse("no group called " + strconv.Quote(name))
			}
			r := base
			r.Type, r.WithID = shares.TypeGroup, groups[i].ID
			add(r, "With the group", fmt.Sprintf("%s (%d people)", groups[i].Name, groups[i].Members))
		}
	}
	for _, e := range c.Args.Strs("emails") {
		r := base
		r.Type, r.WithText = shares.TypeEmail, e
		add(r, "By mail to", e)
	}
	if c.Args.Bool("link") {
		r := base
		r.Type = shares.TypeLink
		if pw := c.Args.Raw("password"); pw != "" {
			r.Password = &pw
		}
		if c.Args.Bool("hide_download") {
			r.HideDownload = new(true)
		}
		add(r, "Public link", "anyone with the link")
	} else if c.Args.Raw("password") != "" || c.Args.Bool("hide_download") {
		return n, nil, nil, tool.Refuse("a password and hidden downloads are for a link (link true)")
	}
	if len(reqs) == 0 {
		return n, nil, nil, tool.Refuse("name people, groups, emails or link true")
	}
	if len(reqs) > 50 {
		return n, nil, nil, tool.Refuse("at most 50 shares at once")
	}
	return n, reqs, who, nil
}

// person is the one person of this server a name means: their user
// name exactly, else the single person the directory finds by it.
func (m module) person(ctx context.Context, c *tool.Call, name string) (users.Person, error) {
	found, err := m.Sharing.Users.SearchPeople(ctx, name, 10)
	if err != nil {
		return users.Person{}, err
	}
	found = slices.DeleteFunc(found, func(p users.Person) bool { return p.ID == c.Person.ID })
	for _, p := range found {
		if strings.EqualFold(p.Username, name) {
			return p, nil
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return users.Person{}, tool.Refuse("nobody called " + strconv.Quote(name) + " on this server")
	}
	var opts []string
	for _, p := range found {
		opts = append(opts, p.DisplayName+" ("+p.Username+")")
	}
	return users.Person{}, tool.Refuse(strconv.Quote(name) + " could be " + strings.Join(opts, ", ") + "; name them by user name")
}

func (m module) remove() *tool.Tool {
	return &tool.Tool{
		Name:        "delete_files",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Delete",
		Kind:        tool.Action,
		Description: "Move files and folders of the person's to the trash (they can restore them from there).",
		Params:      `{"type":"object","properties":{"paths":{"type":"array","items":{"type":"string"}}},"required":["paths"]}`,
		Access:      tool.Access{Area: "files", Check: "files.Service as the person: delete permission on each item; to the trash, never for good; end-to-end folders refused"},
		Timeout:     2 * time.Minute, MaxResult: 3000,
		Label: func(a tool.Args) string { return "Deleting " + tool.Count(len(a.Strs("paths")), "item") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			items, err := m.deleting(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Move " + tool.Count(len(items), "item") + " to the trash", Fields: []tool.ActionField{
				{Label: tool.Count(len(items), "item"), Value: listed(items)}, {Label: "Where", Value: "the trash, from where they can be restored"}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			items, err := m.deleting(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			for i, n := range items {
				if err := m.Files.Delete(ctx, c.Person.Files, n.Path, nil); err != nil {
					msg, ok := tool.Refusal(err)
					if !ok {
						return tool.Result{}, err
					}
					return tool.Result{Text: fmt.Sprintf("Done for %d of %d; then %s: %s", i, len(items), n.Path, msg), Note: fmt.Sprintf("%d of %d", i, len(items))}, nil
				}
			}
			return tool.Result{Text: "Done: moved " + tool.Count(len(items), "item") + " to the trash.", Note: tool.Count(len(items), "item"), Link: "/files/trash"}, nil
		},
	}
}

// deleting are the items of a deletion, each one the person may delete.
func (m module) deleting(ctx context.Context, c *tool.Call) ([]filesvc.Node, error) {
	paths, err := many(c)
	if err != nil {
		return nil, err
	}
	var items []filesvc.Node
	for _, p := range paths {
		n, err := m.node(ctx, c.Person.Files, p)
		if err != nil {
			return nil, err
		}
		if !n.Perm.Has(filesvc.PermDelete) {
			return nil, tool.Refuse("you may not delete " + n.Path)
		}
		items = append(items, n)
	}
	return items, nil
}
