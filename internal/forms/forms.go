// Package forms is Hearth's Forms (docs/plans/phase-8a.md, section 4):
// forms people fill in on a phone or a computer, signed in or through a
// public link, whose answers are rows of a table (internal/tables). A
// form owns one of its maker's tables: each question is a column of it,
// each answer a row, so filtering, sorting, exporting and the Copilot over
// answers are Tables' own and nothing here copies them.
//
// Who manages a form is who manages its table (the table's acl scope,
// shared from Tables): Can edit changes the questions and reads the
// answers, Can manage changes who may answer, the dates and limits, and
// deletes the form. Who may answer is the form's audience: anyone with
// the link (a public link, internal/publink, under the sharing policy),
// every member signed in, or chosen people and teams (an acl scope whose
// grants are "may answer").
//
// The fill page is the server's own HTML (public.go), one request, phone
// first, as Appointments' public pages.
package forms

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/acl"
	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notifications"
	"hearth/internal/publink"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
	"hearth/internal/theming"
)

// Actor is who is asking: Tables' actor, since a form's rights are its
// table's.
type Actor = tables.Actor

// Deps are what Forms works with.
type Deps struct {
	Pool   *pgxpool.Pool
	Tables *tables.Service
	// Links keeps the public link of a form anyone may answer, judges it
	// by its maker's sharing policy and counts its submissions.
	Links *publink.Service
	// Files takes uploaded answers into the owner's Files.
	Files *files.Service
	// Notes tells the owner of each answer (and mails it when asked).
	Notes *notifications.Service
	// Origin makes a form's address whole (https://hearth.example).
	Origin string
	// Look is the fill page's colours and name; nil: the default's.
	Look theming.Looks
	Log  *slog.Logger
}

// Service is Forms.
type Service struct {
	d Deps
}

// New makes the Service.
func New(d Deps) *Service { return &Service{d: d} }

// The audit log's actions: what changes who can reach a form.
const (
	AuditCreated  = "forms.created"
	AuditDeleted  = "forms.deleted"
	AuditAudience = "forms.audience_changed"
	AuditPeople   = "forms.people_changed"
)

// The form's states and audiences, as stored.
const (
	StateDraft  = "draft"
	StateOpen   = "open"
	StateClosed = "closed"

	AudienceAnyone   = "anyone"
	AudienceSignedIn = "signed_in"
	AudiencePeople   = "people"
)

// Settings are how a form takes answers.
type Settings struct {
	// State: a draft takes no answers (its managers can preview it),
	// open takes them within the dates, closed takes none.
	State    string     `json:"state" enum:"draft,open,closed"`
	Audience string     `json:"audience" enum:"anyone,signed_in,people"`
	OpensAt  *time.Time `json:"opensAt,omitempty"`
	ClosesAt *time.Time `json:"closesAt,omitempty"`
	// MaxAnswers: the most answers it takes (0: no limit).
	MaxAnswers int `json:"maxAnswers,omitempty" minimum:"0" maximum:"1000000"`
	// OneEach and AllowEdit: signed-in audiences only.
	OneEach    bool   `json:"oneEach,omitempty"`
	AllowEdit  bool   `json:"allowEdit,omitempty"`
	NotifyMail bool   `json:"notifyMail,omitempty"`
	Thanks     string `json:"thanks,omitempty" maxLength:"2000"`
	// Quiz: answers are scored by the questions' answer keys (quiz.go);
	// ShowScore is when the person sees their score: now, after review
	// (once the scores are released) or never.
	Quiz      bool   `json:"quiz,omitempty"`
	ShowScore string `json:"showScore,omitempty" enum:"now,review,never,"`
}

// Form is a form as its managers see it.
type Form struct {
	ID          int64    `json:"id"`
	TableID     int64    `json:"tableId"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Body        Body     `json:"body"`
	Settings    Settings `json:"settings"`
	// Address is where people fill it in.
	Address string `json:"address"`
	// Version is what a save names, so two editors never overwrite each
	// other unseen.
	Version int32 `json:"version"`
	// Answers is how many rows its table holds.
	Answers int64 `json:"answers"`
	// Taking: it takes answers now (open, within its dates and limit).
	Taking     bool      `json:"taking"`
	Level      string    `json:"level" enum:"read,edit,full"`
	ModifiedAt time.Time `json:"modifiedAt"`
	// Attention is what was changed in the answers' table that the form
	// cannot follow (attention): one line each, empty when nothing is.
	Attention []string `json:"attention"`
	// ScoresReleased: a quiz shown after review shows its scores now.
	ScoresReleased bool `json:"scoresReleased,omitempty"`
	// Header is the header picture's address ("" for none).
	Header string `json:"header,omitempty"`
}

// Brief is a form in the list of one's forms.
type Brief struct {
	ID         int64     `json:"id"`
	TableID    int64     `json:"tableId"`
	Title      string    `json:"title"`
	State      string    `json:"state" enum:"draft,open,closed"`
	Audience   string    `json:"audience" enum:"anyone,signed_in,people"`
	Answers    int64     `json:"answers"`
	Taking     bool      `json:"taking"`
	ModifiedAt time.Time `json:"modifiedAt"`
	// Address is where people fill it in (a space's page embeds it).
	Address string `json:"address"`
}

// taking says whether a form takes answers at the moment: open, past
// its start, before its end. The limit of answers is counted where an
// answer is taken (answer.go).
func taking(state string, opens, closes *time.Time, now time.Time) bool {
	return state == StateOpen && (opens == nil || !now.Before(*opens)) && (closes == nil || now.Before(*closes))
}

// address is a form's fill page.
func (s *Service) address(token string) string { return s.d.Origin + "/p/f/" + token }

// out is a form as one at level lv sees it.
func (s *Service) out(f store.Form, answers int64, lv acl.Level) (Form, error) {
	out := Form{ID: f.ID, TableID: f.TableID, Title: f.Title, Description: f.Description, Address: s.address(f.Token), Version: f.Version,
		Answers: answers, Level: lv.String(), ModifiedAt: f.ModifiedAt, Attention: []string{},
		Settings: Settings{State: f.State, Audience: f.Audience, OpensAt: f.OpensAt, ClosesAt: f.ClosesAt, OneEach: f.OneEach,
			AllowEdit: f.AllowEdit, NotifyMail: f.NotifyMail, Thanks: f.Thanks, Quiz: f.Quiz, ShowScore: f.ShowScore},
		Taking: taking(f.State, f.OpensAt, f.ClosesAt, time.Now()), ScoresReleased: f.ScoresReleased,
		Header: s.headerOf(entry{f: f}, f.Token)}
	if f.MaxAnswers != nil {
		out.Settings.MaxAnswers = int(*f.MaxAnswers)
	}
	if err := json.Unmarshal(f.Body, &out.Body); err != nil {
		return out, err
	}
	return out, nil
}

// manage loads a form and the person's level on it (its table's), in
// q's transaction: 404 for a form they cannot see, 403 below want.
func (s *Service) manage(ctx context.Context, q *store.Queries, actor Actor, id int64, want acl.Level) (store.GetFormRow, acl.Level, error) {
	f, err := q.GetForm(ctx, id)
	if db.NotFound(err) {
		return f, acl.None, fault.NotFound
	}
	if err != nil {
		return f, acl.None, err
	}
	_, a, err := s.d.Tables.Open(actor, f.Form.TableID)(ctx, q)
	if err != nil {
		return f, acl.None, err
	}
	return f, a.Level, acl.Need(a.Level, want)
}

// asManager is the engine's Open for a form's own changes to its table
// (its columns): someone who may edit the form acts on its columns with
// full control, as the form's own.
func (s *Service) asManager(actor Actor, table int64) tables.Open {
	return func(ctx context.Context, q *store.Queries) (store.TblTable, tables.Access, error) {
		t, a, err := s.d.Tables.Open(actor, table)(ctx, q)
		if err != nil {
			return t, a, err
		}
		if err := acl.Need(a.Level, acl.Edit); err != nil {
			return t, a, err
		}
		a.Level = acl.Full
		return t, a, nil
	}
}

// List are the forms over the tables one reaches at edit or more: one's
// own and those whose tables are shared with one to edit.
func (s *Service) List(ctx context.Context, actor Actor) ([]Brief, error) {
	mine, err := s.d.Tables.Mine(ctx, actor)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(mine))
	for _, t := range mine {
		if acl.ParseLevel(t.Level) >= acl.Edit {
			ids = append(ids, t.ID)
		}
	}
	rows, err := store.New(s.d.Pool).FormsOfTables(ctx, ids)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]Brief, len(rows))
	for i, r := range rows {
		state := r.State
		if state == StateOpen && r.ClosesAt != nil && !now.Before(*r.ClosesAt) {
			// Past its closing date it is closed, whoever left it open.
			state = StateClosed
		}
		out[i] = Brief{ID: r.ID, TableID: r.TableID, Title: r.Title, State: state, Audience: r.Audience, Answers: r.RowCount,
			Taking: taking(r.State, r.OpensAt, r.ClosesAt, now), ModifiedAt: r.ModifiedAt, Address: s.address(r.Token)}
	}
	return out, nil
}

// starter is a new form's body: one section with one question, as
// Google Forms and Microsoft Forms start.
func starter() Body {
	return Body{Sections: []Section{{ID: "s1", Questions: []Question{{ID: "q1", Kind: KindSingle, Title: "Untitled question",
		Choices: []string{"Option 1"}}}}}}
}

// Create makes a form with its answers' table (members; a guest makes
// none, as with tables). It starts as a draft that signed-in members
// may answer once it opens.
func (s *Service) Create(ctx context.Context, actor Actor, title string) (Form, error) {
	if actor.Guest {
		return Form{}, fault.Forbidden
	}
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > 200 {
		return Form{}, bad("form_title", "Use 1 to 200 characters")
	}
	var out Form
	var after func()
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		t, err := s.d.Tables.CreateIn(ctx, q, actor, tables.TableEdit{Title: title, Template: "answers", Icon: "form"})
		if err != nil {
			return err
		}
		body := starter()
		made, done, err := s.d.Tables.KeepColumns(ctx, q, s.asManager(actor, t.ID), body.specs(), nil)
		if err != nil {
			return err
		}
		after = done
		body.setColumns(made)
		raw, _ := json.Marshal(body)
		f, err := q.CreateForm(ctx, store.CreateFormParams{TableID: t.ID, Token: publink.NewToken(), Title: title, Body: raw})
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, AuditCreated, target(f), nil); err != nil {
			return err
		}
		out, err = s.out(f, 0, acl.Full)
		return err
	})
	if err == nil && after != nil {
		after()
	}
	return out, err
}

// target names a form in the audit log.
func target(f store.Form) audit.Target { return audit.Target{Type: "form", ID: f.ID, Name: f.Title} }

// Get is a form as one may manage it (at least Can edit on its table).
func (s *Service) Get(ctx context.Context, actor Actor, id int64) (Form, error) {
	q := store.New(s.d.Pool)
	f, lv, err := s.manage(ctx, q, actor, id, acl.Edit)
	if err != nil {
		return Form{}, err
	}
	out, err := s.out(f.Form, f.RowCount, lv)
	if err != nil {
		return out, err
	}
	have, err := tables.Columns(ctx, q, f.Form.TableID)
	out.Attention = attention(out.Body, have)
	return out, err
}

// attention is what the owner should know of the answers' table, as
// changed in Tables: a question whose column is gone or has lost choices
// (those answers are not kept until the form is saved again, which makes
// or restores them), and a column the form does not ask that was made
// required (answers leave it empty). People answering are never refused
// for any of it (answer.go, fit; tables.Access.Unrequired).
func attention(body Body, have []cols.Column) []string {
	byID := make(map[int64]cols.Column, len(have))
	ours := map[int64]bool{}
	for _, c := range have {
		byID[c.ID] = c
	}
	out := []string{}
	for _, q := range body.Questions() {
		specs := q.columns()
		broken, lost := false, false
		for i, sp := range specs {
			if i >= len(q.Columns) {
				broken = true
				continue
			}
			c, ok := byID[q.Columns[i]]
			if !ok || c.Kind != sp.Kind {
				broken = true
				continue
			}
			ours[c.ID] = true
			for _, ch := range sp.Settings.Choices {
				if !slices.Contains(c.Settings.Choices, ch) {
					lost = true
				}
			}
		}
		switch {
		case broken:
			out = append(out, q.Title+": no column in the table")
		case lost:
			out = append(out, q.Title+": choices missing in the table")
		}
	}
	for _, c := range have {
		if c.Required && !ours[c.ID] {
			out = append(out, c.Title+": required in the table, not asked")
		}
	}
	return out
}

// errChanged answers a save over a version someone else saved meanwhile.
var errChanged = fault.Conflict("form_changed", "Someone changed this form meanwhile; reload it")

// Save keeps a form's title, description and questions over the version
// read: the body is checked whole, and its questions' columns are made
// or changed in the same transaction (Can edit).
func (s *Service) Save(ctx context.Context, actor Actor, id int64, version int32, title, description string, body Body) (Form, error) {
	title, description = strings.TrimSpace(title), strings.TrimSpace(description)
	if title == "" || len([]rune(title)) > 200 {
		return Form{}, bad("form_title", "Use 1 to 200 characters")
	}
	if len([]rune(description)) > 5000 {
		return Form{}, bad("form_description", "The description is too long")
	}
	if err := body.Check(); err != nil {
		return Form{}, err
	}
	var out Form
	var after func()
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		f, lv, err := s.manage(ctx, q, actor, id, acl.Edit)
		if err != nil {
			return err
		}
		// The form's row first, then the table's (KeepColumns touches it):
		// the order an answer takes them in (answer.go, answering), so a
		// save and an answer never wait on each other in a circle.
		locked, err := q.LockForm(ctx, id)
		if err != nil {
			return err
		}
		if locked.Version != version {
			return errChanged
		}
		// The columns the form wrote before: those it no longer asks
		// go while empty (KeepColumns' retire).
		var was Body
		if err := json.Unmarshal(locked.Body, &was); err != nil {
			return err
		}
		made, done, err := s.d.Tables.KeepColumns(ctx, q, s.asManager(actor, f.Form.TableID), body.specs(), was.columnIDs())
		if err != nil {
			return err
		}
		after = done
		body.setColumns(made)
		raw, _ := json.Marshal(body)
		v, err := q.SaveFormBody(ctx, store.SaveFormBodyParams{ID: id, Title: title, Description: description, Body: raw, Read: version})
		if db.NotFound(err) {
			return errChanged
		}
		if err != nil {
			return err
		}
		f.Form.Title, f.Form.Description, f.Form.Body, f.Form.Version, f.Form.ModifiedAt = title, description, raw, v, time.Now()
		if out, err = s.out(f.Form, f.RowCount, lv); err != nil {
			return err
		}
		have, err := tables.Columns(ctx, q, f.Form.TableID)
		out.Attention = attention(out.Body, have)
		return err
	})
	if err == nil && after != nil {
		after()
	}
	return out, err
}

// Delete removes a form (Can manage); its public link and who may answer
// it go with it (the forms_gone trigger, migration 00197, which also
// covers a form deleted with its table). Its table stays, with every
// answer: deleting the answers is deleting the table, in Tables.
func (s *Service) Delete(ctx context.Context, actor Actor, id int64) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		f, _, err := s.manage(ctx, q, actor, id, acl.Full)
		if err != nil {
			return err
		}
		if err := q.DeleteForm(ctx, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, AuditDeleted, target(f.Form), nil)
	})
}
