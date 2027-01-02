// Package documents is the Copilot's documents module, offered on
// demand: write_document makes a Word document, a workbook or a
// presentation (internal/officegen) from Markdown or from the last
// answer, and save_answer saves the last answer as a Markdown file or a
// PDF (Hearth's Markdown page, internal/docpdf over Typst), each with
// the sources the answer cites listed at its end. Both are proposals:
// nothing is written before the person's yes. make_workbook
// (workbook.go) is a deliverable: a new file, written at once.
//
// The same saving serves the answer's own "Save as" on the web (Save,
// called by copilot.Service.SaveAnswer): there the person's click is
// the yes.
//
// Every file is written through files.Service as the person, in a
// folder they may add to (end-to-end folders refused: the server cannot
// write into them), under a name no file there has yet, never over a
// file (If-None-Match).
package documents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/citeorder"
	"hearth/internal/copilot/tool"
	filetools "hearth/internal/copilot/tools/files"
	"hearth/internal/docpdf"
	filesvc "hearth/internal/files"
	"hearth/internal/officegen"
)

// Deps is what the module works with: Files (nil: nothing offered), PDF
// (nil or off: no PDFs) and Origin, Hearth's public address, which
// makes the sources' links work outside Hearth (in a PDF, a mail).
type Deps struct {
	Files  *filesvc.Service
	PDF    *docpdf.Service
	Origin string
}

type module struct{ Deps }

// Module is the documents module.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "documents", Tools: []*tool.Tool{m.write(), m.saveAnswer(), m.workbook()},
		OnDemand: &tool.OnDemand{Summary: "write Word, Excel or PowerPoint files; make workbooks with formulas; save an answer as Markdown or PDF",
			Hints: []string{"docx", "xlsx", "pptx", "word", "excel", "spreadsheet", "workbook", "powerpoint", "presentation", "slides", "export"}}}
}

func (m module) on() bool { return m.Files != nil }

// Formats and what people call them.
var formatNames = map[string]string{"md": "Markdown", "pdf": "PDF", "docx": "Word document", "xlsx": "Excel workbook", "pptx": "PowerPoint presentation"}

var access = tool.Access{Area: "files", Check: "files.Service as the person: create permission on the folder; a new name, never over a file (If-None-Match); end-to-end folders refused"}

// maxShown bounds the text the card shows.
const maxShown = 4000

func (m module) write() *tool.Tool {
	return &tool.Tool{
		Name:  "write_document",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Write an Office document",
		Kind:  tool.Action,
		Description: "Write a Word document (docx), Excel workbook (xlsx: one sheet per Markdown table) or PowerPoint presentation (pptx: a slide per " +
			"# or ## heading) into the person's Copilot folder, or folder if they named one, from markdown, or from your last answer when markdown is left out (its sources listed).",
		Params: `{"type":"object","properties":{"format":{"type":"string","enum":["docx","xlsx","pptx"]},"name":{"type":"string"},` +
			`"folder":{"type":"string"},"markdown":{"type":"string"}},"required":["format"]}`,
		Access: access, Cites: []string{"file"}, Needs: m.on, MarkdownFields: []string{"Text"},
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Writing a " + formatNames[a.Str("format")] },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			if f := c.Args.Str("format"); f != "docx" && f != "xlsx" && f != "pptx" {
				return tool.Proposal{}, tool.Refuse("format is docx, xlsx or pptx")
			}
			return m.propose(ctx, c)
		},
		Run: m.run,
	}
}

func (m module) saveAnswer() *tool.Tool {
	return &tool.Tool{
		Name:  "save_answer",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Save an answer",
		Kind:  tool.Action,
		Description: "Save your last answer, as written, with the sources it cites listed at the end, as a Markdown file (md) or a PDF (pdf) " +
			"in the person's Copilot folder, or folder if they named one. name is optional.",
		Params: `{"type":"object","properties":{"format":{"type":"string","enum":["md","pdf"]},"name":{"type":"string"},"folder":{"type":"string"}},"required":["format"]}`,
		Access: access, Cites: []string{"file"}, Needs: m.on, MarkdownFields: []string{"Text"},
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Saving the answer as " + formatNames[a.Str("format")] },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			if f := c.Args.Str("format"); f != "md" && f != "pdf" {
				return tool.Proposal{}, tool.Refuse("format is md or pdf")
			}
			delete(c.Args, "markdown") // the answer as written, never a retelling
			return m.propose(ctx, c)
		},
		Run: m.run,
	}
}

// propose checks where the file goes and what it holds, and shows it:
// the folder, the name it will have, and its text's start.
func (m module) propose(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
	format := c.Args.Str("format")
	md, title, err := m.content(ctx, c)
	if err != nil {
		return tool.Proposal{}, err
	}
	if format == "pdf" && !m.PDF.Enabled() {
		return tool.Proposal{}, tool.Refuse("PDFs cannot be made on this server; save it as md")
	}
	// The folder is the rule's to say (tools/files deliver.go): the one
	// given when the person named it in this chat, else the Copilot
	// folder. The card shows it. A missing folder the person named is
	// made on the yes (filetools.Into); it has no files yet, so the name
	// is free.
	settled, err := filetools.Settle(ctx, m.Files, c, c.Args.Str("folder"))
	if err != nil {
		return tool.Proposal{}, err
	}
	dir, err := filetools.Into(ctx, m.Files, c, settled)
	if err != nil {
		return tool.Proposal{}, err
	}
	folder, name := dir.Path, fileName(c.Args.Str("name"), title, format)
	if _, made := filetools.NewFolderField(c); !made {
		if folder, name, err = Place(ctx, m.Files, c.Person.Files, folder, c.Args.Str("name"), title, format); err != nil {
			return tool.Proposal{}, err
		}
	}
	if format == "xlsx" {
		// Checked now, so the card never promises a workbook with no table.
		if _, err := officegen.Make("xlsx", title, md); errors.Is(err, officegen.ErrNoTable) {
			return tool.Proposal{}, tool.Refuse(err.Error())
		}
	}
	c.Args["folder"], c.Args["name"] = folder, strings.TrimSuffix(name, "."+format)
	what := "the text below"
	if _, given := c.Args["markdown"]; !given {
		what = "your last answer, as written, with its sources"
	}
	text := string(md)
	if r := []rune(text); len(r) > maxShown {
		text = string(r[:maxShown]) + fmt.Sprintf("\n[... and %d more characters]", len(r)-maxShown)
	}
	return tool.Proposal{Summary: "Save " + name + " (" + formatNames[format] + ")", Fields: filetools.WithNewFolder(c, []tool.ActionField{
		{Label: "Folder", Value: folder}, {Label: "Name", Value: name}, {Label: "From", Value: what}, {Label: "Text", Value: text}})}, nil
}

func (m module) run(ctx context.Context, c *tool.Call) (tool.Result, error) {
	md, title, err := m.content(ctx, c)
	if err != nil {
		return tool.Result{}, err
	}
	made, err := filetools.MakeFolders(ctx, m.Files, c)
	if err != nil {
		return tool.Result{}, err
	}
	n, err := Write(ctx, m.Deps, c.Person.Files, c.Args.Str("format"), c.Args.Str("folder"), c.Args.Str("name"), title, md)
	if err != nil {
		return tool.Result{}, err
	}
	num, err := c.Sources.Number(ctx, "file", strconv.FormatInt(n.ID, 10), n.Name, filetools.Link(n.Path), path.Dir(n.Path))
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{Text: made + filetools.Told(c, fmt.Sprintf("Done: saved [%d] %s in %s.", num, n.Name, path.Dir(n.Path)), n.Path), Note: "saved " + n.Name, Link: filetools.Link(n.Path)}, nil
}

// content is the Markdown a file is made from (the call's, or the last
// answer with its sources) and its title.
func (m module) content(ctx context.Context, c *tool.Call) ([]byte, string, error) {
	if _, given := c.Args["markdown"]; given {
		md := c.Args.Raw("markdown")
		if strings.TrimSpace(md) == "" {
			return nil, "", tool.Refuse("markdown is empty")
		}
		return []byte(md), Title(md, c.Args.Str("name")), nil
	}
	if c.Chat == nil {
		return nil, "", tool.Refuse("there is no answer here to save")
	}
	a, ok, err := c.Chat.Answer(ctx)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", tool.Refuse("there is no answer yet to save; answer first, or give the markdown")
	}
	md := Compose(a, m.Origin)
	return md, Title(a.Text, c.Args.Str("name")), nil
}

// Compose is an answer as a document: its text as written, then its
// cited sources under "Sources", each with its number, title, detail
// and an address that opens it (Hearth's own links made whole with the
// server's address). The citations are numbered as the chat shows them,
// in the order the text cites them (internal/copilot/citeorder), so the
// document reads as the answer did on screen.
func Compose(a tool.Answer, origin string) []byte {
	byN := map[int]tool.Cited{}
	for _, s := range a.Sources {
		byN[s.N] = s
	}
	text, order := citeorder.Renumber(a.Text, func(n int) bool { _, ok := byN[n]; return ok })
	var b bytes.Buffer
	b.WriteString(strings.TrimSpace(text))
	b.WriteString("\n")
	if len(order) > 0 {
		b.WriteString("\n## Sources\n\n")
		for i, n := range order {
			s := byN[n]
			s.N = i + 1
			link := s.Link
			if strings.HasPrefix(link, "/") {
				link = strings.TrimRight(origin, "/") + link
			}
			line := fmt.Sprintf("- [%d] ", s.N)
			if link != "" && (strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://")) {
				line += "[" + escapeMD(s.Title) + "](<" + link + ">)"
			} else {
				line += escapeMD(s.Title)
			}
			if s.Detail != "" {
				line += ", " + escapeMD(s.Detail)
			}
			b.WriteString(line + "\n")
		}
	}
	return b.Bytes()
}

// escapeMD keeps a title's characters from being read as Markdown.
func escapeMD(s string) string {
	return strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `_`, `\_`, "`", "\\`", `<`, `\<`).Replace(s)
}

var headingLine = regexp.MustCompile(`(?m)^#{1,3}\s+(.+?)\s*#*\s*$`)

// Title is a document's title: the name given, else the text's first
// heading, else "Copilot answer" and the day.
func Title(md, name string) string {
	if name = strings.TrimSpace(name); name != "" {
		// Only a format's own ending: "Dr. Smith referral" has none.
		if ext := path.Ext(name); ext != "" && formatNames[strings.ToLower(ext[1:])] != "" {
			name = strings.TrimSuffix(name, ext)
		}
		return name
	}
	if m := headingLine.FindStringSubmatch(md); m != nil {
		return tool.OneLine(strings.Trim(m[1], "*_`"), 80)
	}
	return "Copilot answer " + time.Now().Format("2006-01-02")
}

// badName are characters a file name here may not hold.
var badName = strings.NewReplacer("/", "-", `\`, "-", "\x00", "", ":", " -")

// Place checks the folder and picks a name there no file has yet: name
// (or title) and the format's extension, numbered when taken. It refuses
// a folder that does not exist, one they may not add to and an end-to-end
// folder (tools/files NewIn). folder is the caller's choice as it stands: the
// tools settle theirs by the named-folder rule first (propose), and the
// person's own Save as (internal/copilot answers.go) gives the folder
// they picked, "" being the top of their files.
func Place(ctx context.Context, f *filesvc.Service, u filesvc.User, folder, name, title, format string) (string, string, error) {
	folder = strings.TrimSpace(folder)
	if !strings.HasPrefix(folder, "/") {
		folder = "/" + folder
	}
	folder = path.Clean(folder)
	if _, err := filetools.NewIn(ctx, f, u, folder); err != nil {
		return "", "", err
	}
	free, err := f.FreeName(ctx, u, folder, fileName(name, title, format))
	if err != nil {
		return "", "", err
	}
	return folder, free, nil
}

// fileName is the name a saved file asks for: name (or title) without
// the characters a name may not hold, at most 200 characters, with the
// format's extension.
func fileName(name, title, format string) string {
	base := strings.TrimSpace(badName.Replace(name))
	if base == "" {
		base = strings.TrimSpace(badName.Replace(title))
	}
	base = strings.TrimSuffix(base, "."+format)
	if r := []rune(base); len(r) > 200 {
		base = string(r[:200])
	}
	if base == "" || base == "." || base == ".." {
		base = "Copilot answer"
	}
	return base + "." + format
}

// Write makes the file of a format from Markdown and writes it as the
// person: a new name in the folder (Place again, since another file may
// have taken the name since the card), never over a file.
func Write(ctx context.Context, d Deps, u filesvc.User, format, folder, name, title string, md []byte) (filesvc.Node, error) {
	folder, free, err := Place(ctx, d.Files, u, folder, name, title, format)
	if err != nil {
		return filesvc.Node{}, err
	}
	var data []byte
	switch format {
	case "md":
		data = md
	case "pdf":
		p, err := d.PDF.FromMarkdown(ctx, u, folder, md)
		if err != nil {
			return filesvc.Node{}, err
		}
		data = p.Data
	case "docx", "xlsx", "pptx":
		if data, err = officegen.Make(format, title, md); err != nil {
			if errors.Is(err, officegen.ErrNoTable) || errors.Is(err, officegen.ErrTooLarge) {
				return filesvc.Node{}, tool.Refuse(err.Error())
			}
			return filesvc.Node{}, err
		}
	default:
		return filesvc.Node{}, tool.Refuse("format is md, pdf, docx, xlsx or pptx")
	}
	n, _, err := d.Files.Write(ctx, u, path.Join(folder, free), bytes.NewReader(data), int64(len(data)), filesvc.WriteOptions{IfNoneMatch: "*"})
	return n, err
}
