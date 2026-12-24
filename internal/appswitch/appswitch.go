// Package appswitch says which of Hearth's apps this server offers
// (internal/apps has the list and what goes with each) and refuses the
// ones that are off, for everybody, before their own code runs.
//
// An app is off when any of these says so, in this order:
//
//  1. the server's settings: APPS_OFF names it, or it has a switch of its
//     own there (PHOTOS=off). They win, and the page shows them read-only;
//  2. the app is not set up (Talk without TALK, Passwords without
//     Vaultwarden): nothing to switch;
//  3. an admin's switch: a row in apps_off, or the app's own setting where
//     one was there before (the Copilot's and Office's: Switch), so there
//     is never a second truth;
//  4. an app it needs is off (Tasks without Calendar). This is worked out,
//     never stored: with Calendar on again Tasks is as it was.
//
// Nothing is deleted and no job is stopped: background work keeps what is
// stored whole, and what it would tell people is dropped where it is told
// (internal/notifications, Mailer).
//
// The state is read once every few seconds in each process, so a switch
// made on the page needs no restart: at once where it was made, within
// keep everywhere else.
package appswitch

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/apps"
	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/theming"
)

// keep is how long a process trusts its copy.
const keep = 5 * time.Second

// Code is the refusal's code, the same for every app that is off.
const Code = "app_off"

// Switch is an app's own on and off, kept by the app (the Copilot's,
// Office's).
type Switch interface {
	// AppOn says whether the app is set up and whether it is on.
	AppOn(ctx context.Context) (ready, on bool, err error)
	SetAppOn(ctx context.Context, on bool) error
}

// Deps is what the Service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	Log  *slog.Logger
	// ServerOff are the apps the server's settings switch off, each with
	// the setting that does.
	ServerOff map[string]string
	// NotSetUp are the apps this server has not set up, each with the
	// settings that would.
	NotSetUp map[string][]string
	// Own are the switches apps keep themselves.
	Own map[string]Switch
	// Open says what people outside are still waited for in an app, asked
	// before an admin switches it off.
	Open map[string]Waiting
	// Look is the public pages' colours and name; nil: the default's.
	Look theming.Looks
}

// Waiting is an app's work that others have still to finish (Signing's
// requests).
type Waiting interface {
	// StillOpen is one line saying how much, "" for none.
	StillOpen(ctx context.Context) (string, error)
	// TellOff tells the people it belongs to that the app went off. They
	// cannot see it in the app, which is gone.
	TellOff(ctx context.Context) error
}

// Service answers for the whole server. A nil Service (the API document,
// tools and tests that make none) has every app on.
type Service struct {
	d  Deps
	mu sync.Mutex
	// cur is the last state read.
	cur atomic.Pointer[state]
}

// state is who is off, as read at a time.
type state struct {
	at time.Time
	// switched are the apps switched off by an admin, needed ones aside.
	switched map[string]bool
	// unready are the apps with a switch of their own that are not set up.
	unready map[string]bool
	// off is every app that is off and set up; ids names them in the
	// list's order.
	off map[string]bool
	ids []string
}

// New makes the Service.
func New(d Deps) *Service { return &Service{d: d} }

// now is the state, from this process's copy while it is fresh. While one
// request reads it again the others go on with the copy there is, and a
// failed read keeps it: the switches do not change because the database
// was slow.
func (s *Service) now(ctx context.Context) *state {
	cur := s.cur.Load()
	if cur != nil {
		if time.Since(cur.at) < keep || !s.mu.TryLock() {
			return cur
		}
	} else {
		s.mu.Lock()
		if cur = s.cur.Load(); cur != nil {
			s.mu.Unlock()
			return cur
		}
	}
	defer s.mu.Unlock()
	next, err := s.read(context.WithoutCancel(ctx))
	if err != nil {
		s.d.Log.ErrorContext(ctx, "apps: which are off could not be read", "err", err)
		if cur != nil {
			return cur
		}
		return s.judge(map[string]bool{}, map[string]bool{})
	}
	s.cur.Store(next)
	return next
}

// Changed reads the state anew after a switch was made in this process, so
// it is followed here at once: Set's, and the ones made on an app's own
// page (Office's, the Copilot's). A read that fails is logged and the copy
// is read again within keep, as everywhere else.
func (s *Service) Changed(ctx context.Context) {
	if s == nil {
		return
	}
	st, err := s.read(context.WithoutCancel(ctx))
	if err != nil {
		s.d.Log.ErrorContext(ctx, "apps: which are off could not be read", "err", err)
		return
	}
	s.cur.Store(st)
}

func (s *Service) read(ctx context.Context) (*state, error) {
	rows, err := store.New(s.d.Pool).AppsOff(ctx)
	if err != nil {
		return nil, err
	}
	switched, unready := map[string]bool{}, map[string]bool{}
	for _, id := range rows {
		switched[id] = true
	}
	for id, own := range s.d.Own {
		ready, on, err := own.AppOn(ctx)
		if err != nil {
			return nil, err
		}
		unready[id], switched[id] = !ready, ready && !on
	}
	return s.judge(switched, unready), nil
}

// judge works out who is off from what is switched.
func (s *Service) judge(switched, unready map[string]bool) *state {
	st := &state{at: time.Now(), switched: switched, unready: unready, off: map[string]bool{}}
	for _, a := range apps.All {
		if s.offWith(a, switched) {
			st.off[a.ID] = true
			st.ids = append(st.ids, a.ID)
		}
	}
	return st
}

// offWith says whether an app is off, by itself or for one it needs. An
// app that is only not set up is not "off": its own code says so, as it
// did before there were switches.
func (s *Service) offWith(a apps.App, switched map[string]bool) bool {
	if a.Always != "" {
		return false
	}
	if s.d.ServerOff[a.ID] != "" || switched[a.ID] {
		return true
	}
	return slices.ContainsFunc(a.Needs, func(id string) bool {
		n, _ := apps.ByID(id)
		return s.offWith(n, switched)
	})
}

// Off says whether an app is off.
func (s *Service) Off(ctx context.Context, id string) bool {
	if s == nil || id == "" {
		return false
	}
	if !s.now(ctx).off[id] {
		return false
	}
	// An app with a switch of its own may have been switched on at its
	// own page just now: asked again rather than refused for the moment
	// the copy is behind.
	if own := s.d.Own[id]; own != nil && s.d.ServerOff[id] == "" {
		if ready, on, err := own.AppOn(ctx); err == nil && (on || !ready) {
			return false
		}
	}
	return true
}

// All are the ids of every app that is off, in the list's order.
func (s *Service) All(ctx context.Context) []string {
	if s == nil {
		return nil
	}
	return s.now(ctx).ids
}

// each are the entries of the apps that are off.
func (s *Service) each(ctx context.Context) []apps.App {
	var out []apps.App
	for _, id := range s.All(ctx) {
		if a, ok := apps.ByID(id); ok {
			out = append(out, a)
		}
	}
	return out
}

// Modules are the web modules that are off: each app's own and its parts.
func (s *Service) Modules(ctx context.Context) []string {
	var out []string
	for _, a := range s.each(ctx) {
		out = append(append(out, a.ID), a.Parts...)
	}
	return out
}

// Bell are the kinds of notification that belong to apps that are off.
func (s *Service) Bell(ctx context.Context) []string {
	var out []string
	for _, a := range s.each(ctx) {
		out = append(out, a.Bell...)
	}
	return out
}

// Home are the sections of Home whose apps are off.
func (s *Service) Home(ctx context.Context) []string {
	var out []string
	for _, a := range s.each(ctx) {
		out = append(out, a.Home...)
	}
	return out
}

// Tools are the Copilot's tools whose apps are off.
func (s *Service) Tools(ctx context.Context) []string {
	var out []string
	for _, a := range s.each(ctx) {
		out = append(out, a.Tools...)
	}
	return out
}

// Index is what the content index leaves out: kinds of document, and
// scopes by their beginning.
func (s *Service) Index(ctx context.Context) (kinds, scopes []string) {
	for _, a := range s.each(ctx) {
		kinds, scopes = append(kinds, a.Kinds...), append(scopes, a.Scopes...)
	}
	return kinds, scopes
}

// Mutes says whether a notification is not to be made: it is of a kind
// of an app that is off, or leads into one.
func (s *Service) Mutes(ctx context.Context, kind, link string) bool {
	if s == nil {
		return false
	}
	st := s.now(ctx)
	if len(st.ids) == 0 {
		return false
	}
	return slices.Contains(s.Bell(ctx), kind) || st.off[apps.OfPage(link)]
}

// Refuse is the refusal for an app that is off, nil for one that is on.
func (s *Service) Refuse(ctx context.Context, id string) error {
	if !s.Off(ctx, id) {
		return nil
	}
	return refusal(id)
}

func refusal(id string) *fault.Error {
	a, _ := apps.ByID(id)
	return fault.New(403, Code, a.Name+" is turned off on this server")
}

// Why an app cannot be switched on the page.
const (
	WhyAlways = "always" // it is never off
	WhyServer = "server" // the server's settings switch it off
	WhySetup  = "setup"  // it is not set up
	WhyNeeds  = "needs"  // an app it needs is off
)

// View is an app as Administration, Apps shows it.
type View struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	On   bool   `json:"on"`
	// Why is why the page cannot switch it: "always" (Reason says why),
	// "server" (Settings names the setting), "setup" (it is not set up;
	// Settings names what would, none when Administration does) or "needs"
	// (the apps in Needs are off); absent when it can.
	Why      string   `json:"why,omitempty" enum:"always,server,setup,needs"`
	Reason   string   `json:"reason,omitempty"`
	Settings []string `json:"settings,omitempty"`
	Needs    []string `json:"needs,omitempty" doc:"Names of the apps that are off and that it needs"`
	// With are the apps that are on now and go off with it.
	With []string `json:"with,omitempty" doc:"Names of the apps that go off with it"`
	// Stops are what stops for people besides the app's own screens, a
	// line each, for it and the apps in With.
	Stops []string `json:"stops,omitempty"`
	// Late: reminders or mail that fall due while it is off are not sent
	// later.
	Late bool `json:"late,omitempty"`
}

// List is every app as the page shows it, read now.
func (s *Service) List(ctx context.Context) ([]View, error) {
	st, err := s.read(ctx)
	if err != nil {
		return nil, err
	}
	s.cur.Store(st)
	out := make([]View, 0, len(apps.All))
	for _, a := range apps.All {
		v := View{ID: a.ID, Name: a.Name, On: !st.off[a.ID], Reason: a.Always}
		switch {
		case a.Always != "":
			v.Why = WhyAlways
		case s.d.ServerOff[a.ID] != "":
			v.Why, v.Settings = WhyServer, []string{s.d.ServerOff[a.ID]}
		case s.d.NotSetUp[a.ID] != nil || st.unready[a.ID]:
			v.On, v.Why, v.Settings = false, WhySetup, s.d.NotSetUp[a.ID]
		default:
			for _, id := range a.Needs {
				if n, _ := apps.ByID(id); st.off[id] {
					v.Why, v.Needs = WhyNeeds, append(v.Needs, n.Name)
				}
			}
			if !v.On {
				break
			}
			v.Stops, v.Late = slices.Clone(a.Stops), a.Late
			if w := s.d.Open[a.ID]; w != nil {
				line, err := w.StillOpen(ctx)
				if err != nil {
					return nil, err
				}
				if line != "" {
					v.Stops = append([]string{line}, v.Stops...)
				}
			}
			for _, b := range apps.All {
				if !st.off[b.ID] && s.d.NotSetUp[b.ID] == nil && needs(b, a.ID) {
					v.With, v.Stops = append(v.With, b.Name), append(v.Stops, b.Stops...)
					v.Late = v.Late || b.Late
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// needs says whether a needs id, itself or through another.
func needs(a apps.App, id string) bool {
	return slices.ContainsFunc(a.Needs, func(n string) bool {
		b, _ := apps.ByID(n)
		return n == id || needs(b, id)
	})
}

var (
	errUnknown = fault.New(404, "app_unknown", "No such app")
	errAlways  = fault.Conflict("app_always", "This app cannot be turned off")
	errServer  = fault.Conflict("app_in_server_settings", "This app is turned off in the server settings")
	errSetup   = fault.Conflict("app_not_set_up", "This app is not set up on this server")
)

// Set switches an app on or off, with its audit entry. The server's
// settings win: an app they switch off, or have not set up, is refused.
func (s *Service) Set(ctx context.Context, actor audit.Actor, id string, on bool) error {
	a, ok := apps.ByID(id)
	if !ok {
		return errUnknown
	}
	views, err := s.List(ctx)
	if err != nil {
		return err
	}
	v := views[slices.IndexFunc(views, func(v View) bool { return v.ID == id })]
	switch v.Why {
	case WhyAlways:
		return errAlways
	case WhyServer:
		return errServer
	case WhySetup:
		return errSetup
	}
	action, details := audit.AppTurnedOn, map[string]any(nil)
	if !on {
		action = audit.AppTurnedOff
		if len(v.With) > 0 {
			details = map[string]any{"with": v.With}
		}
	}
	record := func(q *store.Queries) error {
		return audit.Record(ctx, q, actor, action, audit.Target{Type: "app", Name: a.Name}, details)
	}
	if own := s.d.Own[id]; own != nil {
		if _, was, err := own.AppOn(ctx); err != nil || was == on {
			return err
		}
		if err := own.SetAppOn(ctx, on); err != nil {
			return err
		}
		err = record(store.New(s.d.Pool))
	} else {
		err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			change := q.AppSetOff
			if on {
				change = q.AppSetOn
			}
			if n, err := change(ctx, id); err != nil || n == 0 {
				return err
			}
			return record(q)
		})
	}
	if err != nil {
		return err
	}
	s.Changed(ctx)
	if w := s.d.Open[id]; w != nil && !on && v.On {
		// The switch is made: a message that fails takes nothing back.
		if err := w.TellOff(ctx); err != nil {
			s.d.Log.ErrorContext(ctx, "apps: people with open work not told", "app", id, "err", err)
		}
	}
	return nil
}
