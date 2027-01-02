// Package acl is Hearth's one rights model for things people share by
// level (docs/plans/phase-8a.md, "Rights: one model"): Spaces, and the
// Tables, Forms and Collectives built on it. It began as Spaces'
// SharePoint-style permissions and keeps their shape:
//
//   - A scope is a set of grants. A thing names the scope that decides
//     who may do what with it; a part of it (a list of a space, a row of a
//     table) uses its parent's scope until an owner breaks inheritance.
//   - A grant gives a level (read, edit, full control) to a person, a
//     group, a team, a team's owners and admins, or everyone (every
//     account but guests).
//   - A person's level in a scope is the highest any grant gives them.
//
// A scope may belong to a space (space_id; Spaces reads all of a space's in
// one query, SpaceScopeLevels) or to nothing (a person's table). This
// package keeps the grants and answers levels; deciding which scope a
// thing uses, and what a level lets one do there, stays with the module
// that owns the thing.
package acl

import (
	"context"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Level is what one may do in a scope: read (a visitor), edit (a member)
// or full control (an owner): SharePoint's three default levels, shown
// on screen as the roles Can view, Can edit and Can manage
// (docs/plans/sharing-and-sites.md, "Roles"; web/src/ui/perms.tsx).
type Level int16

// The levels, in order: each includes the ones before it.
const (
	None Level = iota
	Read
	Edit
	Full
)

var levelNames = [...]string{"none", "read", "edit", "full"}

// String is the level's name in the API.
func (l Level) String() string { return levelNames[l] }

// ParseLevel reads a level's API name; "" and unknown names are None.
func ParseLevel(s string) Level {
	for i, n := range levelNames {
		if n == s {
			return Level(i)
		}
	}
	return None
}

// Need refuses unless have reaches want: 404 when one cannot see the
// thing at all (Hearth never tells a stranger something exists), 403 when
// one sees it but may not do this.
func Need(have, want Level) error {
	switch {
	case have == None:
		return fault.NotFound
	case have < want:
		return fault.Forbidden
	}
	return nil
}

// Subject is who asks: guests are never "everyone".
type Subject struct {
	ID    int64
	Guest bool
}

// Grant gives a level to someone. Kind: a person (user), a group, a team,
// a team's owners and admins (team_admins), or everyone (every account
// but guests; ID 0).
type Grant struct {
	Kind  string `json:"kind" enum:"user,group,team,team_admins,everyone"`
	ID    int64  `json:"id"`
	Name  string `json:"name,omitempty" readOnly:"true"`
	Level string `json:"level" enum:"read,edit,full"`
}

// NewScope makes an empty scope, of a space or (space nil) of nothing.
func NewScope(ctx context.Context, q *store.Queries, space *int64) (int64, error) {
	return q.CreateScope(ctx, space)
}

// DeleteScope removes a scope and its grants. space must be the scope's
// own (nil for a scope of no space), so a caller can never remove another
// space's scope by a wrong id.
func DeleteScope(ctx context.Context, q *store.Queries, id int64, space *int64) error {
	return q.DeleteScope(ctx, store.DeleteScopeParams{ID: id, SpaceID: space})
}

// Grants are a scope's grants, with the names of whom they are for,
// strongest first.
func Grants(ctx context.Context, q *store.Queries, scope int64) ([]Grant, error) {
	rows, err := q.ScopeGrants(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]Grant, len(rows))
	for i, r := range rows {
		out[i] = Grant{Kind: r.Kind, ID: r.PrincipalID, Name: r.Name, Level: Level(r.Level).String()}
	}
	return out, nil
}

// SetGrants replaces a scope's grants with these. Every grant must name a
// level and someone who exists, and one must keep full control, so nobody
// locks the owners out. A disabled account keeps its grant, for when it is
// enabled again, but is not the one who keeps control.
func SetGrants(ctx context.Context, q *store.Queries, scope int64, grants []Grant) error {
	return setGrants(ctx, q, scope, grants, true)
}

// SetReaders replaces a scope's grants with these, each at read: a scope
// that only says who may do one thing (who may answer a form,
// internal/forms), where nobody holds full control. Every grant must name
// someone who exists.
func SetReaders(ctx context.Context, q *store.Queries, scope int64, grants []Grant) error {
	for i := range grants {
		grants[i].Level = Read.String()
	}
	return setGrants(ctx, q, scope, grants, false)
}

// Merged is the whole list to set when one manager saves theirs: before is
// the list they were shown, want what they made of it. Only what they
// changed is changed; a grant another manager gave, took away or raised
// meanwhile stays as it is now. Without before (nil: a page from before
// this, or another client) it is want, as it always was. It holds the scope
// until the transaction ends, so two saves never work from one list.
func Merged(ctx context.Context, q *store.Queries, scope int64, before, want []Grant) ([]Grant, error) {
	if before == nil {
		return want, nil
	}
	if err := q.LockScope(ctx, scope); err != nil {
		return nil, err
	}
	now, err := Grants(ctx, q, scope)
	if err != nil {
		return nil, err
	}
	return merge(now, before, want), nil
}

// merge is now with the changes from before to want made to it.
func merge(now, before, want []Grant) []Grant {
	type holder struct {
		kind string
		id   int64
	}
	levels := func(gs []Grant) map[holder]string {
		m := make(map[holder]string, len(gs))
		for _, g := range gs {
			m[holder{g.Kind, g.ID}] = g.Level
		}
		return m
	}
	was, wanted, held := levels(before), levels(want), levels(now)
	out := []Grant{}
	for _, g := range now {
		h := holder{g.Kind, g.ID}
		// "" is no grant: a holder in neither list is another manager's.
		if wanted[h] == was[h] {
			out = append(out, g)
		} else if wanted[h] != "" {
			g.Level = wanted[h]
			out = append(out, g)
		}
	}
	for _, g := range want {
		h := holder{g.Kind, g.ID}
		if held[h] == "" && was[h] != g.Level {
			out = append(out, g)
		}
	}
	return out
}

// setGrants replaces a scope's grants; needFull: one must keep full
// control.
func setGrants(ctx context.Context, q *store.Queries, scope int64, grants []Grant, needFull bool) error {
	full := false
	for _, g := range grants {
		lv := ParseLevel(g.Level)
		if lv == None {
			return fault.Invalid("grant_level", "Unknown level")
		}
		who, err := q.PrincipalExists(ctx, store.PrincipalExistsParams{Kind: g.Kind, ID: g.ID})
		if err != nil {
			return err
		}
		if !who.Found {
			return fault.Invalid("grant_principal", "No such person, group or team")
		}
		full = full || lv == Full && !who.Disabled
	}
	if needFull && !full {
		return fault.Invalid("grant_owner", "Someone must keep full control")
	}
	if err := q.ClearGrants(ctx, scope); err != nil {
		return err
	}
	for _, g := range grants {
		if err := q.AddGrant(ctx, store.AddGrantParams{ScopeID: scope, Kind: g.Kind, PrincipalID: g.ID, Level: int16(ParseLevel(g.Level))}); err != nil {
			return err
		}
	}
	return nil
}

// Give adds or changes one grant (a new thing's maker: full control).
func Give(ctx context.Context, q *store.Queries, scope int64, kind string, principal int64, lv Level) error {
	return q.AddGrant(ctx, store.AddGrantParams{ScopeID: scope, Kind: kind, PrincipalID: principal, Level: int16(lv)})
}

// Levels is a person's level in each of these scopes (scopes that give
// them nothing are left out): one query, for things of no space and for
// lists of things across spaces.
func Levels(ctx context.Context, q *store.Queries, who Subject, scopes []int64) (map[int64]Level, error) {
	out := make(map[int64]Level, len(scopes))
	if len(scopes) == 0 {
		return out, nil
	}
	rows, err := q.LevelsIn(ctx, store.LevelsInParams{Scopes: scopes, UserID: who.ID, Guest: who.Guest})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ScopeID] = Level(r.Level)
	}
	return out, nil
}

// ScopeMember is someone a scope gives a level to, with the strongest level
// any of their grants gives: one row of a space's Members.
type ScopeMember struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Level    string `json:"level" enum:"read,edit,full"`
}

// People are the people a scope reaches through grants to them, their
// groups and teams, each once (ScopePeople): "everyone" is left out, as it
// is no list of people.
func People(ctx context.Context, q *store.Queries, scope int64) ([]ScopeMember, error) {
	rows, err := q.ScopePeople(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]ScopeMember, len(rows))
	for i, r := range rows {
		out[i] = ScopeMember{ID: r.ID, Username: r.Username, Name: r.Name, Level: Level(r.Level).String()}
	}
	return out, nil
}

// UsersAt are the people a scope gives at least a level to, by name, group
// or team (not "everyone": that is not a list of people): who is asked to
// approve, who hears of a change.
func UsersAt(ctx context.Context, q *store.Queries, scope int64, min Level) ([]int64, error) {
	return q.ScopeUsers(ctx, store.ScopeUsersParams{ScopeID: scope, MinLevel: int16(min)})
}
