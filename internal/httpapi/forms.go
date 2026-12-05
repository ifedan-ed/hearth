package httpapi

// Forms (internal/forms) as the web app manages them: one's forms, a
// form's questions and settings, who may answer, and the summary of its
// answers. The answers themselves are rows of the form's table, read and
// exported through Tables' routes. The fill page (/p/f/<token>) is the
// forms package's own HTML, mounted beside the API (MountForms); this
// file only tells it who the visitor is.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/acl"
	"hearth/internal/auth/session"
	"hearth/internal/forms"
	"hearth/internal/users"
)

type formPath struct {
	ID int64 `path:"id"`
}

// formSave is a form's title, description and questions over the version
// read.
type formSave struct {
	Version     int32      `json:"version"`
	Title       string     `json:"title" maxLength:"200"`
	Description string     `json:"description,omitempty" maxLength:"5000"`
	Body        forms.Body `json:"body"`
}

type formPeople struct {
	Grants []acl.Grant `json:"grants" maxItems:"200"`
}

func (s *Server) registerForms() {
	tags := []string{"Forms"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}
	who := func(ctx context.Context) forms.Actor { return tableActor(principal(ctx)) }

	type formsList struct {
		Forms []forms.Brief `json:"forms"`
	}
	register(s, op("forms", http.MethodGet, "/forms", "One's forms: those over the tables one may edit"), Browser,
		func(ctx context.Context, _ *empty) (*body[formsList], error) {
			list, err := s.forms.List(ctx, who(ctx))
			return out(formsList{list}, err)
		})
	created := op("form-create", http.MethodPost, "/forms", "Make a form with its answers' table (members)")
	created.DefaultStatus = 201
	register(s, created, Browser,
		func(ctx context.Context, in *struct {
			Body struct {
				Title string `json:"title" maxLength:"200"`
			}
		}) (*body[forms.Form], error) {
			return out(s.forms.Create(ctx, who(ctx), in.Body.Title))
		})
	register(s, op("form", http.MethodGet, "/forms/{id}", "A form with its questions and settings (Can edit its table)"), Browser,
		func(ctx context.Context, in *formPath) (*body[forms.Form], error) {
			return out(s.forms.Get(ctx, who(ctx), in.ID))
		})
	register(s, op("form-save", http.MethodPut, "/forms/{id}", "Save a form's title, description and questions over the version read"), Browser,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body formSave
		}) (*body[forms.Form], error) {
			b := in.Body
			return out(s.forms.Save(ctx, who(ctx), in.ID, b.Version, b.Title, b.Description, b.Body))
		})
	register(s, op("form-settings", http.MethodPut, "/forms/{id}/settings", "How a form takes answers (Can manage)"), Browser,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body forms.Settings
		}) (*body[forms.Form], error) {
			return out(s.forms.SaveSettings(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("form-delete", http.MethodDelete, "/forms/{id}", "Delete a form; its table and answers stay (Can manage)"), Browser,
		func(ctx context.Context, in *formPath) (*empty, error) {
			return &empty{}, s.forms.Delete(ctx, who(ctx), in.ID)
		})
	register(s, op("form-people", http.MethodGet, "/forms/{id}/people", "Who may answer a form for chosen people (Can manage)"), Browser,
		func(ctx context.Context, in *formPath) (*body[formPeople], error) {
			g, err := s.forms.People(ctx, who(ctx), in.ID)
			return out(formPeople{g}, err)
		})
	register(s, op("form-people-set", http.MethodPut, "/forms/{id}/people", "Choose who may answer (Can manage)"), Browser,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body formPeople
		}) (*body[formPeople], error) {
			g, err := s.forms.SetPeople(ctx, who(ctx), in.ID, in.Body.Grants)
			return out(formPeople{g}, err)
		})
	register(s, op("form-summary", http.MethodGet, "/forms/{id}/summary", "A form's answers in figures, per question"), Browser,
		func(ctx context.Context, in *formPath) (*body[forms.Summary], error) {
			return out(s.forms.Summary(ctx, who(ctx), in.ID))
		})
}

// MountForms puts the forms' fill page on mux (internal/forms Mount),
// telling it who the visitor is: a signed-in person's browser session
// (full, account on), with its CSRF token, or nobody.
func (s *Server) MountForms(mux *http.ServeMux) {
	if s.forms == nil {
		return
	}
	s.forms.Mount(mux, s.formVisitor)
}

// formVisitor is the person a fill page's request comes from, if signed
// in on this browser. Anything else (no cookie, a session in its setup
// step, an account switched off) is nobody: the page then asks them to
// sign in where the form needs it.
func (s *Server) formVisitor(r *http.Request) forms.Visitor {
	c, err := r.Cookie(s.cookieName)
	if err != nil {
		return forms.Visitor{}
	}
	sess, err := s.auth.Sessions().GetBrowser(r.Context(), c.Value)
	if err != nil || sess == nil || sess.State != session.Full {
		return forms.Visitor{}
	}
	u, err := s.users.Row(r.Context(), sess.UserID)
	if err != nil || u == nil || u.DisabledAt != nil {
		return forms.Visitor{}
	}
	name := u.DisplayName
	if name == "" {
		name = u.Username
	}
	return forms.Visitor{ID: u.ID, Name: name, Guest: u.Kind == users.KindGuest, CSRF: sess.CSRF}
}
