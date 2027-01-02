// Package tables is Hearth's one rows engine (phase 8a, docs/plans/
// phase-8a.md section 2): tables of typed columns, rows kept as JSON under
// the columns' keys, views (filters in groups of "all" or "any", sorts,
// grouping, shown columns; everyone's or one's own), windows of rows
// turned into SQL here, a version per change, and the formulas of
// calculated columns (internal/tables/cols).
//
// A table belongs to a space (a space's list: Spaces decides who reaches it,
// and adds content approval, item permissions and alerts through Hooks) or
// to a person (its own acl scope; the Tables app). Every operation is
// given an Open, which finds the table and what the person may do in it
// inside the operation's own transaction, so the engine never knows which
// of the two it serves and the rules of each stay in one place.
package tables

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// Actor is who is asking. ID 0 is nobody signed in: a stranger
// answering a form through its public link (internal/forms), whose rows
// are made by nobody.
type Actor struct {
	ID    int64
	Name  string
	Guest bool
}

// ref is the actor as a row's maker or changer: nil for nobody.
func (a Actor) ref() *int64 {
	if a.ID == 0 {
		return nil
	}
	id := a.ID
	return &id
}

// Access is what one person may do in one table, as its home decides.
type Access struct {
	Actor Actor
	// Level is the level on the table itself.
	Level acl.Level
	// RowLevel is the level on a row with a scope of its own (Spaces' item
	// permissions, until Spaces' step S7); nil when rows have none.
	RowLevel func(scope int64) acl.Level
	// RowScopes are the row scopes one may read beyond the table's.
	RowScopes []int64
	// Hooks hear of every row written (nil: nobody listens).
	Hooks Hooks
	// Unrequired: rows are written without the table's required columns
	// (a form's answers, internal/forms: a column the owner makes required
	// in Tables is one the form does not ask, and a person answering must
	// never be refused for it).
	Unrequired bool
	// Values, when set, makes the values written from the columns as
	// they are under the write's lock, in place of the data given (each
	// row's for an add, each change's for a change). A form's answer is
	// built so (internal/forms): its questions name columns by id, and a
	// column deleted, made again or given other choices in Tables while
	// the answer waited for the lock must neither refuse the answer nor
	// put a value under a key no column has.
	Values func(have []cols.Column) map[string]any
}

// row is the level on a row: its own scope's, else the table's.
func (a Access) row(scope *int64) acl.Level {
	if scope != nil && a.RowLevel != nil {
		return a.RowLevel(*scope)
	}
	return a.Level
}

// Open finds a table and what the person may do in it, in the
// operation's transaction (q). 404 when they may not know it exists.
type Open func(ctx context.Context, q *store.Queries) (store.TblTable, Access, error)

// Write is one row written: added, changed or deleted.
type Write struct {
	Kind string // "add", "change", "delete"
	Row  store.TblRow
	// Values are the row's values after the write (before, for a delete).
	Values map[string]any
	// Pending: the write waits for content approval.
	Pending bool
	// Approved: an owner's write over a row that was not approved, which
	// approves it.
	Approved bool
}

// Hooks is what a table's home adds to a write, in its transaction:
// Spaces asks for content approval and queues alerts. It may give back
// what to do once the transaction has committed (notifications).
type Hooks interface {
	RowWritten(ctx context.Context, q *store.Queries, t store.TblTable, a Access, w Write) (after func(), err error)
}

// Service is the engine.
type Service struct {
	pool *pgxpool.Pool
	// spaces gives the access to a space's table (nil: no space's table is
	// served by the Tables app's own routes).
	spaces SpaceAccess
	// hooks hear of rows changing (index.go).
	hooks []Hook
	// queue runs imports and events tells of their progress
	// (SetBackground; import.go).
	queue  Queue
	events Publisher
	// watchers tell the tabs showing a table of its changes (live.go).
	watchers Watchers
}

// SpaceAccess is Spaces' answer to "what may this person do in this
// space's table", for the Tables app's routes (Spaces registers it).
type SpaceAccess interface {
	TableAccess(ctx context.Context, q *store.Queries, actor Actor, t store.TblTable) (Access, error)
}

// New makes the engine.
func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// SetSpaceAccess lets the Tables app serve spaces' tables through Spaces'
// rules.
func (s *Service) SetSpaceAccess(sa SpaceAccess) { s.spaces = sa }

// ----------------------------------------------------------------- tables --

// Table is a table as the API shows it.
type Table struct {
	ID int64 `json:"id"`
	// SpaceID: a space's list; OwnerID: a person's table. One of the two.
	SpaceID         int64  `json:"spaceId,omitempty"`
	OwnerID         int64  `json:"ownerId,omitempty"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	Template        string `json:"template"`
	Icon            string `json:"icon"`
	ItemRead        string `json:"itemRead" enum:"all,own"`
	ItemEdit        string `json:"itemEdit" enum:"all,own"`
	AllowSubmit     bool   `json:"allowSubmit"`
	ContentApproval bool   `json:"contentApproval"`
	Form            Form   `json:"form"`
	// Rows is how many rows it holds (all of them, not only one's own).
	Rows int64 `json:"rows"`
	// Unique: a space's table with permissions of its own.
	Unique     bool      `json:"unique"`
	Level      string    `json:"level" enum:"none,read,edit,full"`
	CreatedAt  time.Time `json:"createdAt"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// Form is how a table asks for a new row: an introduction, the columns
// asked (empty: every settable one) and a thank-you.
type Form struct {
	Intro   string   `json:"intro,omitempty" maxLength:"5000"`
	Thanks  string   `json:"thanks,omitempty" maxLength:"1000"`
	Columns []string `json:"columns,omitempty" maxItems:"100"`
}

// Out is a table as one at level lv sees it.
func Out(t store.TblTable, lv acl.Level) Table {
	out := Table{ID: t.ID, Title: t.Title, Description: t.Description, Template: t.Template, Icon: t.Icon, ItemRead: t.ItemRead,
		ItemEdit: t.ItemEdit, AllowSubmit: t.AllowSubmit, ContentApproval: t.ContentApproval, Rows: t.RowCount,
		Level: lv.String(), CreatedAt: t.CreatedAt, ModifiedAt: t.ModifiedAt}
	if t.SpaceID != nil {
		out.SpaceID = *t.SpaceID
		out.Unique = t.ScopeID != nil
	}
	if t.OwnerID != nil {
		out.OwnerID = *t.OwnerID
	}
	_ = json.Unmarshal(t.Form, &out.Form)
	return out
}

// TableEdit makes or changes a table.
type TableEdit struct {
	Title           string `json:"title" maxLength:"100"`
	Description     string `json:"description,omitempty" maxLength:"1000"`
	Template        string `json:"template,omitempty" enum:"custom,tasks,issues,links,contacts,events,form,"`
	Icon            string `json:"icon,omitempty" maxLength:"40"`
	ItemRead        string `json:"itemRead,omitempty" enum:"all,own,"`
	ItemEdit        string `json:"itemEdit,omitempty" enum:"all,own,"`
	AllowSubmit     bool   `json:"allowSubmit,omitempty"`
	ContentApproval bool   `json:"contentApproval,omitempty"`
	Form            Form   `json:"form,omitempty"`
}

func (e *TableEdit) clean() error {
	var err error
	if e.Title, err = cols.Title("list_title", e.Title); err != nil {
		return err
	}
	e.Description = strings.TrimSpace(e.Description)
	if e.ItemRead == "" {
		e.ItemRead = "all"
	}
	if e.ItemEdit == "" {
		e.ItemEdit = "all"
	}
	if e.Template == "" {
		e.Template = "custom"
	}
	return nil
}

// Home is where a new table lives: a space (Spaces makes its lists) or a
// person (the Tables app), with the scope it starts with (a person's
// table: one where its maker has full control).
type Home struct {
	SpaceID *int64
	OwnerID *int64
	ScopeID *int64
}

var errTaken = fault.Conflict("list_taken", "A table with this name exists")

// Make makes a table from a template in q's transaction: every table has
// a Title column; templates add theirs (tasks: status, due date, assigned
// to...) and an "All items" view showing them.
func (s *Service) Make(ctx context.Context, q *store.Queries, h Home, e TableEdit) (store.TblTable, error) {
	if err := e.clean(); err != nil {
		return store.TblTable{}, err
	}
	form, _ := json.Marshal(e.Form)
	t, err := q.CreateTable(ctx, store.CreateTableParams{SpaceID: h.SpaceID, OwnerID: h.OwnerID, ScopeID: h.ScopeID, Title: e.Title,
		Description: e.Description, Template: e.Template, Icon: e.Icon, ItemRead: e.ItemRead, ItemEdit: e.ItemEdit,
		AllowSubmit: e.AllowSubmit, ContentApproval: e.ContentApproval, Form: form})
	if db.IsUniqueViolation(err) {
		return t, errTaken
	}
	if err != nil {
		return t, err
	}
	shown := []string{}
	for _, c := range append([]templateColumn{titleColumn(e.Template)}, templates[e.Template]...) {
		raw, _ := json.Marshal(c.settings)
		if _, err := q.CreateTableColumn(ctx, store.CreateTableColumnParams{TableID: t.ID, Key: c.key, Title: c.title, Kind: c.kind,
			Required: c.required, Settings: raw}); err != nil {
			return t, err
		}
		shown = append(shown, c.key)
	}
	_, err = q.CreateTableView(ctx, store.CreateTableViewParams{TableID: t.ID, Kind: "grid", Title: "All items",
		Columns: append(shown, "modified"), Filters: allOf(nil), Sort: []byte("[]"), Settings: []byte("{}"), IsDefault: true})
	return t, err
}

// Change changes a table's settings (full control).
func (s *Service) Change(ctx context.Context, open Open, e TableEdit) (Table, error) {
	if err := e.clean(); err != nil {
		return Table{}, err
	}
	var out Table
	switched := false
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		if err := acl.Need(a.Level, acl.Full); err != nil {
			return err
		}
		if switched = t.ContentApproval != e.ContentApproval; switched {
			// After the writes in flight, which may still ask for approval.
			if err := lockForColumns(ctx, q, t.ID); err != nil {
				return err
			}
			if err := q.ForgetRowApprovals(ctx, t.ID); err != nil {
				return err
			}
			if err := q.CancelRowApprovals(ctx, t.ID); err != nil {
				return err
			}
		}
		form, _ := json.Marshal(e.Form)
		err = q.UpdateTable(ctx, store.UpdateTableParams{ID: t.ID, Title: e.Title, Description: e.Description, Icon: e.Icon,
			ItemRead: e.ItemRead, ItemEdit: e.ItemEdit, AllowSubmit: e.AllowSubmit, ContentApproval: e.ContentApproval, Form: form})
		if db.IsUniqueViolation(err) {
			return errTaken
		}
		if err != nil {
			return err
		}
		if t, err = q.GetTable(ctx, t.ID); err != nil {
			return err
		}
		out = Out(t, a.Level)
		return nil
	})
	if err == nil && switched {
		s.changed(ctx, Change{Table: out.ID})
	}
	return out, err
}

// Delete removes a table with its columns, views, rows and versions (full
// control), and its own scope (a person's table's, or a space's list's that
// broke inheritance).
func (s *Service) Delete(ctx context.Context, open Open) error {
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		table = t.ID
		if err := acl.Need(a.Level, acl.Full); err != nil {
			return err
		}
		if err := q.DeleteTable(ctx, t.ID); err != nil {
			return err
		}
		if t.ScopeID != nil {
			return acl.DeleteScope(ctx, q, *t.ScopeID, t.SpaceID)
		}
		return nil
	})
	if err == nil {
		s.changed(ctx, Change{Table: table, Gone: true})
	}
	return err
}

// allOf is a view's filters as stored, every one of them to hold.
func allOf(filters []cols.Filter) []byte {
	if filters == nil {
		filters = []cols.Filter{}
	}
	b, _ := json.Marshal(Where{Match: "all", Filters: filters})
	return b
}
