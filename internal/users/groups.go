package users

import (
	"context"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/orgpolicy"
)

// GroupInfo is a group with its member count, its storage quota (bytes)
// and how long its members' meetings may last (minutes; -1: none for
// both, internal/quota), for the admin list.
type GroupInfo struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Members int64  `json:"members"`
	Quota   int64  `json:"quota"`
	// MeetingLimit is in minutes.
	MeetingLimit int64 `json:"meetingLimit"`
}

func groupTarget(id int64, name string) audit.Target {
	return audit.Target{Type: "group", ID: id, Name: name}
}

func cleanGroupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 {
		return "", fault.Invalid("group_name", "Use 1 to 64 characters")
	}
	return name, nil
}

func groupConflict(err error) error {
	if db.IsUniqueViolation(err) {
		return fault.Conflict("group_taken", "A group with this name exists")
	}
	return err
}

// ListGroups returns every group.
func (s *Service) ListGroups(ctx context.Context) ([]GroupInfo, error) {
	rows, err := store.New(s.pool).ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GroupInfo, len(rows))
	for i, r := range rows {
		out[i] = GroupInfo{ID: r.ID, Name: r.Name, Members: r.Members, Quota: -1, MeetingLimit: -1}
		if r.QuotaBytes != nil {
			out[i].Quota = *r.QuotaBytes
		}
		if r.MeetingMinutes != nil {
			out[i].MeetingLimit = *r.MeetingMinutes
		}
	}
	return out, nil
}

// CreateGroup makes a group.
func (s *Service) CreateGroup(ctx context.Context, actor audit.Actor, name string) (GroupInfo, error) {
	name, err := cleanGroupName(name)
	if err != nil {
		return GroupInfo{}, err
	}
	var out GroupInfo
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		g, err := q.CreateGroup(ctx, name)
		if err != nil {
			return groupConflict(err)
		}
		out = GroupInfo{ID: g.ID, Name: g.Name, Quota: -1, MeetingLimit: -1}
		return audit.Record(ctx, q, actor, audit.GroupCreated, groupTarget(g.ID, g.Name), nil)
	})
	return out, err
}

// RenameGroup renames a group.
func (s *Service) RenameGroup(ctx context.Context, actor audit.Actor, id int64, name string) error {
	name, err := cleanGroupName(name)
	if err != nil {
		return err
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		g, err := q.GetGroup(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		if err := q.RenameGroup(ctx, store.RenameGroupParams{ID: id, Name: name}); err != nil {
			return groupConflict(err)
		}
		return audit.Record(ctx, q, actor, audit.GroupRenamed, groupTarget(id, name), map[string]any{"from": g.Name})
	})
}

// DeleteGroup removes a group (its members keep their accounts).
func (s *Service) DeleteGroup(ctx context.Context, actor audit.Actor, id int64) error {
	var members []int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// The group's policy goes with it (its row cascades): its members
		// may be covered by less now (orgpolicy e2eefeed.go).
		watch, err := orgpolicy.WatchE2EE(ctx, q, orgpolicy.Scope{Group: id})
		if err != nil {
			return err
		}
		g, err := q.GetGroup(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		rows, err := q.ListGroupMembers(ctx, id)
		if err != nil {
			return err
		}
		for _, m := range rows {
			members = append(members, m.ID)
		}
		if err := q.DeleteGroup(ctx, id); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, actor, audit.GroupDeleted, groupTarget(id, g.Name), nil); err != nil {
			return err
		}
		return watch.Tell(ctx, q)
	})
	if err == nil {
		s.tellLeftGroups(ctx, members)
	}
	return err
}

// OnLeftGroups adds a listener of people who are in fewer groups than
// before (taken out of one, or its group deleted): the group's security
// policy no longer covers them. It must not fail. Called at start-up
// only.
func (s *Service) OnLeftGroups(f func(ctx context.Context, users []int64)) {
	s.leftGroups = append(s.leftGroups, f)
}

// OnJoinedGroups adds a listener of people added to a group: a group's
// security policy now covers them (internal/app raises the policy
// version, so their sessions take its limits). It must not fail. Called
// at start-up only.
func (s *Service) OnJoinedGroups(f func(ctx context.Context, users []int64)) {
	s.joinedGroups = append(s.joinedGroups, f)
}

func (s *Service) tellJoinedGroups(ctx context.Context, users []int64) {
	ctx = context.WithoutCancel(ctx)
	for _, f := range s.joinedGroups {
		f(ctx, users)
	}
}

// tellLeftGroups calls the listeners with users, after the change is saved.
func (s *Service) tellLeftGroups(ctx context.Context, users []int64) {
	if len(users) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	for _, f := range s.leftGroups {
		f(ctx, users)
	}
}

// GroupMember is a member of a group as its admin screen lists them.
type GroupMember struct {
	Person
	// Admin: one of the group's admins (SetGroupAdmin).
	Admin bool `json:"admin"`
}

// GroupMembers lists a group's members.
func (s *Service) GroupMembers(ctx context.Context, id int64) ([]GroupMember, error) {
	q := store.New(s.pool)
	if _, err := q.GetGroup(ctx, id); db.NotFound(err) {
		return nil, fault.NotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := q.ListGroupMembers(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]GroupMember, len(rows))
	for i, r := range rows {
		out[i] = GroupMember{Person: Person{ID: r.ID, Username: r.Username, DisplayName: r.DisplayName}, Admin: r.Manager}
	}
	return out, nil
}

// SetGroupAdmin makes a member one of a group's admins, or no longer
// one. A group's admins may invite people into it (invites.go) and do
// nothing else an admin does.
func (s *Service) SetGroupAdmin(ctx context.Context, actor audit.Actor, groupID, userID int64, on bool) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		g, err := q.GetGroup(ctx, groupID)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		row, err := load(ctx, q, userID)
		if err != nil {
			return err
		}
		if row.Kind == KindGuest && on {
			return fault.Invalid("guest_admin", "Guests cannot be admins")
		}
		n, err := q.SetGroupManager(ctx, store.SetGroupManagerParams{GroupID: groupID, UserID: userID, Manager: on})
		if err != nil {
			return err
		}
		if n == 0 {
			return fault.Invalid("not_member", "Not a member of this group")
		}
		return audit.Record(ctx, q, actor, audit.GroupAdminChanged, groupTarget(groupID, g.Name),
			map[string]any{"user": row.Username, "admin": on})
	})
}
