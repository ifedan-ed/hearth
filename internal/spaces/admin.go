package spaces

import (
	"context"

	"hearth/internal/acl"
	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Administration, Spaces (sharing step S5): every space with its managers,
// its libraries' size and quota. It replaces the admins' Team folders page:
// team folders are spaces now, and a quota stays on the library. Admins do
// not see inside a space from here; they set quotas, add a manager to a
// space nobody manages any more, and delete a space that is no team's.

// AdminSpace is one space as Administration lists it.
type AdminSpace struct {
	ID       int64  `json:"id"`
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	TeamName string `json:"teamName,omitempty"`
	// Managers are the names of everyone with Can manage on the space:
	// people by name, and a team's owners and admins as "<team> owners".
	Managers  []string       `json:"managers"`
	Libraries []AdminLibrary `json:"libraries"`
}

// AdminLibrary is one library's use and quota.
type AdminLibrary struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Used  int64  `json:"used"`
	Quota int64  `json:"quota"` // -1: none
}

// AdminList is every space, by title.
func (s *Service) AdminList(ctx context.Context) ([]AdminSpace, error) {
	q := store.New(s.pool)
	rows, err := q.AdminSpaces(ctx)
	if err != nil {
		return nil, err
	}
	libs, err := q.AdminLibraries(ctx)
	if err != nil {
		return nil, err
	}
	bySpace := map[int64][]AdminLibrary{}
	for _, l := range libs {
		quota := int64(-1)
		if l.QuotaBytes != nil {
			quota = *l.QuotaBytes
		}
		bySpace[l.SpaceID] = append(bySpace[l.SpaceID], AdminLibrary{ID: l.ID, Title: l.Title, Used: l.Used, Quota: quota})
	}
	out := make([]AdminSpace, len(rows))
	for i, r := range rows {
		out[i] = AdminSpace{ID: r.ID, Slug: r.Slug, Title: r.Title, TeamName: r.TeamName, Managers: r.Managers,
			Libraries: bySpace[r.ID]}
		if out[i].Managers == nil {
			out[i].Managers = []string{}
		}
		if out[i].Libraries == nil {
			out[i].Libraries = []AdminLibrary{}
		}
	}
	return out, nil
}

// SetLibraryQuota sets a library's quota in bytes (-1: none).
func (s *Service) SetLibraryQuota(ctx context.Context, actor audit.Actor, id, quota int64) error {
	var qb *int64
	if quota >= 0 {
		qb = &quota
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		l, err := q.LibraryByID(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		if err := q.SetLibraryQuota(ctx, store.SetLibraryQuotaParams{ID: id, QuotaBytes: qb}); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SpaceQuotaChanged, spaceTarget(l.SpaceID, l.SpaceTitle),
			map[string]any{"library": id, "quota": quota})
	})
	if err == nil {
		s.files.Invalidate()
	}
	return err
}

// AddManager gives a person Can manage on a space: the way back into a
// space whose managers have all left (a team folder's space starts with
// none). Guests cannot manage.
func (s *Service) AddManager(ctx context.Context, actor audit.Actor, spaceID, userID int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		space, err := q.GetSpace(ctx, spaceID)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		u, err := q.GetUser(ctx, userID)
		if db.NotFound(err) || (err == nil && u.Kind == "guest") {
			return fault.Invalid("manager", "No such member")
		}
		if err != nil {
			return err
		}
		if err := acl.Give(ctx, q, space.ScopeID, "user", userID, acl.Full); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SpaceManagerAdded, spaceTarget(space.ID, space.Title),
			map[string]any{"user": userID})
	})
	if err == nil {
		s.files.Invalidate()
	}
	return err
}

// AdminDelete deletes a space that is no team's, with its libraries' files
// (removed for good by the sweep), as an admin. A team's space goes with
// its team.
func (s *Service) AdminDelete(ctx context.Context, actor audit.Actor, spaceID int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		space, err := q.GetSpace(ctx, spaceID)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		if space.TeamID != nil {
			return fault.Conflict("team_space", "A team's space is deleted with its team")
		}
		if held, err := q.SpaceHeld(ctx, spaceID); err != nil || held {
			if err != nil {
				return err
			}
			return ErrSpaceHeld
		}
		if err := s.librariesDeletable(ctx, q, spaceID, actor.ID); err != nil {
			return err
		}
		if err := q.DeleteSpacePublicLinks(ctx, spaceID); err != nil {
			return err
		}
		if err := q.DeleteSpace(ctx, spaceID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SpaceDeleted, spaceTarget(space.ID, space.Title), nil)
	})
	if err == nil {
		s.files.Invalidate()
		s.sweepSoon(ctx)
		s.changed(ctx, Change{SpaceID: spaceID, Gone: true})
	}
	return err
}

func spaceTarget(id int64, title string) audit.Target {
	return audit.Target{Type: "space", ID: id, Name: title}
}
