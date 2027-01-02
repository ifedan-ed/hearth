// Package deck is Hearth's Deck: boards of
// stacks (columns) of cards, each card with a description in Markdown,
// labels, assignees, a due date, attachments from Files, comments with
// mentions and its history; boards shared with people, groups and teams
// with Deck's rights (edit, share, manage); boards in Deck's JSON format
// in and out.
//
// Access is decided in one place: Authorize turns "this person, this
// board (or stack, card, label, comment, attachment)" into a Grant or a
// refusal, and the API's access middleware calls it before any handler
// runs, so every method here that takes a Grant has been allowed already.
// The few checks that cannot be read from the path (a card moved to
// another board) call Authorize again for the second board.
//
// Order: stacks and cards carry a float position; a move takes the row
// lock of the stack (or board) it changes and writes one row, placing the
// card halfway between its new neighbours. When the gap runs out the
// stack is renumbered in one statement (decisions.md, "how Deck is
// built").
//
// Every change is told at once to every open tab of the board's members
// through the one event stream (internal/events, type "deck"), carrying
// what changed, so tabs patch what they show without asking again.
package deck

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
)

// Refusals Deck gives.
var (
	ErrNotFound   = fault.NotFound
	ErrForbidden  = fault.New(403, "deck_forbidden", "You may not do that on this board")
	ErrArchived   = fault.New(403, "board_archived", "This board is archived; unarchive it to change it")
	ErrChanged    = fault.Conflict("changed", "The board changed meanwhile; it has been reloaded")
	ErrBadColor   = fault.Invalid("bad_color", "A colour is six hex digits")
	ErrBadTitle   = fault.Invalid("bad_title", "Give it a title")
	ErrDescribed  = fault.Conflict("changed", "The description was changed meanwhile")
	ErrNotMember  = fault.Invalid("not_member", "Only people who can see the board can be assigned")
	ErrNotAuthor  = fault.New(403, "not_author", "Only its author can change a comment")
	ErrGone       = fault.New(410, "gone", "The file is no longer there")
	ErrStackGone  = fault.Invalid("stack_deleted", "Restore its stack first")
	ErrNoSubject  = fault.Invalid("no_subject", "No such person, group or team")
	ErrOwnerShare = fault.Invalid("owner", "The board's owner always has it")
	ErrBadStart   = fault.Invalid("bad_start", "The start is after the due date")
	ErrNotPicture = fault.Invalid("not_picture", "Only a picture attached to this card can be its cover")
	ErrSelfLink   = fault.Invalid("self_link", "A card cannot be linked to itself")
)

// fault403 is a refusal with its own reason.
func fault403(msg string) error { return fault.New(403, "deck_forbidden", msg) }

// Need is the right an operation needs on its board.
type Need int

// The rights, each including reading.
const (
	NeedRead Need = iota + 1
	NeedEdit
	NeedShare
	NeedManage
)

// Perm is what a person may do on a board. The owner has every right.
type Perm struct {
	Edit   bool `json:"edit"`
	Share  bool `json:"share"`
	Manage bool `json:"manage"`
	// Owner: the board is theirs (only the owner's board can never be
	// left).
	Owner bool `json:"owner"`
}

func (p Perm) has(n Need) bool {
	switch n {
	case NeedRead:
		return true
	case NeedEdit:
		return p.Edit
	case NeedShare:
		return p.Share
	case NeedManage:
		return p.Manage
	}
	return false
}

// Grant is a person's allowed access to one board, as Authorize found it.
type Grant struct {
	Board    int64
	Perm     Perm
	Archived bool
}

// Actor is who acts: the signed-in person.
type Actor struct {
	ID       int64
	Username string
	Name     string
	Guest    bool
}

func (a Actor) files() files.User { return files.User{ID: a.ID, Username: a.Username, Guest: a.Guest} }

// Person is someone as Deck shows them.
type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Username is filled in for a board's people (a comment's @mention
	// writes it).
	Username string `json:"username,omitempty"`
}

// Subject is a person, group or team a board is shared with or a card is
// assigned to.
type Subject struct {
	Kind string `json:"kind" enum:"user,group,team"`
	ID   int64  `json:"id"`
	Name string `json:"name,omitempty" doc:"Filled in by the server"`
}

// Board is one board as the navigation lists it.
type Board struct {
	ID        int64      `json:"id"`
	Title     string     `json:"title"`
	Color     string     `json:"color"`
	Archived  bool       `json:"archived"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
	Owner     Person     `json:"owner"`
	Perm      Perm       `json:"perm"`
	// Shared: shared with anyone (the navigation marks it).
	Shared    bool      `json:"shared"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Stack is a column.
type Stack struct {
	ID       int64   `json:"id"`
	BoardID  int64   `json:"boardId"`
	Title    string  `json:"title"`
	Position float64 `json:"position"`
}

// Label is a board's tag.
type Label struct {
	ID      int64  `json:"id"`
	BoardID int64  `json:"boardId"`
	Title   string `json:"title"`
	Color   string `json:"color"`
}

// Card is one card with what its tile shows; the description comes too,
// so the details open without a request.
type Card struct {
	ID          int64   `json:"id"`
	BoardID     int64   `json:"boardId"`
	StackID     int64   `json:"stackId"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Position    float64 `json:"position"`
	OwnerID     int64   `json:"ownerId,omitempty"`
	// StartAt: when the work starts; the tile and Calendar show the span
	// from it to DueAt.
	StartAt     *time.Time `json:"startAt,omitempty"`
	DueAt       *time.Time `json:"dueAt,omitempty"`
	DoneAt      *time.Time `json:"doneAt,omitempty"`
	Archived    bool       `json:"archived"`
	Labels      []int64    `json:"labels"`
	Assignees   []Subject  `json:"assignees"`
	Comments    int64      `json:"comments"`
	Attachments int64      `json:"attachments"`
	// Cover: the attachment (a picture) the tile shows on top; its
	// thumbnail is /deck/attachments/{cover}/preview.
	Cover int64 `json:"cover,omitempty"`
	// Links counts the live cards this one is linked to, on any board.
	Links     int64     `json:"links"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// Version counts changes; a tab keeps the newest it has seen.
	Version int64 `json:"version"`
}

// ACL is one sharing entry of a board.
type ACL struct {
	ID      int64   `json:"id"`
	Subject Subject `json:"subject"`
	Edit    bool    `json:"edit"`
	Share   bool    `json:"share"`
	Manage  bool    `json:"manage"`
}

// Service is Deck.
type Service struct {
	pool  *pgxpool.Pool
	q     *store.Queries
	files *files.Service
	hub   *events.Hub
	notes *notifications.Service
	jobs  *jobs.Runner
	log   *slog.Logger
	// now is the clock (tests set it).
	now func() time.Time
}

// Deps is what Deck is built on. Hub, Notes and Jobs may be nil in
// command-line tools (nothing is then told or scheduled).
type Deps struct {
	Pool  *pgxpool.Pool
	Files *files.Service
	Hub   *events.Hub
	Notes *notifications.Service
	Jobs  *jobs.Runner
	Log   *slog.Logger
}

// New makes Deck. Register its jobs with RegisterJobs before the runner
// starts.
func New(d Deps) *Service {
	return &Service{pool: d.Pool, q: store.New(d.Pool), files: d.Files, hub: d.Hub, notes: d.Notes, jobs: d.Jobs, log: d.Log, now: time.Now}
}

// tx runs fn in one transaction.
func (s *Service) tx(ctx context.Context, fn func(q *store.Queries) error) error {
	return db.InTx(ctx, s.pool, fn)
}
