// Package teams is Hearth's teams, as Nextcloud's Teams (once Circles):
// groups that people make and run themselves, without an admin, for sharing
// with a set of people.
//
// Roles: an owner runs the team (renames, deletes, appoints admins);
// admins add and remove members; members belong. A team always has an
// owner. Guests may be members, which is how something is shared with a
// guest, but never admins or owners, and cannot make teams.
package teams

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
)

// Roles in a team.
const (
	Owner  = "owner"
	Admin  = "admin"
	Member = "member"
)

// rank orders roles: a higher rank may manage a lower one.
var rank = map[string]int{Member: 1, Admin: 2, Owner: 3}

// Team as the API shows it to a member.
type Team struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Role        string    `json:"role" enum:"owner,admin,member"`
	Members     int64     `json:"members"`
	CreatedAt   time.Time `json:"createdAt"`
}

// MemberInfo is one member of a team.
type MemberInfo struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Guest       bool   `json:"guest"`
	Role        string `json:"role" enum:"owner,admin,member"`
}

// Actor is who is acting: their id, name and whether they are a guest.
type Actor struct {
	ID    int64
	Name  string
	Guest bool
}

// Service manages teams.
type Service struct {
	pool  *pgxpool.Pool
	notes *notifications.Service
	// made is told of each new team inside the transaction that makes it
	// (Spaces makes the team's space); nil: nothing more is made.
	made MadeHook
	// left is told of people who left teams, after it is saved; nil:
	// nobody listens.
	left LeftHook
	// changed is told who a committed change concerns (none: everyone),
	// so Files rebuilds their trees at once: a team's space's library is
	// in every member's files (internal/app gives files.Invalidate).
	changed func(userIDs ...int64)
}

// LeftHook hears of people who are in fewer teams than before (taken
// out, or their team deleted): what was shared with the team is no longer
// theirs (internal/app passes it to Files' Narrowed). It must not fail.
type LeftHook func(ctx context.Context, users []int64)

// OnLeft sets the LeftHook. Called at start-up only.
func (s *Service) OnLeft(h LeftHook) { s.left = h }

// tellLeft calls the LeftHook, if any, with users.
func (s *Service) tellLeft(ctx context.Context, users []int64) {
	if s.left != nil && len(users) > 0 {
		s.left(context.WithoutCancel(ctx), users)
	}
}

// MadeHook is told of a new team in the team's own transaction, so what
// it makes (the team's space) exists exactly when the team does.
type MadeHook func(ctx context.Context, q *store.Queries, teamID int64, name, description string, creator *int64) error

// OnMade sets the hook for new teams (internal/app, at start-up).
func (s *Service) OnMade(h MadeHook) { s.made = h }

// OnChanged sets what is told of a committed change of a team or its
// members (internal/app, at start-up).
func (s *Service) OnChanged(h func(userIDs ...int64)) { s.changed = h }

// tell passes a committed change on, when someone listens.
func (s *Service) tell(err error, userIDs ...int64) error {
	if err == nil && s.changed != nil {
		s.changed(userIDs...)
	}
	return err
}

// New makes the Service.
func New(pool *pgxpool.Pool, notes *notifications.Service) *Service {
	return &Service{pool: pool, notes: notes}
}

func clean(name, description string) (string, string, error) {
	name, description = strings.TrimSpace(name), strings.TrimSpace(description)
	if name == "" || len([]rune(name)) > 64 {
		return "", "", fault.Invalid("team_name", "Use 1 to 64 characters")
	}
	if len([]rune(description)) > 500 {
		return "", "", fault.Invalid("team_description", "Use at most 500 characters")
	}
	return name, description, nil
}

// roleOf is actor's role in team, or a 404 when they are not in it: a team
// one is not in does not exist, as far as one can tell.
func roleOf(ctx context.Context, q *store.Queries, team, user int64) (string, error) {
	role, err := q.TeamRole(ctx, store.TeamRoleParams{TeamID: team, UserID: user})
	if db.NotFound(err) {
		return "", fault.NotFound
	}
	return role, err
}

// Mine lists the teams actor is in.
func (s *Service) Mine(ctx context.Context, userID int64) ([]Team, error) {
	rows, err := store.New(s.pool).TeamsOfUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Team, len(rows))
	for i, r := range rows {
		out[i] = Team{ID: r.ID, Name: r.Name, Description: r.Description, Role: r.Role, Members: r.Members, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// Create makes a team with actor as its owner.
func (s *Service) Create(ctx context.Context, actor Actor, name, description string) (Team, error) {
	if actor.Guest {
		return Team{}, fault.Forbidden
	}
	name, description, err := clean(name, description)
	if err != nil {
		return Team{}, err
	}
	var out Team
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, err := q.CreateTeam(ctx, store.CreateTeamParams{Name: name, Description: description, CreatedBy: &actor.ID})
		if err != nil {
			return err
		}
		out = Team{ID: t.ID, Name: t.Name, Description: t.Description, Role: Owner, Members: 1, CreatedAt: t.CreatedAt}
		if err := q.UpsertTeamMember(ctx, store.UpsertTeamMemberParams{TeamID: t.ID, UserID: actor.ID, Role: Owner}); err != nil {
			return err
		}
		if s.made != nil {
			return s.made(ctx, q, t.ID, t.Name, t.Description, &actor.ID)
		}
		return nil
	})
	return out, s.tell(err, actor.ID)
}

// Get returns a team actor is in, with its members.
func (s *Service) Get(ctx context.Context, actor Actor, id int64) (Team, []MemberInfo, error) {
	q := store.New(s.pool)
	role, err := roleOf(ctx, q, id, actor.ID)
	if err != nil {
		return Team{}, nil, err
	}
	t, err := q.GetTeam(ctx, id)
	if err != nil {
		return Team{}, nil, err
	}
	rows, err := q.ListTeamMembers(ctx, id)
	if err != nil {
		return Team{}, nil, err
	}
	members := make([]MemberInfo, len(rows))
	for i, r := range rows {
		members[i] = MemberInfo{ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, Guest: r.Kind == "guest", Role: r.Role}
	}
	return Team{ID: t.ID, Name: t.Name, Description: t.Description, Role: role, Members: int64(len(rows)), CreatedAt: t.CreatedAt}, members, nil
}

// Update renames a team or changes its description (owner or admin).
func (s *Service) Update(ctx context.Context, actor Actor, id int64, name, description string) error {
	name, description, err := clean(name, description)
	if err != nil {
		return err
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		role, err := roleOf(ctx, q, id, actor.ID)
		if err != nil {
			return err
		}
		if rank[role] < rank[Admin] {
			return fault.Forbidden
		}
		return q.UpdateTeam(ctx, store.UpdateTeamParams{ID: id, Name: name, Description: description})
	})
}

// errSpaceHeld: the team's space is under a legal hold.
var errSpaceHeld = fault.New(409, "legal_hold", "Your organisation keeps this team's space: the team cannot be deleted")

// Delete removes a team (owner only).
func (s *Service) Delete(ctx context.Context, actor Actor, id int64) error {
	var members []int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		role, err := roleOf(ctx, q, id, actor.ID)
		if err != nil {
			return err
		}
		if role != Owner {
			return fault.Forbidden
		}
		// The team's space goes with it: not while an admin holds it (O7).
		if held, err := q.TeamSpaceHeld(ctx, &id); err != nil || held {
			if err != nil {
				return err
			}
			return errSpaceHeld
		}
		rows, err := q.ListTeamMembers(ctx, id)
		if err != nil {
			return err
		}
		for _, m := range rows {
			members = append(members, m.ID)
		}
		return q.DeleteTeam(ctx, id)
	})
	if err == nil {
		s.tellLeft(ctx, members)
	}
	return s.tell(err, members...)
}

// SetMember adds someone to a team or changes their role. Admins add and
// remove members; only owners appoint admins and owners, and change an
// existing admin's or owner's role. Guests can only be members. The last
// owner cannot be demoted.
func (s *Service) SetMember(ctx context.Context, actor Actor, id, userID int64, role string) error {
	if rank[role] == 0 {
		return fault.Invalid("team_role", "Unknown role")
	}
	var announce func()
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		mine, err := roleOf(ctx, q, id, actor.ID)
		if err != nil {
			return err
		}
		target, err := q.GetUser(ctx, userID)
		if db.NotFound(err) || (err == nil && target.DisabledAt != nil) {
			return fault.Invalid("user_unknown", "Unknown person")
		}
		if err != nil {
			return err
		}
		if target.Kind == "guest" && role != Member {
			return fault.Invalid("guest_role", "Guests can only be members")
		}
		current, err := q.TeamRole(ctx, store.TeamRoleParams{TeamID: id, UserID: userID})
		isNew := db.NotFound(err)
		if err != nil && !isNew {
			return err
		}
		switch {
		case rank[mine] < rank[Admin]:
			return fault.Forbidden
		case rank[role] > rank[Member] && mine != Owner:
			return fault.Forbidden
		case !isNew && rank[current] > rank[Member] && mine != Owner:
			return fault.Forbidden
		}
		if current == Owner && role != Owner {
			if err := lastOwner(ctx, q, id); err != nil {
				return err
			}
		}
		if err := q.UpsertTeamMember(ctx, store.UpsertTeamMemberParams{TeamID: id, UserID: userID, Role: role}); err != nil {
			return err
		}
		if isNew {
			t, err := q.GetTeam(ctx, id)
			if err != nil {
				return err
			}
			announce, err = s.notes.Notify(ctx, q, userID, notifications.KindTeam, actor.Name+" added you to the team "+t.Name, "/teams/"+strconv.FormatInt(id, 10))
			return err
		}
		return nil
	})
	if err == nil && announce != nil {
		announce()
	}
	return s.tell(err, userID)
}

// lastOwner refuses to take away the team's only owner.
func lastOwner(ctx context.Context, q *store.Queries, team int64) error {
	n, err := q.CountTeamOwners(ctx, team)
	if err != nil {
		return err
	}
	if n <= 1 {
		return fault.Conflict("last_owner", "A team needs an owner")
	}
	return nil
}

// RemoveMember takes someone out of a team; anyone may leave. Admins
// remove members, owners anyone; the last owner cannot leave.
func (s *Service) RemoveMember(ctx context.Context, actor Actor, id, userID int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		mine, err := roleOf(ctx, q, id, actor.ID)
		if err != nil {
			return err
		}
		theirs, err := q.TeamRole(ctx, store.TeamRoleParams{TeamID: id, UserID: userID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		if userID != actor.ID && (rank[mine] < rank[Admin] || (rank[theirs] > rank[Member] && mine != Owner)) {
			return fault.Forbidden
		}
		if theirs == Owner {
			if err := lastOwner(ctx, q, id); err != nil {
				return err
			}
		}
		return q.RemoveTeamMember(ctx, store.RemoveTeamMemberParams{TeamID: id, UserID: userID})
	})
	if err == nil {
		s.tellLeft(ctx, []int64{userID})
	}
	return s.tell(err, userID)
}

// Brief is a team's name and size, for admins picking teams.
type Brief struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Members int64  `json:"members"`
}

// All lists every team (admins only: internal/httpapi).
func (s *Service) All(ctx context.Context) ([]Brief, error) {
	rows, err := store.New(s.pool).ListAllTeams(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Brief, len(rows))
	for i, r := range rows {
		out[i] = Brief{ID: r.ID, Name: r.Name, Members: r.Members}
	}
	return out, nil
}
