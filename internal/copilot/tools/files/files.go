// Package files is the Copilot's Files modules: search by name, list a
// folder, read a file's text, write a new file, read a folder to
// summarise it (Module, always offered); and, offered on demand
// (Actions, actions.go), edit, rename, move, copy, tag, share and delete,
// each only after the person confirmed the proposal.
//
// Every call goes through files.Service as the person (tool.Person's
// Files identity), so their permissions apply exactly as in the web app:
// the module holds no rights of its own. Folders encrypted end to end
// are refused by name and left out of every result: their contents are
// ciphertext the server cannot and must not read.
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/books"
	"hearth/internal/extract"
	"hearth/internal/fault"
	filesvc "hearth/internal/files"
	"hearth/internal/htmlpage"
)

// Deps is what the modules work with. Sharing may be empty (share_file
// is then not offered).
type Deps struct {
	Files   *filesvc.Service
	Extract *extract.Extractor
	Sharing Sharing
	// PDF says how many pages a PDF has; may be nil.
	PDF books.PDF
	Log *slog.Logger
}

const (
	// partSize is how much of a file's text one read_file call returns;
	// the model asks for the next part when it needs more.
	partSize = 12000
	// folderFiles is how many files a folder's summary reads, and
	// folderEach how much of each.
	folderFiles = 20
	folderEach  = 2500
)

// access is the check every tool here relies on.
var access = tool.Access{Area: "files", Check: "files.Service as the person: their own files, shares and spaces' libraries with their rights; end-to-end encrypted folders refused"}

var errEncrypted = fault.New(403, "encrypted", "This is in a folder encrypted end to end; only its members' devices can read it, not Hearth or the Copilot")

// module holds the services for the tools' functions.
type module struct{ Deps }

// Module is the Files tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "files", Tools: []*tool.Tool{m.search(), m.list(), m.read(), m.create(), m.summarise()}}
}

// Link is where a file or folder opens in the web app.
func Link(p string) string { return filesvc.WebLink(p) }

// readable refuses paths in end-to-end folders.
func (m module) readable(ctx context.Context, u filesvc.User, p string) error {
	c, err := m.Files.CryptOf(ctx, u, p)
	if err != nil {
		return err
	}
	if c != nil && c.Mode == filesvc.CryptE2EE {
		return errEncrypted
	}
	return nil
}

// cleanPath is a path in the person's tree from a model's argument.
func cleanPath(p string) string {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// cite numbers a file or folder and writes its line for the model.
func (m module) cite(ctx context.Context, c *tool.Call, n filesvc.Node) (string, error) {
	_, line, err := m.number(ctx, c, n)
	return line, err
}

// number is cite with the number given.
func (m module) number(ctx context.Context, c *tool.Call, n filesvc.Node) (int, string, error) {
	kind := "file"
	if n.IsDir {
		kind = "folder"
	}
	when := n.MTime.In(c.Person.Location()).Format("2006-01-02 15:04")
	// Where it is (nothing for the top folder) and its size.
	var parts []string
	if dir := path.Dir(n.Path); dir != "/" {
		parts = append(parts, filesvc.ShownPath(dir))
	}
	if !n.IsDir {
		parts = append(parts, size(n.Size))
	}
	detail := strings.Join(parts, " · ")
	num, err := c.Sources.Number(ctx, kind, strconv.FormatInt(n.ID, 10), n.Name, Link(n.Path), detail)
	if err != nil {
		return 0, "", err
	}
	line := fmt.Sprintf("[%d] %s (%s, %s, changed %s", num, n.Name, kind, n.Path, when)
	if n.NotInMyFiles {
		line += ", shared with them, not in their files"
	}
	if !n.IsDir {
		line += ", " + size(n.Size)
		if m.Extract.Supported(n.Name, n.Mime) {
			line += ", text readable"
		}
	}
	if n.Owner != "" {
		line += ", owned by " + n.Owner
	}
	return num, line + ")", nil
}

func (m module) search() *tool.Tool {
	return &tool.Tool{
		Name:        "search_files",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Search files",
		Description: "Find the person's files and folders (their own, shared with them, in spaces) whose name contains the words. Returns numbered sources. Only for a question about their own files.",
		Params:      `{"type":"object","properties":{"query":{"type":"string","description":"Words in the name"}},"required":["query"]}`,
		Access:      access, Cites: []string{"file", "folder"}, Parallel: true,
		Timeout: 20 * time.Second, MaxResult: 8000,
		Label: func(a tool.Args) string { return "Searching files for " + a.Str("query") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			q := c.Args.Str("query")
			if q == "" {
				return tool.Result{}, tool.Refuse("query is empty")
			}
			found, err := m.Files.Search(ctx, c.Person.Files, q, 25)
			if err != nil {
				return tool.Result{}, err
			}
			var lines []string
			for _, n := range found {
				if m.readable(ctx, c.Person.Files, n.Path) != nil {
					continue
				}
				l, err := m.cite(ctx, c, n)
				if err != nil {
					return tool.Result{}, err
				}
				lines = append(lines, l)
				if len(lines) == 10 {
					break
				}
			}
			if len(lines) == 0 {
				return tool.Result{Text: "No files or folders have names with " + strconv.Quote(q) + ".", Note: "nothing found"}, nil
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(lines), "found")}, nil
		},
	}
}

func (m module) list() *tool.Tool {
	return &tool.Tool{
		Name:        "list_folder",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "List a folder",
		Description: "List a folder of the person's files (\"/\" is the top). Returns numbered sources. Only for a question about their files or that folder.",
		Params:      `{"type":"object","properties":{"path":{"type":"string","description":"The folder, e.g. /Projects"}},"required":["path"]}`,
		Access:      access, Cites: []string{"file", "folder"}, Parallel: true,
		Timeout: 20 * time.Second, MaxResult: 32000,
		Label: func(a tool.Args) string { return "Opening " + cleanPath(a.Str("path")) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p := cleanPath(c.Args.Str("path"))
			if err := m.readable(ctx, c.Person.Files, p); err != nil {
				return tool.Result{}, err
			}
			_, list, err := m.Files.List(ctx, c.Person.Files, p)
			if err != nil {
				return tool.Result{}, err
			}
			var lines []string
			for _, n := range list {
				if n.Crypt != nil && n.Crypt.Mode == filesvc.CryptE2EE {
					lines = append(lines, "- "+n.Name+" (folder encrypted end to end: cannot be read)")
					continue
				}
				l, err := m.cite(ctx, c, n)
				if err != nil {
					return tool.Result{}, err
				}
				lines = append(lines, l)
				if len(lines) == 100 {
					lines = append(lines, fmt.Sprintf("... and %d more", len(list)-100))
					break
				}
			}
			if len(lines) == 0 {
				return tool.Result{Text: p + " is empty.", Note: "empty"}, nil
			}
			return tool.Result{Text: p + ":\n" + strings.Join(lines, "\n"), Note: tool.Count(len(list), "item")}, nil
		},
	}
}

func (m module) read() *tool.Tool {
	return &tool.Tool{
		Name:  "read_file",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Read a file",
		Description: "Read the text of one of the person's files: documents (Word, OpenDocument), spreadsheets, presentations, PDF, text and Markdown. " +
			"Long files come in parts; ask for the next part when needed. source: true reads markup as written (to edit HTML).",
		Params: `{"type":"object","properties":{"path":{"type":"string"},"part":{"type":"integer","minimum":1,"description":"Which part, from 1"},"source":{"type":"boolean"}},"required":["path"]}`,
		Access: access, Cites: []string{"file"}, Parallel: true,
		// Extracting a large PDF or spreadsheet takes a while.
		Timeout: time.Minute, MaxResult: partSize + 1000,
		Label: func(a tool.Args) string { return "Reading " + path.Base(cleanPath(a.Str("path"))) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p := cleanPath(c.Args.Str("path"))
			part := max(int(c.Args.Num("part")), 1)
			read := m.text
			if c.Args.Bool("source") {
				read = m.source
			}
			n, text, err := read(ctx, c.Person, p)
			if err != nil {
				return tool.Result{}, err
			}
			line, err := m.cite(ctx, c, n)
			if err != nil {
				return tool.Result{}, err
			}
			// What is said of a long PDF heads every part.
			about := ""
			if strings.HasPrefix(text, longPDF) {
				about, text, _ = strings.Cut(text, "\n\n")
				about = "\n" + about
			}
			r := []rune(text)
			parts := max((len(r)+partSize-1)/partSize, 1)
			if part > parts {
				return tool.Result{}, tool.Refuse(fmt.Sprintf("the file has %d parts", parts))
			}
			chunk := string(r[(part-1)*partSize : min(part*partSize, len(r))])
			head := line
			if parts > 1 {
				head += fmt.Sprintf(" — part %d of %d", part, parts)
			}
			head += about
			if strings.TrimSpace(chunk) == "" {
				chunk = noText(n.Name)
			} else if n.Mime == "application/pdf" {
				numbered, err := m.numberPages(ctx, c, n, string(r[:(part-1)*partSize]), chunk)
				if err != nil {
					return tool.Result{}, err
				}
				if numbered != chunk {
					head, chunk = head+"\n"+tool.PageRule, numbered
				}
			}
			note := ""
			if parts > 1 {
				note = fmt.Sprintf("part %d of %d", part, parts)
			}
			return tool.Result{Text: head + "\n\n" + chunk, Note: note}, nil
		},
	}
}

// longPDF begins what is said of a PDF of more pages than are read whole.
const longPDF = "(This PDF"

// pageLine is the line internal/extract writes before a PDF's page.
var pageLine = regexp.MustCompile(`(?m)^--- Page (\d+) ---$`)

// numberPages gives each page in a part of a PDF's text a number of its
// own, under the ref and title the book tools and search give it, so that
// an answer's link opens the page. before is the text before the part: a
// page that began there goes on in it.
func (m module) numberPages(ctx context.Context, c *tool.Call, n filesvc.Node, before, chunk string) (string, error) {
	var failed error
	label := func(page, rest string) string {
		id := strconv.FormatInt(n.ID, 10)
		num, err := c.Sources.Number(ctx, "file", id+"#p"+page, "Page "+page+" · "+n.Name, "/reader/"+id+"?page="+page,
			strings.TrimPrefix(path.Dir(n.Path), "/"))
		if err != nil {
			failed = err
		}
		return fmt.Sprintf("--- [%d] page %s%s ---", num, page, rest)
	}
	out := pageLine.ReplaceAllStringFunc(chunk, func(l string) string {
		return label(pageLine.FindStringSubmatch(l)[1], "")
	})
	if open := pageLine.FindAllStringSubmatch(before, -1); len(open) > 0 && !strings.HasPrefix(chunk, "--- Page ") {
		out = label(open[len(open)-1][1], ", continued") + "\n" + out
	}
	return out, failed
}

func (m module) create() *tool.Tool {
	return &tool.Tool{
		Name:  "create_file",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Write a new file",
		Kind:  tool.Action,
		Description: "Write a new text file of any kind in the person's files (Markdown, text, HTML, code, CSV, JSON, SVG). It never replaces an existing file. " +
			"It goes in the person's Copilot folder, or the path's folder if they named that folder.",
		Params: `{"type":"object","properties":{"path":{"type":"string","description":"The name, after the folder if they named one, e.g. /Notes/Plan.md"},"content":{"type":"string"}},"required":["path","content"]}`,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: create permission on the folder; never over an existing file (If-None-Match); end-to-end folders refused; text only (UTF-8), an SVG cleaned by svgsafe"},
		Cites:  []string{"file"},
		// A Markdown file's text is shown formatted, an SVG as its
		// drawing; any other file's text as written (contentField).
		MarkdownFields: []string{labelText},
		PictureFields:  []string{labelDrawing},
		Redraw:         redrawn,
		Timeout:        time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Writing " + path.Base(cleanPath(a.Str("path"))) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			p := cleanPath(c.Args.Str("path"))
			if p == "/" {
				return tool.Proposal{}, tool.Refuse("the path must name the new file, e.g. /Notes/Plan.md")
			}
			content, rep, err := asText(path.Base(p), c.Args.Raw("content"))
			if err != nil {
				return tool.Proposal{}, err
			}
			// Where it goes is the rule's to say, not the model's
			// (deliver.go): the path's folder when the person named it
			// in this chat, else the Copilot folder, which the card
			// shows.
			dir, err := Settle(ctx, m.Files, c, path.Dir(p))
			if err != nil {
				return tool.Proposal{}, err
			}
			if dir != path.Dir(p) {
				// Put elsewhere than the model said: under the next free
				// name there, since the model could not know what the
				// Copilot folder holds.
				free, err := m.Files.FreeName(ctx, c.Person.Files, dir, path.Base(p))
				if err != nil {
					return tool.Proposal{}, err
				}
				p = path.Join(dir, free)
			}
			if _, err := m.Files.Stat(ctx, c.Person.Files, p); err == nil {
				return tool.Proposal{}, tool.Refuse(p + " exists already; choose another name")
			}
			// A missing folder the person named is made with the file.
			if _, err := Into(ctx, m.Files, c, dir); err != nil {
				return tool.Proposal{}, err
			}
			c.Args["path"] = p
			fields := WithNewFolder(c, []tool.ActionField{{Label: "Folder", Value: path.Dir(p)}, {Label: "Name", Value: path.Base(p)}})
			if htmlpage.Is(p) {
				fields = append(fields, tool.ActionField{Label: "Opens as", Value: "a page in Files, sandboxed: its script runs, with no network and no access to Hearth"})
			}
			if rep.Changed() {
				fields = append(fields, tool.ActionField{Label: "Removed", Value: strings.Join(rep.Removed, ", ")})
			}
			fields = append(fields, contentField(p, content))
			return tool.Proposal{Summary: "Create the file " + path.Base(p), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p := c.Args.Str("path")
			content, _, err := asText(path.Base(p), c.Args.Raw("content"))
			if err != nil {
				return tool.Result{}, err
			}
			made, err := MakeFolders(ctx, m.Files, c)
			if err != nil {
				return tool.Result{}, err
			}
			n, _, err := m.Files.Write(ctx, c.Person.Files, p, strings.NewReader(content), int64(len(content)), filesvc.WriteOptions{IfNoneMatch: "*"})
			if err != nil {
				return tool.Result{}, err
			}
			line, err := m.cite(ctx, c, n)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: made + Told(c, "Done: created "+line, n.Path), Note: "created " + n.Name, Link: Link(n.Path)}, nil
		},
	}
}

func (m module) summarise() *tool.Tool {
	return &tool.Tool{
		Name:  "summarise_folder",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Read a folder",
		// It reads up to twenty whole files at once, so the person sees
		// which and says yes first, as for a change.
		Kind:        tool.Action,
		Description: fmt.Sprintf("Read the text of the files in a folder (up to %d, the first part of each) to summarise or compare them.", folderFiles),
		Params:      `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
		Access:      access, Cites: []string{"file"},
		Timeout: tool.MaxTimeout, MaxResult: folderFiles*(folderEach+400) + 200,
		Label: func(a tool.Args) string { return "Reading the folder " + cleanPath(a.Str("path")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			p := cleanPath(c.Args.Str("path"))
			if err := m.readable(ctx, c.Person.Files, p); err != nil {
				return tool.Proposal{}, err
			}
			_, list, err := m.Files.List(ctx, c.Person.Files, p)
			if err != nil {
				return tool.Proposal{}, err
			}
			n := 0
			for _, f := range list {
				if !f.IsDir && m.Extract.Supported(f.Name, f.Mime) {
					n++
				}
			}
			if n == 0 {
				return tool.Proposal{}, tool.Refuse(p + " has no files with text to read")
			}
			c.Args["path"] = p
			return tool.Proposal{Summary: "Read the files in " + p + " to summarise them", Fields: []tool.ActionField{
				{Label: "Folder", Value: p}, {Label: "Files read", Value: fmt.Sprintf("%d of %d", min(n, folderFiles), n)}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p := c.Args.Str("path")
			_, list, err := m.Files.List(ctx, c.Person.Files, p)
			if err != nil {
				return tool.Result{}, err
			}
			var b strings.Builder
			read := 0
			for _, f := range list {
				if f.IsDir || !m.Extract.Supported(f.Name, f.Mime) {
					continue
				}
				if read == folderFiles {
					break
				}
				line, err := m.cite(ctx, c, f)
				if err != nil {
					return tool.Result{}, err
				}
				_, text, err := m.text(ctx, c.Person, f.Path)
				if err != nil {
					msg, ok := tool.Refusal(err)
					if !ok {
						return tool.Result{}, err
					}
					text = msg
				}
				b.WriteString(line + "\n" + tool.Clip(text, folderEach) + "\n\n")
				read++
			}
			return tool.Result{Text: "Done: the files of " + p + ":\n\n" + b.String(), Note: tool.Count(read, "file") + " read", Link: Link(p)}, nil
		},
	}
}

// noText is what read_file says of a file with no text in it. Only a
// PDF's pages can be pictures of text (a scan); any other kind with no
// text is simply empty, as a new document is (2026-11-28: an empty new
// Word document was called "a scan or a picture without a text layer").
func noText(name string) string {
	if strings.EqualFold(path.Ext(name), ".pdf") {
		return "(no text: the pages are scans or pictures without a text layer)"
	}
	return "(the file is empty: it has no text)"
}

// text is a file's node and its text, refusing folders encrypted end to
// end, folders, and kinds without text.
func (m module) text(ctx context.Context, p tool.Person, fp string) (filesvc.Node, string, error) {
	if err := m.readable(ctx, p.Files, fp); err != nil {
		return filesvc.Node{}, "", err
	}
	n, err := m.Files.Stat(ctx, p.Files, fp)
	if err != nil {
		return filesvc.Node{}, "", err
	}
	if n.IsDir {
		return n, "", tool.Refuse(fp + " is a folder; list it instead")
	}
	if !m.Extract.Supported(n.Name, n.Mime) {
		if strings.EqualFold(path.Ext(n.Name), ".epub") {
			return n, "", tool.Refuse(n.Name + " is an EPUB book: the books tools read it")
		}
		return n, "", tool.Refuse(n.Name + " has no text to read (" + n.Mime + ")")
	}
	if n.Size > extract.MaxInput {
		return n, "", tool.Refuse(n.Name + " is too large to read whole (" + size(n.Size) + "); if it is a PDF or an EPUB book, the books tools read it a part at a time")
	}
	rc, n, err := m.Files.Read(ctx, p.Files, fp, 0, -1)
	if err != nil {
		return filesvc.Node{}, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, extract.MaxInput))
	if err != nil {
		return n, "", err
	}
	d, err := m.Extract.Read(ctx, n.Name, n.Mime, data)
	if errors.Is(err, extract.ErrUnsupported) {
		return n, "", tool.Refuse(n.Name + " has no text to read")
	}
	if err != nil {
		m.Log.DebugContext(ctx, "copilot: extract failed", "mime", n.Mime, "err", err)
		return n, "", tool.Refuse(n.Name + " could not be read: " + err.Error())
	}
	if d.Pages > 0 && d.Pages >= m.Extract.MaxPages() {
		// Said first: at the end only the last of many parts carried it,
		// and the pages read here passed for the whole book.
		has := "may have more pages"
		if m.PDF != nil {
			if src, err := books.Source(ctx, m.Files, n.ID); err == nil {
				if total, _, err := m.PDF.PDFOutline(ctx, src); err == nil && total <= d.Pages {
					return n, d.Text, nil
				} else if err == nil {
					has = fmt.Sprintf("has %d pages", total)
				}
			}
		}
		d.Text = fmt.Sprintf("%s %s; this text is only its first %d. find_in_book searches the whole PDF, read_pages reads any page.)\n\n%s", longPDF, has, d.Pages, d.Text)
	}
	return n, d.Text, nil
}

// source is a text file's own text, as written: an HTML page's markup
// rather than the words it shows (text), so an edit can find what it
// changes. Only what create_file may write is read so (textfile.go).
func (m module) source(ctx context.Context, p tool.Person, fp string) (filesvc.Node, string, error) {
	if err := m.readable(ctx, p.Files, fp); err != nil {
		return filesvc.Node{}, "", err
	}
	n, err := m.Files.Stat(ctx, p.Files, fp)
	if err != nil {
		return filesvc.Node{}, "", err
	}
	if n.IsDir {
		return n, "", tool.Refuse(fp + " is a folder; list it instead")
	}
	if err := textKind(n.Name); err != nil {
		return n, "", tool.Refuse(n.Name + " is not a text file; read it without source")
	}
	if n.Size > maxText {
		return n, "", tool.Refuse(n.Name + " is too large to read as written (" + size(n.Size) + "); read it without source")
	}
	rc, n, err := m.Files.Read(ctx, p.Files, fp, 0, -1)
	if err != nil {
		return filesvc.Node{}, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxText))
	if err != nil {
		return n, "", err
	}
	if !utf8.Valid(data) {
		return n, "", tool.Refuse(n.Name + " is not UTF-8 text; read it without source")
	}
	return n, string(data), nil
}

// ReadText is a file's text and its numbered source line, read as the
// person: read_file's own reading, for another module that reads files
// (presentations' material). The file is numbered among the chat's
// sources as read_file numbers it.
func ReadText(ctx context.Context, d Deps, c *tool.Call, fp string) (filesvc.Node, int, string, error) {
	m := module{d}
	n, text, err := m.text(ctx, c.Person, cleanPath(fp))
	if err != nil {
		return n, 0, "", err
	}
	num, _, err := m.number(ctx, c, n)
	return n, num, text, err
}
