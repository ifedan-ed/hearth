package spaces

import (
	"context"
	"strconv"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Asking to join: someone who opened a link to a space they are not in
// asks its managers to let them in (docs/decisions.md, "No access, and
// asking to join").
//
// A space nobody told them about must stay unknown to them, so asking
// says nothing about it: the answer is given before the space is looked
// for, and is the same whether the space is there, is not, was asked
// already, declined the person or has them in it. The count of requests
// is the person's, over every address they name. A decline is not told
// either (the managers see it on the request); an approval is, as from
// then on the space is theirs to see.

// JoinsPerDay is how often one person may ask, whatever they name: enough
// for anyone's first day, too few to work through addresses.
const JoinsPerDay = 20

// joinTimeout bounds the work after the answer.
const joinTimeout = time.Minute

var errTooManyJoins = fault.New(429, "too_many_requests", "Too many requests. Try again tomorrow.")

// AskToJoin asks the managers of the space at slug to let the person in.
// Guests are in Hearth for what was shared with them: they cannot ask.
func (s *Service) AskToJoin(ctx context.Context, actor Actor, slug string) error {
	if actor.Guest {
		return fault.Forbidden
	}
	if s.joins != nil {
		ok, err := s.joins.Allow(ctx, strconv.FormatInt(actor.ID, 10))
		if err != nil {
			// The managers are still told once per person (the table's key).
			s.log.WarnContext(ctx, "spaces: requests to join not counted", "err", err)
		} else if !ok {
			return errTooManyJoins
		}
	}
	s.later.Go(ctx, func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, joinTimeout)
		defer cancel()
		if err := s.askToJoin(ctx, actor, slug); err != nil {
			s.log.ErrorContext(ctx, "spaces: a request to join was not kept", "user", actor.ID, "err", err)
		}
	})
	return nil
}

// Wait waits for the requests to join being worked on (at shutdown, and
// in tests).
func (s *Service) Wait() { s.later.Wait() }

func (s *Service) askToJoin(ctx context.Context, actor Actor, slug string) error {
	var tells []func()
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		space, err := q.GetSpaceBySlug(ctx, slug)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		levels, err := acl.Levels(ctx, q, acl.Subject{ID: actor.ID}, []int64{space.ScopeID})
		if err != nil || levels[space.ScopeID] >= acl.Read {
			return err
		}
		n, err := q.AskToJoinSpace(ctx, store.AskToJoinSpaceParams{SpaceID: space.ID, UserID: actor.ID})
		if err != nil || n == 0 {
			return err
		}
		managers, err := acl.UsersAt(ctx, q, space.ScopeID, acl.Full)
		if err != nil {
			return err
		}
		for _, u := range managers {
			tell, err := s.notes.Notify(ctx, q, u, KindSpaces, actor.Name+" asks to join "+space.Title, "/spaces/"+space.Slug+"/members")
			if err != nil {
				return err
			}
			tells = append(tells, tell)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, tell := range tells {
		tell()
	}
	return nil
}

// JoinRequest is someone waiting to be let into a space.
type JoinRequest struct {
	ID       int64     `json:"id" doc:"The person"`
	Username string    `json:"username"`
	Name     string    `json:"name"`
	AskedAt  time.Time `json:"askedAt"`
}

// JoinRequests lists who asks to join a space, first come first (full
// control).
func (s *Service) JoinRequests(ctx context.Context, actor Actor, spaceID int64) ([]JoinRequest, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return nil, err
	}
	if err := acl.Need(a.at(), acl.Full); err != nil {
		return nil, err
	}
	rows, err := q.SpaceJoinRequests(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	out := make([]JoinRequest, len(rows))
	for i, r := range rows {
		out[i] = JoinRequest{ID: r.ID, Username: r.Username, Name: r.Name, AskedAt: r.AskedAt}
	}
	return out, nil
}

// DecideJoin answers someone's request to join (full control): approved,
// they get level (read or edit) in the space by name, unless they reach
// more by now, and are told; declined, nothing is said to them and their
// next request within 30 days reaches nobody. A request another manager
// answered meanwhile is not found.
func (s *Service) DecideJoin(ctx context.Context, actor Actor, spaceID, userID int64, approve bool, level string) error {
	lv := acl.ParseLevel(level)
	if approve && lv != acl.Read && lv != acl.Edit {
		return fault.Invalid("join_level", "Choose Can view or Can edit")
	}
	tell := func() {}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Full); err != nil {
			return err
		}
		if !approve {
			n, err := q.DeclineSpaceJoin(ctx, store.DeclineSpaceJoinParams{SpaceID: spaceID, UserID: userID})
			if err == nil && n == 0 {
				err = fault.NotFound
			}
			return err
		}
		n, err := q.ApproveSpaceJoin(ctx, store.ApproveSpaceJoinParams{SpaceID: spaceID, UserID: userID})
		if err != nil {
			return err
		}
		if n == 0 {
			return fault.NotFound
		}
		levels, err := acl.Levels(ctx, q, acl.Subject{ID: userID}, []int64{a.space.ScopeID})
		if err != nil {
			return err
		}
		if levels[a.space.ScopeID] < lv {
			if err := acl.Give(ctx, q, a.space.ScopeID, "user", userID, lv); err != nil {
				return err
			}
		}
		tell, err = s.notes.Notify(ctx, q, userID, KindSpaces, "You are now in "+a.space.Title, "/spaces/"+a.space.Slug)
		return err
	})
	if err != nil {
		return err
	}
	if approve {
		// Its libraries reach the person's Files, as after SetPermissions.
		s.files.Invalidate()
		s.files.Narrowed(ctx, files.Narrowing{All: true})
	}
	tell()
	return nil
}
