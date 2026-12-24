// Package copilot is Hearth's assistant: a conversation with a model
// (through LiteLLM only) that reads the person's files, mail, calendar,
// contacts, tasks and spaces with their own permissions, cites what it
// read, and proposes actions (a draft, an event, a task, a file, a
// folder's summary) that run only when the person confirms them.
//
// How it is built:
//   - Its tools are modules (internal/copilot/tools/<area>), each tool
//     one declaration of internal/copilot/tool's Tool, all listed once in
//     internal/copilot/tools/all.go. The registry checks every declaration
//     at start (a permission check, limits, a confirmation for every
//     action), and the runner calls them: reads side by side, each under
//     its own time limit, counted and timed per tool.
//   - Every read is a tool call made as the person (tool.Person) through
//     the same services the web app uses (internal/files, pim, mailapp,
//     spaces), so the Copilot can never see more than its person: there is
//     no index of its own with a second copy of the rules. Folders
//     encrypted end to end are never read (the server could not anyway;
//     the tools refuse them by name and leave them out of results).
//   - Sources are numbered once per chat (citations.go, another app's
//     citation registry): a tool result shows "[3] Budget.xlsx", the
//     model writes [3] after what it took from there, and the web app
//     turns that into a link to the item.
//   - Actions (tool.Action) are never run by the model: the loop stores a
//     proposal and stops; the person's yes or no is a tool result, and
//     the turn goes on from there (run.go).
//   - A turn streams as it happens (reasoning, words, tool steps,
//     sources, proposals) to the caller's Emit; the whole conversation is
//     kept in Postgres, so a chat can be reopened, continued or shared.
//
// The admins' switches, default model and limits live in ai_settings
// (one row), shared with the Office editor's assistant (OfficeAssistant).
package copilot

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools"
	"hearth/internal/copilot/tools/books"
	"hearth/internal/copilot/tools/documents"
	filestool "hearth/internal/copilot/tools/files"
	"hearth/internal/db/store"
	"hearth/internal/deck"
	"hearth/internal/docpdf"
	"hearth/internal/events"
	"hearth/internal/extract"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/forms"
	"hearth/internal/imageops"
	"hearth/internal/index"
	"hearth/internal/jobs"
	"hearth/internal/llm"
	"hearth/internal/mailapp"
	"hearth/internal/ncbi"
	"hearth/internal/notes"
	"hearth/internal/pagefigures"
	"hearth/internal/pdfops"
	"hearth/internal/pictures"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
	"hearth/internal/preprints"
	"hearth/internal/reader"
	"hearth/internal/references"
	"hearth/internal/shares"
	"hearth/internal/signing"
	"hearth/internal/spaces"
	"hearth/internal/tables"
	"hearth/internal/users"
	"hearth/internal/webread"
)

// Person is who the Copilot acts for. It is declared in package tool,
// where every tool can import it; the Copilot's own API keeps naming it
// here.
type Person = tool.Person

// Deps is what the Copilot works with. Mail, Spaces, Deck, Tables and Forms may be nil (their
// tools are then not offered).
type Deps struct {
	Pool    *pgxpool.Pool
	LLM     *llm.Client
	Files   *files.Service
	PIM     *pim.Service
	Mail    *mailapp.Service
	Spaces  *spaces.Service
	Deck    *deck.Service
	Tables  *tables.Service
	Forms   *forms.Service
	Extract *extract.Extractor
	// KV carries stops to the instance running an answer (stop.go); nil
	// keeps them to this instance (tests).
	KV valkey.Client
	// Index is the content index (the search tool); nil leaves it out.
	Index *index.Service
	// Web reads pages for the web tools (nil: no web tools).
	Web *webread.Reader
	// Literature, Preprints and References serve the literature tools
	// (nil leaves each part out).
	Literature *ncbi.Service
	Preprints  *preprints.Client
	References *references.Service
	// Shares and Users let it share files as the person; nil leaves
	// sharing out.
	Shares *shares.Service
	Users  *users.Service
	// Sched, Notes, PDF and Signing serve the actions on events, note
	// pages, PDF forms and signing requests (tools.Deps says how; nil
	// leaves each out).
	Sched   *sched.Service
	Notes   *notes.Service
	PDF     *pdfops.Service
	Signing func() *signing.Service
	// Documents makes PDFs of answers (save_answer, Save as); Origin is
	// Hearth's public address, for the sources' links in a saved answer.
	Documents *docpdf.Service
	Origin    string
	// Pictures (Files' picture tools) and Images (the picture engine)
	// serve the picture tools; nil leaves the edits, PNG copies and the
	// image model's tools out.
	Pictures *pictures.Service
	Images   *imageops.Engine
	// Reader and PDFPages serve the book tools (tools.Deps); nil Reader
	// leaves them out, and a long book is then attached as far as its
	// text goes.
	Reader   *reader.Service
	PDFPages books.PDF
	// PageFigures are the pictures on PDF pages, shown to a model that
	// sees pictures beside the pages its tools read (tools/pagepics) and
	// in the chat when an answer cites one; nil leaves them out.
	PageFigures *pagefigures.Service
	// Jobs runs presentations in the "slides" lane and Hub tells the
	// person's tabs of each step (presentations.go); nil Jobs leaves
	// presentations out.
	Jobs *jobs.Runner
	Hub  *events.Hub
	// Accent is the organisation's colour (#rrggbb), the default
	// presentation theme's accent; nil: Hearth's own. Logo is the
	// organisation's logo (Theming's), on a presentation's title slide;
	// nil, or an error, when none is set.
	Accent func(ctx context.Context) string
	Logo   func(ctx context.Context) (mime string, data []byte, etag string, err error)
	// Instance is the instance's name, for the model's introduction.
	Instance func(ctx context.Context) string
	// CheckVoice refuses a speech model or voice the Reader cannot read
	// answers aloud in (reader.CheckVoice); nil: only the Reader's own
	// voice may be chosen.
	CheckVoice func(ctx context.Context, model, voice string) error
	// Apps are the apps this server has switched off (internal/appswitch):
	// a tool that works on one is not offered. nil: none are.
	Apps Apps
	Log  *slog.Logger
}

// Apps says which apps are off, and which tools go with them.
type Apps interface {
	Off(ctx context.Context, id string) bool
	Tools(ctx context.Context) []string
}

// Service is the Copilot.
type Service struct {
	apps Apps
	q    *store.Queries
	pool *pgxpool.Pool
	llm  *llm.Client
	// files and extract read attachments (attachments.go); index gives
	// a scan's recognised text (nil: none).
	files   *files.Service
	extract *extract.Extractor
	index   *index.Service
	inst    func(ctx context.Context) string
	log     *slog.Logger
	// tools are every registered tool; run calls them.
	tools *tool.Registry
	run   *tool.Runner
	// stops are the runs this instance is running (stop.go).
	stops *stopper
	// docs saves answers as files (answers.go).
	docs documents.Deps
	// now is the clock (tests set it).
	now func() time.Time
	// kv keeps presentations' live state, jobs makes them, hub tells the
	// person's tabs (presentations.go).
	kv   valkey.Client
	jobs *jobs.Runner
	// mail and users serve the replies drafted as mail arrives (drafts.go).
	mail  *mailapp.Service
	users *users.Service
	hub   *events.Hub
	// accentOf and logoOf are the organisation's colour and logo
	// (Deps.Accent, Deps.Logo); images the picture engine, which scales
	// and draws a presentation's pictures (art.go).
	accentOf func(ctx context.Context) string
	logoOf   func(ctx context.Context) (string, []byte, string, error)
	images   *imageops.Engine
	// checkVoice checks a person's voice for answers (Deps.CheckVoice).
	checkVoice func(ctx context.Context, model, voice string) error
	// reader and pdfPages serve books attached to a question (books.go).
	reader   *reader.Service
	pdfPages books.PDF
	// pageFigures are the pictures on PDF pages (Deps.PageFigures).
	pageFigures *pagefigures.Service
	// logo is the logo as last scaled for a presentation (art.go).
	logoMu sync.Mutex
	logo   logoCache
	// later counts the work a turn left running after it ended (the
	// title checks, retitle.go); tests wait on it.
	later sync.WaitGroup
	// folders are the people whose Copilot folder is known to be there
	// (folder.go), by id.
	folders sync.Map
}

// New builds the Copilot. Without a model proxy (LLM nil) it is off and
// says so. A tool whose declaration is incomplete (no permission check,
// no time limit, an action without its confirmation) is a mistake in
// Hearth itself: New panics with every problem listed, so such a build
// never starts (and its tests fail first: internal/copilot/tools).
func New(d Deps) *Service {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{Files: d.Files, Extract: d.Extract, PIM: d.PIM, Mail: d.Mail, Spaces: d.Spaces, Deck: d.Deck,
		Index: d.Index, Shares: d.Shares, Users: d.Users, LLM: d.LLM, Web: d.Web,
		Literature: d.Literature, Preprints: d.Preprints, References: d.References,
		Sched: d.Sched, Notes: d.Notes, PDF: d.PDF, Signing: d.Signing, Documents: d.Documents, Origin: d.Origin, Pictures: d.Pictures, Images: d.Images,
		Reader: d.Reader, PDFPages: d.PDFPages, PageFigures: d.PageFigures, Tables: d.Tables, Forms: d.Forms, Memory: memoryStore{q: store.New(d.Pool)}, Log: d.Log})...)
	if err != nil {
		panic("copilot: " + err.Error())
	}
	s := &Service{apps: d.Apps, q: store.New(d.Pool), pool: d.Pool, llm: d.LLM, files: d.Files, extract: d.Extract, index: d.Index, inst: d.Instance, log: d.Log,
		tools: reg, run: tool.NewRunner(tool.Slots, d.Log), stops: newStopper(d.KV, d.Log), now: time.Now,
		docs: documents.Deps{Files: d.Files, PDF: d.Documents, Origin: d.Origin}, kv: d.KV, jobs: d.Jobs, hub: d.Hub, accentOf: d.Accent,
		logoOf: d.Logo, images: d.Images, checkVoice: d.CheckVoice,
		reader: d.Reader, pdfPages: d.PDFPages, pageFigures: d.PageFigures, mail: d.Mail, users: d.Users}
	if s.inst == nil {
		s.inst = func(context.Context) string { return "Hearth" }
	}
	if d.Files != nil {
		// The Copilot folder stays where it is, whichever door asks
		// (folder.go).
		d.Files.AddKeeper(strings.TrimPrefix(filestool.DeliverFolder, "/"), filestool.Keeper(d.Files))
	}
	return s
}

// Wait returns once the work turns left running has ended (the title
// checks, retitle.go, each bounded by titleTimeout): the app waits before
// it closes the database.
func (s *Service) Wait() { s.later.Wait() }

// Refusals.
var (
	ErrOff        = fault.New(503, "copilot_off", "The Copilot is not set up on this server")
	ErrDisabled   = fault.New(403, "copilot_disabled", "The Copilot is switched off on this server")
	ErrBusy       = fault.Conflict("copilot_busy", "This chat is still answering; wait for it to finish")
	ErrNoChat     = fault.New(404, "not_found", "No such chat")
	ErrNoAction   = fault.New(404, "not_found", "No such action waiting for you")
	errModel      = fault.Invalid("bad_model", "That model is not offered")
	errModels     = fault.New(502, "models_unreachable", "The list of models could not be fetched")
	errSearchTool = fault.Invalid("bad_search_tool", "That search tool is not offered by the model proxy")
	errImageModel = fault.Invalid("bad_image_model", "That is not an image model the model proxy offers")
	errVoicePair  = fault.Invalid("bad_voice", "Choose a speech model and one of its voices, or the Reader's voice")
)
