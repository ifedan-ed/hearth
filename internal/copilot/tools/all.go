// Package tools lists every Copilot module, once. Adding a module is its
// package under internal/copilot/tools and one line in All (and, when it
// needs a service the Copilot does not have yet, one field in Deps);
// docs/design.md, "How to add a Copilot tool", has the whole recipe.
//
// The order here is the order the model is told of the tools; it is part
// of the request every turn sends, so it is kept stable (providers cache
// a prompt by its exact bytes).
package tools

import (
	"fmt"
	"log/slog"
	"reflect"
	"slices"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/books"
	"hearth/internal/copilot/tools/deck"
	"hearth/internal/copilot/tools/documents"
	"hearth/internal/copilot/tools/files"
	"hearth/internal/copilot/tools/index"
	"hearth/internal/copilot/tools/literature"
	"hearth/internal/copilot/tools/mail"
	"hearth/internal/copilot/tools/memory"
	"hearth/internal/copilot/tools/notes"
	"hearth/internal/copilot/tools/pagepics"
	"hearth/internal/copilot/tools/pages"
	"hearth/internal/copilot/tools/pdf"
	"hearth/internal/copilot/tools/pictures"
	"hearth/internal/copilot/tools/pim"
	"hearth/internal/copilot/tools/presentations"
	"hearth/internal/copilot/tools/spaces"
	formtables "hearth/internal/copilot/tools/tables"
	"hearth/internal/copilot/tools/web"
	decksvc "hearth/internal/deck"
	"hearth/internal/docpdf"
	"hearth/internal/extract"
	filesvc "hearth/internal/files"
	formsvc "hearth/internal/forms"
	"hearth/internal/imageops"
	indexsvc "hearth/internal/index"
	"hearth/internal/llm"
	"hearth/internal/mailapp"
	"hearth/internal/ncbi"
	notesvc "hearth/internal/notes"
	"hearth/internal/pagefigures"
	"hearth/internal/pdfops"
	picsvc "hearth/internal/pictures"
	pimsvc "hearth/internal/pim"
	"hearth/internal/pim/sched"
	"hearth/internal/preprints"
	"hearth/internal/reader"
	"hearth/internal/references"
	"hearth/internal/shares"
	"hearth/internal/signing"
	spacesvc "hearth/internal/spaces"
	tablessvc "hearth/internal/tables"
	"hearth/internal/users"
	"hearth/internal/webread"
)

// Deps are the services the modules use. A nil service leaves its
// module's tools registered but not offered (each tool's Needs says so),
// as Mail, Spaces and Deck on a server without them.
type Deps struct {
	Files   *filesvc.Service
	Extract *extract.Extractor
	PIM     *pimsvc.Service
	Mail    *mailapp.Service
	Spaces  *spacesvc.Service
	Deck    *decksvc.Service
	Index   *indexsvc.Service
	// Shares and Users make shares as the person (file_actions'
	// share_file); nil leaves sharing out.
	Shares *shares.Service
	Users  *users.Service
	// LLM searches the web through LiteLLM and Web reads pages; either
	// nil leaves the web out.
	LLM *llm.Client
	Web *webread.Reader
	// Literature (PubMed, PMC, Crossref), Preprints (arXiv, Europe PMC)
	// and References (saving papers); nil leaves each out.
	Literature *ncbi.Service
	Preprints  *preprints.Client
	References *references.Service
	// Sched tells invited people of an event's changes (pim_actions);
	// Notes writes note pages (notes_actions); PDF fills forms and finds
	// places to sign, Signing sends requests (pdf_actions). Nil leaves
	// each out; Signing is a function because that service is made after
	// the Copilot.
	Sched   *sched.Service
	Notes   *notesvc.Service
	PDF     *pdfops.Service
	Signing func() *signing.Service
	// Documents makes PDFs (documents: save_answer); Origin is Hearth's
	// public address, for saved answers' links.
	Documents *docpdf.Service
	Origin    string
	// Pictures (Files' picture tools) and Images (the picture engine)
	// serve the picture tools (pictures, figures); nil leaves the edits,
	// PNG copies and the image model's tools out.
	Pictures *picsvc.Service
	Images   *imageops.Engine
	// Reader (EPUBs' contents and sections, searching inside a book) and
	// PDFPages (a PDF's outline and pages, read a part at a time) serve
	// the book tools; nil Reader leaves them out.
	Reader   *reader.Service
	PDFPages books.PDF
	// PageFigures are the pictures on PDF pages, shown to a model that
	// sees pictures beside the pages read_pages reads (pagepics); nil
	// leaves them out.
	PageFigures *pagefigures.Service
	// Tables and Forms serve the Forms and Tables tools (forms_tables);
	// nil leaves each app's tools out.
	Tables *tablessvc.Service
	Forms  *formsvc.Service
	// Memory keeps the Copilot's memory of each person (update_memory);
	// nil leaves it out.
	Memory memory.Store
	Log    *slog.Logger
}

// All are the modules, one line each. Those offered on demand
// (tool.OnDemand) come after the ones always offered: a turn's tool
// list is always-offered first, so loading a group adds to its end and
// the start providers cache stays the same.
//
// Each module is listed with the services it was given (mod), so the
// registry knows which of the person's areas its tools can reach and
// refuses a tool that does not say how it stands to each (tool.Areas).
func All(d Deps) []tool.Module {
	pics := pagepics.Deps{Figures: d.PageFigures, Log: d.Log}
	if d.LLM != nil {
		pics.Sees = d.LLM
	}
	fd := files.Deps{Files: d.Files, Extract: d.Extract, Sharing: files.Sharing{Shares: d.Shares, Users: d.Users}, PDF: d.PDFPages, Log: d.Log}
	md := mail.Deps{Mail: d.Mail, Files: d.Files}
	pd := pim.Deps{PIM: d.PIM, Sched: d.Sched}
	gd := pictures.Deps{Files: d.Files, Pictures: d.Pictures, Engine: d.Images, LLM: d.LLM}
	sd := spaces.Deps{Spaces: d.Spaces}
	dd := deck.Deps{Deck: d.Deck}
	return []tool.Module{
		mod(files.Module(fd), fd),
		mod(mail.Module(md), md),
		mod(pim.Module(pd), pd),
		mod(spaces.Module(sd), sd),
		mod(deck.Module(dd), dd),
		with(index.Module, index.Deps{Index: d.Index}),
		mod(mail.Actions(md), md),
		mod(files.Actions(fd), fd),
		with(web.Module, web.Deps{LLM: d.LLM, Reader: d.Web}),
		with(literature.Module, literature.Deps{NCBI: d.Literature, Preprints: d.Preprints, References: d.References}),
		mod(pim.Actions(pd), pd),
		with(notes.Actions, notes.Deps{Notes: d.Notes, Files: d.Files}),
		with(pdf.Module, pdf.Deps{PDF: d.PDF, Files: d.Files, Signing: d.Signing, Users: d.Users}),
		mod(spaces.Actions(sd), sd),
		mod(deck.Actions(dd), dd),
		with(documents.Module, documents.Deps{Files: d.Files, PDF: d.Documents, Origin: d.Origin}),
		mod(pictures.Pictures(gd), gd),
		mod(pictures.Figures(gd), gd),
		with(presentations.Module, presentations.Deps{Files: d.Files, Extract: d.Extract, Log: d.Log}),
		with(books.Module, books.Deps{Files: d.Files, Reader: d.Reader, Index: d.Index, PDF: d.PDFPages, Pictures: pics}),
		with(pages.Module, pages.Deps{Files: d.Files}),
		with(memory.Module, memory.Deps{Store: d.Memory}),
		with(formtables.Module, formtables.Deps{Tables: d.Tables, Forms: d.Forms}),
	}
}

// with is a module made from its services and listed with them (mod).
func with[D any](make func(D) tool.Module, deps D) tool.Module { return mod(make(deps), deps) }

// mod is a module with the person's areas its services reach
// (tool.Module.Reach), read from the services themselves: deps is the
// module's own Deps, and every service in it that can read or write one
// of the four areas adds that area (Reaches).
func mod(m tool.Module, deps any) tool.Module {
	m.Reach = reach(reflect.TypeOf(deps), nil)
	return m
}

// Reaches says which of the person's areas (tool.AreaMail and the rest)
// each service a module may hold can read or write as the person; a
// service that reaches none is listed with none, so a service not
// listed at all is a decision still to make (TestEveryServiceIsPlaced
// fails for it). The areas are what the service can reach, not what a
// tool uses of it: each tool answers for itself (tool.Areas).
var Reaches = map[reflect.Type][]string{
	// Files holds the person's files, and, in the same storage, their
	// notebooks: a files tool is kept out of the notebooks by the
	// person's own identity while Notes is off (files.User.Hiding), so
	// the service counts for Files alone.
	reflect.TypeFor[*filesvc.Service](): {tool.AreaFiles},
	// Pictures and the reader read files as the person.
	reflect.TypeFor[*picsvc.Service](): {tool.AreaFiles},
	reflect.TypeFor[*reader.Service](): {tool.AreaFiles},
	reflect.TypeFor[books.PDF]():       {tool.AreaFiles},
	// Pages' pictures are read from files, as the person.
	reflect.TypeFor[*pagefigures.Service](): {tool.AreaFiles},
	reflect.TypeFor[*notesvc.Service]():     {tool.AreaNotes},
	// Mail knows the person's contacts too (who is a stranger among a
	// message's recipients), and reads and writes their files (a file
	// attached from Files, an attachment saved into Files) through a
	// Files user of its own.
	reflect.TypeFor[*mailapp.Service](): {tool.AreaMail, tool.AreaFiles, tool.AreaCalendar},
	reflect.TypeFor[*pimsvc.Service]():  {tool.AreaCalendar},
	reflect.TypeFor[*sched.Service]():   {tool.AreaCalendar},
	// A person's own tables (not a space's lists) count as their files
	// (the owner, 2026-12-05): forms_tables answers for Files. The content index holds
	// their rows and leaves them out with Files off (tools/index,
	// scopeAreas).
	reflect.TypeFor[*tablessvc.Service](): {tool.AreaFiles},
	// A form's answers are rows of its maker's table, and its uploads go
	// into their files: Files, as the tables.
	reflect.TypeFor[*formsvc.Service](): {tool.AreaFiles},
	// The content index holds every area's text.
	reflect.TypeFor[*indexsvc.Service](): {tool.AreaMail, tool.AreaFiles, tool.AreaCalendar, tool.AreaNotes},
	// A space's library is files.
	reflect.TypeFor[*spacesvc.Service](): {tool.AreaFiles},
	// Signing requests are made from the person's PDFs.
	reflect.TypeFor[func() *signing.Service](): {tool.AreaFiles},
	// A card's attachments are files (attached from Files, or uploaded
	// into them).
	reflect.TypeFor[*decksvc.Service](): {tool.AreaFiles},
	// A record's PDFs are files linked to it, and an import writes them
	// into Files.
	reflect.TypeFor[*references.Service](): {tool.AreaFiles},

	// Services that hold nothing of the four areas: the people
	// directory, shares (made of files a files tool already found),
	// engines that work on bytes handed to them, the model proxy, the
	// web, the literature, the memory.
	reflect.TypeFor[*users.Service]():     nil,
	reflect.TypeFor[*shares.Service]():    nil,
	reflect.TypeFor[*extract.Extractor](): nil,
	reflect.TypeFor[*pdfops.Service]():    nil,
	reflect.TypeFor[*docpdf.Service]():    nil,
	reflect.TypeFor[*imageops.Engine]():   nil,
	reflect.TypeFor[*llm.Client]():        nil,
	reflect.TypeFor[pagepics.Sees]():      nil,
	reflect.TypeFor[*webread.Reader]():    nil,
	reflect.TypeFor[*ncbi.Service]():      nil,
	reflect.TypeFor[*preprints.Client]():  nil,
	reflect.TypeFor[memory.Store]():       nil,
	reflect.TypeFor[*slog.Logger]():       nil,
}

// reach adds the areas of every service in a Deps type (and in the
// structs it holds, as files' Sharing) to have, in the settings' order.
// A field that is plain data (an address, a number, a switch) reaches
// nothing; any other field must be a service placed in Reaches. One that
// is not stops the server at start (All runs at start): an unplaced
// service could reach an area no tool answers for.
func reach(t reflect.Type, have []string) []string {
	if t == nil || t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("copilot tools: a module's Deps must be a struct, not %v", t))
	}
	for i := range t.NumField() {
		f := t.Field(i)
		ft := f.Type
		if ft.Kind() == reflect.Struct {
			have = reach(ft, have)
			continue
		}
		areas, placed := Reaches[ft]
		if !placed {
			if plainData(ft) {
				continue
			}
			panic(fmt.Sprintf("copilot tools: %v.%s is a %v, which is not in tools.Reaches: "+
				"say which of the person's areas it reaches (or none) there", t, f.Name, ft))
		}
		for _, a := range areas {
			if !slices.Contains(have, a) {
				have = append(have, a)
			}
		}
	}
	slices.SortFunc(have, func(a, b string) int { return slices.Index(tool.AllAreas, a) - slices.Index(tool.AllAreas, b) })
	return have
}

// plainData says whether a field's type holds values, not a service:
// text, numbers, switches and durations reach nothing.
func plainData(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return true
	}
	return false
}
