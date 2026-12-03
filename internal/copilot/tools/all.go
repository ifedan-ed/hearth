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
	"log/slog"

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
	"hearth/internal/copilot/tools/pages"
	"hearth/internal/copilot/tools/pdf"
	"hearth/internal/copilot/tools/pictures"
	"hearth/internal/copilot/tools/pim"
	"hearth/internal/copilot/tools/presentations"
	"hearth/internal/copilot/tools/spaces"
	"hearth/internal/copilot/tools/web"
	decksvc "hearth/internal/deck"
	"hearth/internal/docpdf"
	"hearth/internal/extract"
	filesvc "hearth/internal/files"
	"hearth/internal/imageops"
	indexsvc "hearth/internal/index"
	"hearth/internal/llm"
	"hearth/internal/mailapp"
	"hearth/internal/ncbi"
	notesvc "hearth/internal/notes"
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
	// Memory keeps the Copilot's memory of each person (update_memory);
	// nil leaves it out.
	Memory memory.Store
	Log    *slog.Logger
}

// All are the modules, one line each. Those offered on demand
// (tool.OnDemand) come after the ones always offered: a turn's tool
// list is always-offered first, so loading a group adds to its end and
// the start providers cache stays the same.
func All(d Deps) []tool.Module {
	fd := files.Deps{Files: d.Files, Extract: d.Extract, Sharing: files.Sharing{Shares: d.Shares, Users: d.Users}, Log: d.Log}
	md := mail.Deps{Mail: d.Mail, Files: d.Files}
	pd := pim.Deps{PIM: d.PIM, Sched: d.Sched}
	gd := pictures.Deps{Files: d.Files, Pictures: d.Pictures, Engine: d.Images, LLM: d.LLM}
	return []tool.Module{
		files.Module(fd),
		mail.Module(md),
		pim.Module(pd),
		spaces.Module(spaces.Deps{Spaces: d.Spaces}),
		deck.Module(deck.Deps{Deck: d.Deck}),
		index.Module(index.Deps{Index: d.Index}),
		mail.Actions(md),
		files.Actions(fd),
		web.Module(web.Deps{LLM: d.LLM, Reader: d.Web}),
		literature.Module(literature.Deps{NCBI: d.Literature, Preprints: d.Preprints, References: d.References}),
		pim.Actions(pd),
		notes.Actions(notes.Deps{Notes: d.Notes, Files: d.Files}),
		pdf.Module(pdf.Deps{PDF: d.PDF, Files: d.Files, Signing: d.Signing, Users: d.Users}),
		spaces.Actions(spaces.Deps{Spaces: d.Spaces}),
		deck.Actions(deck.Deps{Deck: d.Deck}),
		documents.Module(documents.Deps{Files: d.Files, PDF: d.Documents, Origin: d.Origin}),
		pictures.Pictures(gd),
		pictures.Figures(gd),
		presentations.Module(presentations.Deps{Files: d.Files, Extract: d.Extract}),
		books.Module(books.Deps{Files: d.Files, Reader: d.Reader, Index: d.Index, PDF: d.PDFPages}),
		pages.Module(pages.Deps{Files: d.Files}),
		memory.Module(memory.Deps{Store: d.Memory}),
	}
}
