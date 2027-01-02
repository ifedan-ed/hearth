// Package tool is what a Copilot tool is, the registry that holds them
// and the runner that calls them (docs/copilot-v2.md, C2).
//
// Every tool is a value of one type, declared once in its module's
// package (internal/copilot/tools/<area>) and listed once in
// internal/copilot/tools/all.go. The declaration carries everything the
// Copilot needs to know about it, so nothing about a tool is spread over
// the loop, the prompt or the web app:
//
//   - for the model: its name, description and the JSON Schema of its
//     arguments;
//   - for the person: a short title, the line shown while it runs, and,
//     for a tool that changes something, what the confirmation shows;
//   - for safety: what it reads or changes and the permission check that
//     runs as the person (Access), which the registry refuses to register
//     without; the source kinds it may cite;
//   - for speed: whether it may run beside others, its time limit and the
//     most text it may hand the model.
//
// Why one type and not an interface per tool: a tool is data plus two
// functions, and the registry checks the data before the server starts
// (Validate), so a tool that forgets its permission check, its time
// limit or its confirmation never reaches a person; an interface would
// leave those checks to each implementation.
package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/mailapp"
	"hearth/internal/pim"
	"hearth/internal/spaces"
)

// Kind says whether a tool only reads or changes something.
type Kind int

const (
	// Read tools look and change nothing; they run as soon as the model
	// asks.
	Read Kind = iota
	// Action tools change something (or read a lot at once, as a
	// folder's summary): the model's call becomes a proposal the person
	// sees in full, and the tool runs only after their yes.
	Action
)

func (k Kind) String() string {
	if k == Action {
		return "action"
	}
	return "read"
}

// Person is who the Copilot acts for, as each service knows them. It is
// built from the signed-in principal (internal/httpapi) and nothing
// else, so every tool call carries the person's own rights: a tool never
// holds an identity of its own.
type Person struct {
	ID       int64
	Username string
	Name     string
	// Zone is their time zone (nil: UTC; Location gives it).
	Zone   *time.Location
	Files  files.User
	PIM    pim.User
	Mail   mailapp.User
	Spaces spaces.Actor
}

// Location is the person's time zone, UTC when they set none.
func (p Person) Location() *time.Location {
	if p.Zone == nil {
		return time.UTC
	}
	return p.Zone
}

// Access is what a tool touches and how the person's rights are applied.
// Every tool declares it; the registry refuses one without (Validate).
type Access struct {
	// Area is the Hearth module whose own service the tool goes through
	// ("files", "mail", "pim", "spaces"): the tool never reads a table or
	// a store directly, so the service's permission checks are the ones
	// the web app uses.
	Area string
	// Check names the check that service makes as the person, in words
	// a reviewer can verify against the service ("files.Service as the
	// person: read on each item; end-to-end folders refused").
	Check string
}

// Sources numbers what a result cites, once per chat (the Copilot's
// citation registry implements it): the model writes "[3]" and the web
// app links it to the item.
type Sources interface {
	Number(ctx context.Context, kind, ref, title, link, detail string) (int, error)
}

// Picture is one the Copilot made in a chat: a figure (draw_figure, an
// SVG for light pages and one for dark) or a picture from the image model
// (generate_image, edit_image). It is kept with the chat, never in Files,
// until the person confirms a save; the chat shows it by Key.
type Picture struct {
	ID  int64
	Key string
	// Kind is PictureFigure or PictureGenerated.
	Kind   string
	Mime   string
	Width  int
	Height int
	// Data is the picture (a figure's light version); Dark a figure's
	// dark version. Get fills both; Keep's answer leaves them out.
	Data, Dark []byte
	Title      string
	// File and FileETag: the file and version an edited picture was made
	// from (0: none), so a save as its new version is written only over
	// that version.
	File     int64
	FileETag string
}

// Kinds of Picture.
const (
	PictureFigure    = "figure"
	PictureGenerated = "generated"
)

// Pictures keeps the pictures a chat's tools make, for its person (the
// Copilot implements it per chat, as it does Sources): Keep stores one
// and gives back its id and key, Get is one of this chat's by id (a
// *fault.Error the model is told when there is none).
type Pictures interface {
	Keep(ctx context.Context, p Picture) (Picture, error)
	Get(ctx context.Context, id int64) (Picture, error)
}

// Page is an HTML page the Copilot made in a chat (make_page, edit_page):
// a quiz, a calculator, a simulation. It is kept with the chat, never in
// Files before the person saves it, and shown only in a sandboxed frame
// (no network, an origin of its own). From is the page an edit was made
// from (0: none).
type Page struct {
	ID    int64
	Key   string
	Title string
	// HTML is the whole document; Keep's answer leaves it out.
	HTML string
	From int64
	// File and FileETag: the file it was delivered as and the version
	// written (0: none, the person keeps the Copilot out of Files).
	File     int64
	FileETag string
}

// Pages keeps the pages a chat's tools make, for its person, as Pictures
// keeps pictures: Keep stores one (an edit is a new page) and Get is one
// of this chat's by id.
type Pages interface {
	Keep(ctx context.Context, p Page) (Page, error)
	Get(ctx context.Context, id int64) (Page, error)
	// Delivered records the file a page was written to.
	Delivered(ctx context.Context, id, file int64, etag string) error
}

// Presentations starts presentations in a chat (the Copilot implements it
// per chat, as it does Pictures): Start keeps the request with the chat,
// starts the job that makes the presentation, and gives back its key.
// The presentation is the chat's until the person saves it.
//
// Revise makes one change asked for in the chat to a made presentation of
// the chat, and says what it now is.
type Presentations interface {
	Start(ctx context.Context, r PresentationRequest) (PresentationStarted, error)
	Revise(ctx context.Context, r PresentationChange) (PresentationRevised, error)
}

// PresentationChange is one change asked for: Action "redo", "add",
// "remove", "picture" or "outline" (no change: what it is now), about
// slide Slide (an added slide goes after it), with the person's Request.
// A picture change makes a picture from Prompt (Modify: the slide's own
// picture changed as Prompt says) or puts the person's File on the slide.
type PresentationChange struct {
	Key     string
	Action  string
	Slide   int
	Request string
	Prompt  string
	Modify  bool
	File    *PresentationPicture
}

// PresentationRevised is a presentation after a change: its key and its
// slides, numbered, for the model.
type PresentationRevised struct {
	Key     string
	Outline string
}

// PresentationStarted is a presentation begun: its key, and the person's
// pictures that could not be read as pictures (left out, named so the
// model can say so).
type PresentationStarted struct {
	Key     string
	Skipped []string
}

// PresentationRequest is what a presentation is to be made from: the
// person's request in their words, and the material read as them.
type PresentationRequest struct {
	Subject string
	Notes   string
	// Slides is the number of slides (a report's sections) the person
	// named (0: none named, about ten slides or six sections are made).
	Slides int
	Theme  string
	// Kind is what is made: "" a presentation, "report" a Word report
	// (make_report), "infographic" a poster (make_infographic), whose
	// Style and Orientation are the poster's ("" the defaults).
	Kind               string
	Style, Orientation string
	// Answer is the chat's last answer, when the presentation is made
	// from it ("make slides of this"); its [n] are among Material.
	Answer   string
	Material []Material
	// Pictures are the person's pictures the slides may show, already
	// checked as theirs (read on each, none in an end-to-end folder).
	Pictures []PresentationPicture
}

// PresentationPicture is one picture of the person's a presentation may
// show: its name and folder (what the outline chooses it by) and how to
// read its bytes as the person (Start reads and scales it).
type PresentationPicture struct {
	Name, Folder string
	Open         func(ctx context.Context) (io.ReadCloser, error)
}

// Material is one numbered source of a presentation: its number in the
// chat, what it is and where it opens, and the text the model reads.
type Material struct {
	Number int
	Title  string
	Detail string
	Link   string
	Text   string
}

// Call is one call of a tool, for one person in one chat.
type Call struct {
	Person Person
	Args   Args
	// Model is the chat model answering this turn (tools that show the
	// model pictures ask whether it sees them).
	Model string
	// Pictures keeps and finds the pictures of this chat (nil where a
	// call has no chat, as in some tests).
	Pictures Pictures
	// Pages keeps and finds the HTML pages of this chat (nil where a call
	// has no chat).
	Pages Pages
	// Presentations starts presentations in this chat (nil where a call
	// has no chat).
	Presentations Presentations
	// Settings are the deployment's Copilot settings a tool may need
	// (Tool.Setting: the web search tool's name), as the turn read them
	// with its other settings; nil when there are none.
	Settings map[string]string
	// Sources numbers the sources the result cites. The runner hands
	// the tool a guarded one: kinds the tool did not declare in Cites are
	// refused, and a call the runner gave up on (its time ran out) can
	// number nothing more.
	Sources Sources
	// Chat is the conversation the call is part of, for a tool that
	// works on the chat itself (save_answer); nil outside a chat.
	Chat Chat
	// Confirmed: the person pressed Confirm on this call's card, and the
	// runner is making the proposal again before the run (Runner.Act).
	// The arguments are then the ones the first proposal wrote back and
	// the card showed, so a tool that settles where a new file goes
	// (tools/files Settle) uses the place in them as the person's own
	// choice. Set by the runner only, never from anything a model sends.
	Confirmed bool
	// Origin is where the turn's text came from (origin.go): the
	// addresses the person wrote or a web search listed, and whether the
	// turn has read anything but the person's own words. A tool with a
	// Hold decides by it; nil where a call has no chat, which holds.
	Origin *Origin
	// Open is the book the question is about without naming it: the file
	// the person has open where they asked (the reader or the PDF
	// workspace beside the Copilot's panel), else the one book attached
	// to the question; nil when none. The book tools work on it when the
	// model names no other.
	Open *OpenFile
}

// OpenFile is a file the person has open in an app as they ask.
type OpenFile struct {
	// ID is the file's id in Files.
	ID int64
	// In is the app it is open in: "reader" or "pdf" (the PDF
	// workspace), so a citation opens the page where they read it.
	In string
}

// Chat is what a tool may know of the conversation it runs in.
type Chat interface {
	// Answer is the last answer written before the question being
	// answered now, with the sources it cites ("save that as a PDF").
	// ok is false when there is none yet.
	Answer(ctx context.Context) (a Answer, ok bool, err error)
}

// Answer is an answer of the Copilot's as written, and the numbered
// sources its text cites ([3]), in their numbers' order.
type Answer struct {
	Text    string
	Sources []Cited
}

// Cited is one numbered source of an answer: the number its text uses,
// what it is and where it opens (an address in Hearth, or on the web).
type Cited struct {
	N      int
	Title  string
	Link   string
	Detail string
}

// Result is what a tool gives back.
type Result struct {
	// Text is what the model reads (clipped to the tool's MaxResult).
	Text string
	// Note is the step's outcome as the person sees it ("3 found").
	Note string
	// Link is where an action's result opens (the new event, the draft).
	Link string
	// View is data for the tool's own view in the chat
	// (web/src/screens/copilot/views), marshalled to JSON and stored with
	// the result; nil for a tool drawn as a plain step line. At most
	// MaxView bytes.
	View any
	// Pictures are files (by id) shown to the model as pictures after the
	// step's results (view_picture). They are stored as references with
	// the result and read again, as the person, each time the branch is
	// sent, so no picture data is kept in the chat; a model that does not
	// see pictures never gets them.
	Pictures []int64
	// PagePictures are pictures on a PDF's pages shown to the model after
	// the step's results (read_pages, read_file on a PDF): stored as
	// references with the result and prepared again (from what
	// internal/pagefigures keeps) each time the branch is sent, as the
	// person, so no picture data is kept in the chat either.
	PagePictures []PagePicture
}

// PagePicture is picture N (from 1) of page Page of the PDF File, as
// internal/pagefigures numbers a page's figures.
type PagePicture struct {
	File    int64
	Page, N int
}

// Ref is the picture as stored with a result: "file:page:n".
func (p PagePicture) Ref() string {
	return strconv.FormatInt(p.File, 10) + ":" + strconv.Itoa(p.Page) + ":" + strconv.Itoa(p.N)
}

// ParsePagePicture reads a stored Ref; ok is false for anything else.
func ParsePagePicture(s string) (p PagePicture, ok bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return p, false
	}
	f, err1 := strconv.ParseInt(parts[0], 10, 64)
	pg, err2 := strconv.Atoi(parts[1])
	n, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || f <= 0 || pg < 1 || n < 1 {
		return p, false
	}
	return PagePicture{File: f, Page: pg, N: n}, true
}

// Proposal is what the person is asked to confirm: a one-line summary
// and every field that will be used, exactly as it will be used.
type Proposal struct {
	Summary string        `json:"summary"`
	Fields  []ActionField `json:"fields"`
}

// ActionField is one line of a proposal.
type ActionField struct {
	Label string `json:"label"`
	Value string `json:"value"`
	// Markdown: the value is a document's Markdown text, which the card
	// draws formatted and clipped to a few lines; other values are shown
	// as written. Set from the tool's MarkdownFields when the card is
	// shown (MarkFields), so cards kept from before are drawn the same.
	Markdown bool `json:"markdown,omitempty"`
	// Picture: the value is an SVG drawing already cleaned by svgsafe
	// (no scripts, no outside references), which the card draws as a
	// picture (an <img>, the apps' isolated web view), never as text.
	// Set from the tool's PictureFields as Markdown is.
	Picture bool `json:"picture,omitempty"`
}

// MarkFields marks the fields an action's tool declares as Markdown
// (Tool.MarkdownFields) or as a drawing (Tool.PictureFields); a nil
// tool marks none.
func MarkFields(t *Tool, fs []ActionField) {
	if t == nil {
		return
	}
	for i := range fs {
		fs[i].Markdown = fs[i].Markdown || slices.Contains(t.MarkdownFields, fs[i].Label)
		fs[i].Picture = fs[i].Picture || slices.Contains(t.PictureFields, fs[i].Label)
	}
}

// Tool is one thing the model may ask for. See the package comment for
// why it is shaped this way; Validate says which fields are required.
type Tool struct {
	// Name is what the model calls (lower case, digits and _, at most 64
	// characters: the limit providers put on function names).
	Name string
	// Title is its name for people (the admins' limits, the chat's tool
	// menu): "Search files".
	Title string
	// Description tells the model what it does and returns.
	Description string
	// Params is the JSON Schema (an object) of its arguments.
	Params string
	Kind   Kind
	Access Access
	// Areas says how the tool stands to each of the person's areas
	// (mail, files, calendar, notes) that its module's services can
	// reach: Whole, Part or Never (areas.go). The registry refuses a
	// tool that leaves one of them out.
	Areas Areas
	// Cites are the source kinds its results number (ChatSource.Kind:
	// "file", "mail", ...); empty for a tool that cites nothing.
	Cites []string
	// Parallel: it may run beside other tools of the same step. A tool
	// that must not (one that changes what the others read) runs alone,
	// after them.
	Parallel bool
	// Timeout bounds one call. When it passes, the model is told the tool
	// took too long and the answer goes on without it.
	Timeout time.Duration
	// MaxResult bounds the text the model reads from one call, in
	// characters; longer text is cut and says so.
	MaxResult int
	// Needs says whether the tool can be offered now (mail tools need a
	// mail service); nil means always. It is asked once per turn, so it
	// must be cheap.
	Needs func() bool
	// Setting, when set, names an admin setting (Administration,
	// Copilot) that must be filled for the tool to be offered: "off" is
	// an empty setting, never a guessed default. Its value reaches Run in
	// c.Settings, from the statement a turn reads its settings with, so
	// it costs nothing before the first word.
	Setting string
	// MarkdownFields, on an action, are the labels of its proposal's
	// fields that hold a document's Markdown text ("Text"), drawn
	// formatted on the card (ActionField.Markdown).
	MarkdownFields []string
	// PictureFields, on an action, are the labels of its proposal's
	// fields that hold an SVG drawing cleaned by svgsafe ("Drawing"),
	// drawn as a picture on the card (ActionField.Picture).
	PictureFields []string
	// Redraw, on an action, draws a kept card's fields again from the
	// arguments kept with it, for a card kept before the tool drew its
	// fields as it does now (create_file's SVG was once shown as its
	// text). It returns the fields unchanged when they are current, and
	// must not fail: the arguments are the model's. Nil keeps every card
	// as stored.
	Redraw func(a Args, fs []ActionField) []ActionField
	// Label is the step as the person sees it while it runs ("Searching
	// files for budget"). It must not fail: arguments are the model's.
	Label func(a Args) string
	// DidOne and DidMany are what the step did, for the chat's one line
	// over an answer's activity (did.go), set only where the title does
	// not make them: "read a book's contents", "read # books' contents".
	// Quiet leaves the tool out of that line (housekeeping the person
	// asked nothing about, such as loading more tools); its steps are
	// still in the full list.
	DidOne, DidMany string
	Quiet           bool
	// Fixed: its result is Hearth's own fixed words (the names of the
	// tools loaded, a guide, "the memory now reads as you gave it"),
	// never text from a file, a message, a page or a model. A turn that
	// has called only such tools has read nothing but the person's own
	// messages (Origin.Outside); any other tool's result counts as
	// outside text, so a new tool is on the careful side unless it says
	// otherwise here.
	Fixed bool
	// Hold, on a read tool whose call can carry text out of Hearth (a
	// page read at an address) or keep it for later chats (the memory),
	// says whether this call must wait for the person's Confirm, and
	// what the card shows: exactly what will be used. It decides from
	// the call's arguments and c.Origin alone and must not fail; held
	// false, the call runs at once like any read. It is asked when the
	// model calls, never again: once confirmed, the stored arguments run
	// as the person saw them. Actions have none (they always confirm).
	Hold func(c *Call) (p Proposal, held bool)
	// Propose, on an action, checks the arguments as the person, may
	// complete them (the default calendar) and says what will be done. It
	// runs when the model asks and again just before the confirmed run,
	// since rights and data may have changed meanwhile. Read tools have
	// none.
	Propose func(ctx context.Context, c *Call) (Proposal, error)
	// Run does the read, or the action once confirmed. A *fault.Error is
	// told to the model as the reason ("Could not: ..."); any other error
	// is the server failing.
	Run func(ctx context.Context, c *Call) (Result, error)
}

// Bounds a tool's declaration must keep: three minutes is the longest a
// step line may spin (a folder's summary reads twenty files), 200 000
// characters about the most any model here reads well in one result, and
// a view's data (a figure, a list of papers) stays under 64 KB so a long
// chat still opens quickly.
const (
	MaxTimeout    = 3 * time.Minute
	MaxResultCap  = 200_000
	MaxView       = 64 << 10
	maxNameLength = 64
)

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Validate says what is missing or wrong in a tool's declaration. The
// registry runs it on every tool, so the server does not start (and the
// build's tests fail) with a tool that lacks its permission check, its
// limits or its confirmation.
func (t *Tool) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !nameRe.MatchString(t.Name) || len(t.Name) > maxNameLength {
		bad("name %q: lower case letters, digits and _, starting with a letter, at most %d characters", t.Name, maxNameLength)
	}
	if strings.TrimSpace(t.Title) == "" {
		bad("no title")
	}
	if strings.TrimSpace(t.Description) == "" {
		bad("no description")
	}
	var schema struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(t.Params), &schema); err != nil || schema.Type != "object" {
		bad("params: not a JSON Schema object")
	}
	if strings.TrimSpace(t.Access.Area) == "" || strings.TrimSpace(t.Access.Check) == "" {
		bad("no permission check declared (Access.Area and Access.Check)")
	}
	if t.Timeout <= 0 || t.Timeout > MaxTimeout {
		bad("timeout %v: between 0 and %v", t.Timeout, MaxTimeout)
	}
	if t.MaxResult <= 0 || t.MaxResult > MaxResultCap {
		bad("max result %d: between 1 and %d characters", t.MaxResult, MaxResultCap)
	}
	if t.Label == nil {
		bad("no label")
	}
	if t.Run == nil {
		bad("no run")
	}
	switch t.Kind {
	case Read:
		if t.Propose != nil {
			bad("a read tool has no confirmation (Propose)")
		}
	case Action:
		if t.Propose == nil {
			bad("an action needs its confirmation (Propose)")
		}
		if t.Hold != nil {
			bad("an action always confirms: Hold is for read tools")
		}
		if t.Fixed {
			bad("an action's result is not fixed words (Fixed)")
		}
	default:
		bad("kind %d", t.Kind)
	}
	for _, k := range t.Cites {
		if strings.TrimSpace(k) == "" {
			bad("an empty source kind in Cites")
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("tool %q: %w", t.Name, errors.Join(errs...))
}

// Refuse is a refusal of the model's arguments, told back to it so it
// can correct them.
func Refuse(msg string) error { return fault.Invalid("bad_arguments", msg) }

// Partly is err of a tool that had done something before it failed: a
// refusal keeps saying what was done (done: "the form is made, but its
// questions are not saved"), since Refusal gives only the refusal's own
// words.
func Partly(done string, err error) error {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return Refuse(done + ": " + f.Message)
	}
	return fmt.Errorf("%s: %w", done, err)
}

// Refusal is the text the model reads for a call that could not be done
// for a reason it can explain (no permission, not found, encrypted),
// never an internal error's detail; ok is false for any other error.
func Refusal(err error) (string, bool) {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return "Could not: " + f.Message, true
	}
	return "", false
}

// PageRule goes before a file's pages that have numbers of their own: a
// page's number opens the file there, the file's own at its start.
const PageRule = "Cite a fact by the number in front of the page or passage it is from: it opens there. " +
	"The file's own number is only for what is about the file as a whole, such as its editor or edition."
