package orgpolicy

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/db/store"
)

// The sync feed's policy items (docs/sync-api.md 6.3 and 6.6 rule 10,
// changelog (q)). Under "required" the server refuses a plain folder at
// the top of a person's files with 403 e2ee_required (internal/files
// folderpolicy.go), and a sync device keeps such a folder listed as
// refused. Nothing it reads would tell it when retrying could succeed, so
// every change that moves a person's effective encryption policy puts an
// item with the new value into their home mount's feed, in the
// transaction of the change: the device sends its refused folders again
// once, on that item, and never on a timer.
//
// The shape of every writer of policies or of group memberships:
//
//	w, err := orgpolicy.WatchE2EE(ctx, q, scope) // first in the transaction
//	... the change ...
//	err = w.Tell(ctx, q)                         // last in the transaction
//
// WatchE2EE takes a transaction-scoped advisory lock first: two changes
// that each move one person's policy (everyone's policy lifted while the
// person leaves a group that also required it) would otherwise each read
// the other's state as it was before, both see "still required", and the
// person would hear nothing although nothing requires it any more. With
// the lock they run one after the other, and the second reads the first's
// result as its "before". The lock is never held with a storage's head
// already taken, and Tell takes the heads last, in key order, so the
// lock order of internal/files feed.go is kept.

// Scope says whose encryption policy a change can move: everyone, the
// members of one group, or the people named.
type Scope struct {
	Everyone bool
	// Group: the group's members as they are when read (before the change
	// for a group about to be deleted, after it for a membership added:
	// a watch reads them twice, so name the people too when they change).
	Group int64
	Users []int64
}

// E2EEWatch is the effective encryption policy of the people of a scope
// as it stood before a change, to compare with after it.
type E2EEWatch struct {
	scope  Scope
	before map[int64]string
}

// WatchE2EE reads the effective encryption policy of the people in scope,
// inside the change's transaction q and before the change: one statement,
// after the advisory lock that orders such changes.
func WatchE2EE(ctx context.Context, q *store.Queries, scope Scope) (*E2EEWatch, error) {
	if err := q.LockE2EECoverage(ctx); err != nil {
		return nil, err
	}
	before, err := e2eeOf(ctx, q, scope)
	if err != nil {
		return nil, err
	}
	return &E2EEWatch{scope: scope, before: before}, nil
}

// Tell reads the scope's policies again after the change and gives each
// person whose effective value moved a policy item in their home feed,
// all in one statement that takes their storages' heads in key order.
// Called last in the change's transaction, so the heads are held only to
// its commit.
func (w *E2EEWatch) Tell(ctx context.Context, q *store.Queries) error {
	after, err := e2eeOf(ctx, q, w.scope)
	if err != nil {
		return err
	}
	// Someone who left the scope with the change (their group deleted)
	// is covered by what remains: read them alone.
	var gone []int64
	for id := range w.before {
		if _, ok := after[id]; !ok {
			gone = append(gone, id)
		}
	}
	if len(gone) > 0 {
		rest, err := e2eeOf(ctx, q, Scope{Users: gone})
		if err != nil {
			return err
		}
		for id, mode := range rest {
			after[id] = mode
		}
	}
	type item struct {
		key  string
		user int64
		mode string
	}
	var items []item
	for id, mode := range after {
		if mode != w.before[id] {
			items = append(items, item{key: homeKey(id), user: id, mode: feedValue(mode)})
		}
	}
	if len(items) == 0 {
		return nil
	}
	// Key order, byte by byte, the order every writer takes heads in.
	slices.SortFunc(items, func(a, b item) int { return strings.Compare(a.key, b.key) })
	ids := make([]int64, len(items))
	modes := make([]string, len(items))
	for i, it := range items {
		ids[i], modes[i] = it.user, it.mode
	}
	return q.AddPolicyEvents(ctx, store.AddPolicyEventsParams{UserIds: ids, Modes: modes})
}

// e2eeOf is each covered person's effective encryption policy, by the
// same ranking Combine uses. A person in the scope with no policy is "".
func e2eeOf(ctx context.Context, q *store.Queries, scope Scope) (map[int64]string, error) {
	var group *int64
	if scope.Group != 0 {
		group = &scope.Group
	}
	users := scope.Users
	if users == nil {
		users = []int64{}
	}
	rows, err := q.E2EEOfPeople(ctx, store.E2EEOfPeopleParams{Everyone: scope.Everyone, UserIds: users, GroupID: group})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		mode := E2EENone
		for _, m := range r.Modes {
			if e2eeRank(m) > e2eeRank(mode) {
				mode = m
			}
		}
		out[r.ID] = mode
	}
	return out, nil
}

// homeKey is the storage key of a person's own files (internal/files
// names it so; this package cannot import files, which imports it).
func homeKey(userID int64) string { return "home:" + strconv.FormatInt(userID, 10) }

// feedValue is a policy as the feed names it: "off" for none.
func feedValue(mode string) string {
	if mode == E2EENone {
		return "off"
	}
	return mode
}
