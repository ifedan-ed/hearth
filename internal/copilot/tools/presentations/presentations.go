// Package presentations is the Copilot's presentations module, offered
// on demand: make_presentation makes a designed presentation (a .pptx of
// typed, laid-out slides; internal/slides) from the chat's last answer,
// files the person names, or a subject; make_report a Word report the
// same way (a .docx of checked sections; internal/reports).
//
// The tool reads the material as the person (the answer and its sources,
// the files through files.Service), hands it to the chat's presentations
// (tool.Call.Presentations), which start the job that writes it, and
// answers at once: the presentation appears in the chat as its outline
// and slides arrive, so the answer goes on streaming meanwhile
// (docs/plans/copilot-decks.md, section 5). It is a read: nothing reaches
// the person's files until they press Save (Maintainer, 2026-11-27).
//
// write_document's pptx (internal/copilot/tools/documents) stays for
// turning Markdown into slides as it is; the two descriptions say which
// is which.
package presentations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filetools "hearth/internal/copilot/tools/files"
	"hearth/internal/extract"
	filesvc "hearth/internal/files"
	picsvc "hearth/internal/pictures"
	reportcompose "hearth/internal/reports/compose"
	"hearth/internal/slides/compose"
	"hearth/internal/slides/poster"
	"hearth/internal/slides/spec"
)

// Deps is what the module reads with; Files nil: not offered.
type Deps struct {
	Files   *filesvc.Service
	Extract *extract.Extractor
	Log     *slog.Logger
}

type module struct{ Deps }

// Module is the presentations module.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "presentations", Tools: []*tool.Tool{m.make(), m.revise(), m.report(), m.infographic()},
		OnDemand: &tool.OnDemand{Summary: "make a designed presentation (slides), a Word report or an infographic on a subject, from the chat or from files",
			Hints: []string{"presentation", "presentations", "slides", "slideshow", "deck", "powerpoint", "pptx", "report", "reports", "docx", "infographic", "infographics", "poster"}}}
}

// maxFiles is how many files one presentation reads; maxPictures how many
// of the person's pictures it may show (a folder named gives its first).
const (
	maxFiles    = 10
	maxPictures = 12
)

// Description says when this tool is the one, against write_document.
const description = "Make a designed presentation, written slide by slide and shown in the chat as it is made; it is kept with the chat until " +
	"the person saves it. Use it for \"make a presentation/slides about ...\". Material: your last answer (from_answer), files by path, " +
	"or the subject alone; pictures: the person's pictures or folders of them it may show. Answer briefly while it is made; do not list its slides. " +
	"For Markdown turned into slides as written, use write_document."

func (m module) make() *tool.Tool {
	themes := `"` + strings.Join(spec.ThemeIDs(), `","`) + `"`
	return &tool.Tool{
		Name:        "make_presentation",
		Areas:       tool.Areas{tool.AreaFiles: tool.Part},
		Title:       "Make a presentation",
		Kind:        tool.Read,
		Description: description,
		Params: `{"type":"object","properties":{"subject":{"type":"string","description":"What it is about, in the person's words"},` +
			`"slides":{"type":"integer","minimum":3,"maximum":` + strconv.Itoa(compose.MaxSlides) + `,"description":"Only a number the person names"},"notes":{"type":"string","description":"Audience, tone, what to stress"},` +
			`"theme":{"type":"string","enum":[` + themes + `],"description":"Only a look the person names; leave out otherwise"},"files":{"type":"array","items":{"type":"string"},"maxItems":` + strconv.Itoa(maxFiles) + `},` +
			`"pictures":{"type":"array","items":{"type":"string"},"maxItems":` + strconv.Itoa(maxPictures) + `,"description":"Paths of pictures or folders of pictures to show"},` +
			`"from_answer":{"type":"boolean","description":"Make it from your last answer"}},"required":["subject"]}`,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: read on each file and picture named, list on a folder of pictures (end-to-end folders refused); " +
			"the chat's own answer and sources"},
		Cites:   []string{"file"},
		Needs:   func() bool { return m.Files != nil },
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string {
			return "Starting a presentation on " + clip(a.Str("subject"), 60)
		},
		Run: m.run,
	}
}

func (m module) run(ctx context.Context, c *tool.Call) (tool.Result, error) {
	if c.Presentations == nil {
		return tool.Result{}, tool.Refuse("presentations are made in a chat")
	}
	subject := strings.TrimSpace(c.Args.Str("subject"))
	if subject == "" {
		return tool.Result{}, tool.Refuse("subject is required")
	}
	r := tool.PresentationRequest{Subject: subject, Notes: c.Args.Str("notes"), Slides: int(c.Args.Num("slides")), Theme: c.Args.Str("theme")}
	// No number: the person named none, and Start makes about ten.
	if err := m.gather(ctx, c, &r); err != nil {
		return tool.Result{}, err
	}
	started, err := c.Presentations.Start(ctx, r)
	if err != nil {
		return tool.Result{}, err
	}
	text := "The presentation is being made and appears in the chat as its slides are written; the person saves it from there. " +
		"Say so in a sentence; do not describe or list its slides."
	if len(started.Skipped) > 0 {
		text += " These pictures could not be read as pictures and are left out (say so): " + strings.Join(started.Skipped, ", ") + "."
	}
	return tool.Result{Text: text, Note: "started", View: map[string]string{"presentation": started.Key}}, nil
}

// gather reads a presentation's or a report's material as the person:
// the chat's last answer with its sources (from_answer), the files named,
// the pictures named.
func (m module) gather(ctx context.Context, c *tool.Call, r *tool.PresentationRequest) error {
	at := map[int]int{} // where each source is in the material
	if c.Args.Bool("from_answer") && c.Chat != nil {
		a, ok, err := c.Chat.Answer(ctx)
		if err != nil {
			return err
		}
		if ok {
			r.Answer = a.Text
			for _, s := range a.Sources {
				at[s.N] = len(r.Material)
				r.Material = append(r.Material, tool.Material{Number: s.N, Title: s.Title, Detail: s.Detail, Link: s.Link})
			}
		}
	}
	paths := c.Args.Strs("files")
	if len(paths) > maxFiles {
		return tool.Refuse(fmt.Sprintf("at most %d files", maxFiles))
	}
	fd := filetools.Deps{Files: m.Files, Extract: m.Extract, Log: m.Log}
	var err error
	for _, p := range paths {
		n, num, text, err := filetools.ReadText(ctx, fd, c, p)
		if err != nil {
			return err
		}
		if i, ok := at[num]; ok {
			// A source of the answer too: there by its title alone.
			r.Material[i].Text = text
			continue
		}
		at[num] = len(r.Material)
		r.Material = append(r.Material, tool.Material{Number: num, Title: n.Name, Detail: n.Path, Link: filetools.Link(n.Path), Text: text})
	}
	r.Pictures, err = m.pictures(ctx, c, c.Args.Strs("pictures"))
	return err
}

// reportDescription says when make_report is the one, against
// write_document.
const reportDescription = "Make a Word report (.docx): outlined, its sections written side by side with tables, figures, pictures and numbered references, " +
	"shown in the chat as it is made and kept with the chat until the person saves it. Use it for \"write/make a report on ...\". Material: your last answer " +
	"(from_answer), files by path, or the subject alone. Answer briefly while it is made; do not list its sections. For Markdown saved as a document as written, use write_document."

// report is make_report: a Word report in the presentations' shape.
func (m module) report() *tool.Tool {
	return &tool.Tool{
		Name:        "make_report",
		Areas:       tool.Areas{tool.AreaFiles: tool.Part},
		Title:       "Make a report",
		Kind:        tool.Read,
		Description: reportDescription,
		Params: `{"type":"object","properties":{"subject":{"type":"string","description":"What it is about, in the person's words"},` +
			`"sections":{"type":"integer","minimum":1,"maximum":` + strconv.Itoa(reportcompose.MaxSections) + `,"description":"Only a number the person names"},"notes":{"type":"string","description":"Audience, tone, what to stress"},` +
			`"files":{"type":"array","items":{"type":"string"},"maxItems":` + strconv.Itoa(maxFiles) + `},"pictures":{"type":"array","items":{"type":"string"},"maxItems":` + strconv.Itoa(maxPictures) + `,"description":"Paths of pictures or folders of pictures to show"},` +
			`"from_answer":{"type":"boolean","description":"Make it from your last answer"}},"required":["subject"]}`,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: read on each file and picture named, list on a folder of pictures (end-to-end folders refused); " +
			"the chat's own answer and sources"},
		Cites:   []string{"file"},
		Needs:   func() bool { return m.Files != nil },
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string {
			return "Starting a report on " + clip(a.Str("subject"), 60)
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			if c.Presentations == nil {
				return tool.Result{}, tool.Refuse("reports are made in a chat")
			}
			subject := strings.TrimSpace(c.Args.Str("subject"))
			if subject == "" {
				return tool.Result{}, tool.Refuse("subject is required")
			}
			r := tool.PresentationRequest{Subject: subject, Notes: c.Args.Str("notes"), Slides: int(c.Args.Num("sections")), Kind: "report"}
			if err := m.gather(ctx, c, &r); err != nil {
				return tool.Result{}, err
			}
			started, err := c.Presentations.Start(ctx, r)
			if err != nil {
				return tool.Result{}, err
			}
			text := "The report is being made and appears in the chat as its sections are written; the person saves it from there. " +
				"Say so in a sentence; do not describe or list its sections."
			if len(started.Skipped) > 0 {
				text += " These pictures could not be read as pictures and are left out (say so): " + strings.Join(started.Skipped, ", ") + "."
			}
			return tool.Result{Text: text, Note: "started", View: map[string]string{"report": started.Key}}, nil
		},
	}
}

// reviseDescription says what revise_presentation changes.
const reviseDescription = "Change a presentation made in this chat (the latest unless presentation names one): redo a slide as asked (request; its kind may change), " +
	"add a slide after slide n (slide 0: first), remove one, or give a slide a picture (picture_prompt: made by the image model; with change_picture, " +
	"the slide's own picture changed; picture_path: one of the person's). action outline says what the slides are now. Only the slide asked about changes."

func (m module) revise() *tool.Tool {
	return &tool.Tool{
		Name:        "revise_presentation",
		Areas:       tool.Areas{tool.AreaFiles: tool.Part},
		Title:       "Change a presentation",
		Kind:        tool.Read,
		Description: reviseDescription,
		Params: `{"type":"object","properties":{"presentation":{"type":"string"},"action":{"type":"string","enum":["redo","add","remove","picture","outline"]},` +
			`"slide":{"type":"integer","minimum":0,"maximum":` + strconv.Itoa(compose.MaxSlides) + `},"request":{"type":"string","description":"What to change, in the person's words"},` +
			`"picture_prompt":{"type":"string","maxLength":4000},"change_picture":{"type":"boolean"},"picture_path":{"type":"string"}},"required":["action"]}`,
		Access: tool.Access{Area: "files", Check: "the chat's own presentation, made, of the person; a picture named read as the person through files.Service (end-to-end folders refused)"},
		Needs:  func() bool { return m.Files != nil },
		// A picture can take the image model a minute.
		Timeout: 2 * time.Minute, MaxResult: 4000,
		Label: func(a tool.Args) string {
			switch a.Str("action") {
			case "outline":
				return "Reading the presentation"
			case "remove":
				return "Taking out slide " + a.Str("slide")
			case "add":
				return "Adding a slide"
			case "picture":
				return "Changing slide " + a.Str("slide") + "'s picture"
			}
			return "Changing slide " + a.Str("slide")
		},
		Run: m.change,
	}
}

func (m module) change(ctx context.Context, c *tool.Call) (tool.Result, error) {
	if c.Presentations == nil {
		return tool.Result{}, tool.Refuse("presentations are changed in a chat")
	}
	r := tool.PresentationChange{Key: c.Args.Str("presentation"), Action: c.Args.Str("action"), Slide: int(c.Args.Num("slide")),
		Request: strings.TrimSpace(c.Args.Str("request")), Prompt: strings.TrimSpace(c.Args.Str("picture_prompt")), Modify: c.Args.Bool("change_picture")}
	if (r.Action == "redo" || r.Action == "add") && r.Request == "" {
		return tool.Result{}, tool.Refuse("request is required: what the slide should say or show")
	}
	if p := c.Args.Str("picture_path"); p != "" {
		pics, err := m.pictures(ctx, c, []string{p})
		if err != nil {
			return tool.Result{}, err
		}
		if len(pics) != 1 {
			return tool.Result{}, tool.Refuse("picture_path must name one picture")
		}
		r.File = &pics[0]
	}
	done, err := c.Presentations.Revise(ctx, r)
	if err != nil {
		return tool.Result{}, err
	}
	text := "Done; the presentation in the chat shows it, and Save to Files saves it again. It is now " + done.Outline
	if r.Action == "outline" {
		text = "The presentation is " + done.Outline
		return tool.Result{Text: text, Note: "read"}, nil
	}
	return tool.Result{Text: text, Note: "changed", View: map[string]string{"presentation": done.Key}}, nil
}

// pictures are the person's pictures named (files, or folders whose
// pictures are taken in name order), checked as theirs: read on each,
// none in a folder encrypted end to end (Hearth cannot read those), none
// an SVG (a drawing, not a photograph; it is not placed on slides).
func (m module) pictures(ctx context.Context, c *tool.Call, paths []string) ([]tool.PresentationPicture, error) {
	var out []tool.PresentationPicture
	add := func(n filesvc.Node) {
		if len(out) >= maxPictures {
			return
		}
		p := n.Path
		out = append(out, tool.PresentationPicture{Name: n.Name, Folder: path.Dir(p), Open: func(ctx context.Context) (io.ReadCloser, error) {
			r, _, err := m.Files.Read(ctx, c.Person.Files, p, 0, -1)
			return r, err
		}})
	}
	for _, raw := range paths {
		p := path.Clean("/" + strings.TrimSpace(raw))
		n, err := m.Files.Stat(ctx, c.Person.Files, p)
		if errors.Is(err, filesvc.ErrNotFound) {
			return nil, tool.Refuse("there is no " + p + " in your files")
		}
		if err != nil {
			return nil, err
		}
		if crypt, err := m.Files.CryptOf(ctx, c.Person.Files, p); err != nil {
			return nil, err
		} else if crypt != nil && crypt.Mode == filesvc.CryptE2EE {
			return nil, tool.Refuse(p + " is in a folder encrypted end to end; Hearth cannot read its pictures")
		}
		if !n.IsDir {
			if !picsvc.IsPicture(n) || strings.EqualFold(n.Mime, "image/svg+xml") {
				return nil, tool.Refuse(n.Name + " is not a photograph or picture that can go on a slide")
			}
			if !n.Perm.Has(filesvc.PermRead) {
				return nil, tool.Refuse("you may not read " + n.Name)
			}
			add(n)
			continue
		}
		_, children, err := m.Files.List(ctx, c.Person.Files, p)
		if err != nil {
			return nil, err
		}
		sort.Slice(children, func(i, j int) bool { return children[i].Name < children[j].Name })
		for _, ch := range children {
			if picsvc.IsPicture(ch) && !strings.EqualFold(ch.Mime, "image/svg+xml") && ch.Perm.Has(filesvc.PermRead) {
				add(ch)
			}
		}
	}
	return out, nil
}

// clip cuts a label's text to n characters.
func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

// infographicDescription says when make_infographic is the one.
const infographicDescription = "Make an infographic: a designed poster of key numbers, a few sections of short points (some with a figure) and a takeaway, " +
	"written section by section and shown in the chat as it is made, kept with the chat until the person saves it (PNG). Use it for \"make an infographic/poster of ...\". " +
	"Material: your last answer (from_answer), files by path, or the subject alone. Answer briefly while it is made."

// infographic is make_infographic: a poster in the presentations' shape.
func (m module) infographic() *tool.Tool {
	return &tool.Tool{
		Name:        "make_infographic",
		Areas:       tool.Areas{tool.AreaFiles: tool.Part},
		Title:       "Make an infographic",
		Kind:        tool.Read,
		Description: infographicDescription,
		Params: `{"type":"object","properties":{"subject":{"type":"string","description":"What it is about, in the person's words"},` +
			`"sections":{"type":"integer","minimum":` + strconv.Itoa(poster.MinSections) + `,"maximum":` + strconv.Itoa(poster.MaxSections) + `,"description":"Only a number the person names"},"notes":{"type":"string","description":"Audience, what to stress"},` +
			`"style":{"type":"string","enum":["` + strings.Join(poster.Styles(), `","`) + `"],"description":"Only a look the person names"},` +
			`"orientation":{"type":"string","enum":["landscape","portrait","square"]},` +
			`"files":{"type":"array","items":{"type":"string"},"maxItems":` + strconv.Itoa(maxFiles) + `},"from_answer":{"type":"boolean","description":"Make it from your last answer"}},"required":["subject"]}`,
		Access:  tool.Access{Area: "files", Check: "files.Service as the person: read on each file named; the chat's own answer and sources"},
		Cites:   []string{"file"},
		Needs:   func() bool { return m.Files != nil },
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string {
			return "Starting an infographic on " + clip(a.Str("subject"), 60)
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			if c.Presentations == nil {
				return tool.Result{}, tool.Refuse("infographics are made in a chat")
			}
			subject := strings.TrimSpace(c.Args.Str("subject"))
			if subject == "" {
				return tool.Result{}, tool.Refuse("subject is required")
			}
			r := tool.PresentationRequest{Subject: subject, Notes: c.Args.Str("notes"), Slides: int(c.Args.Num("sections")), Kind: "infographic",
				Style: c.Args.Str("style"), Orientation: c.Args.Str("orientation")}
			if err := m.gather(ctx, c, &r); err != nil {
				return tool.Result{}, err
			}
			started, err := c.Presentations.Start(ctx, r)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "The infographic is being made and appears in the chat when it is drawn; the person saves it from there. Say so in a sentence.",
				Note: "started", View: map[string]string{"infographic": started.Key}}, nil
		},
	}
}
