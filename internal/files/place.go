package files

import (
	"context"
	"slices"
	"strings"

	"hearth/internal/db/store"
)

// PlaceShare puts a share that reaches u into u's files, at the top, under
// its own name (with " (2)", " (3)"... when the name is taken there): Add
// to My files under Files' Shared (docs/plans/sharing-and-sites.md, step
// S6). It is the same share_mounts row the mount table has always kept,
// so from then on the share is a mount like any other, for the web, WebDAV
// and sync clients alike (their mounts answer changes by itself, as when
// a share appeared before). A share already placed answers where it is; a
// share removed from one's files (hidden) comes back.
func (s *Service) PlaceShare(ctx context.Context, u User, shareID int64) (Node, error) {
	// The table first: it places a share that goes into u's files at once
	// (share_prefs), so the rows read next say where, and the share is not
	// placed a second time beside itself.
	mounts, err := s.mountsOf(ctx, u)
	if err != nil {
		return Node{}, err
	}
	q := store.New(s.pool)
	rows, err := s.SharesFor(ctx, q, u.ID)
	if err != nil {
		return Node{}, err
	}
	var sh *Reaching
	var others []int64 // the item's further shares
	for i, r := range rows {
		if r.ID == shareID || slices.ContainsFunc(r.Others, func(o store.SharesForUserRow) bool { return o.ID == shareID }) {
			sh = &rows[i]
			for _, o := range r.Others {
				others = append(others, o.ID)
			}
		}
	}
	if sh == nil {
		return Node{}, ErrNotFound
	}
	if len(others) > 0 {
		// Those left with it count again.
		if err := q.ForgetShareMounts(ctx, store.ForgetShareMountsParams{UserID: u.ID, ShareIds: others}); err != nil {
			return Node{}, err
		}
	}
	if !sh.Hidden && sh.MountPath != nil && *sh.MountPath != "" {
		if n, err := s.Stat(ctx, u, "/"+strings.Trim(*sh.MountPath, "/")); err == nil {
			return n, nil
		}
	}
	taken := takenPoints(mounts, nil)
	// The first free name, judged and recorded under a hold of it, so a
	// write of that name at the same moment either comes first (and the
	// share takes the next name) or is refused (placement.go).
	point, err := s.placeMount(ctx, u, "", mountName(sh.ItemName), true, taken, func(ctx context.Context, q *store.Queries, point string) error {
		return q.SetShareMount(ctx, store.SetShareMountParams{ShareID: sh.ID, UserID: u.ID, Path: point})
	})
	if err != nil {
		return Node{}, err
	}
	s.Invalidate(u.ID)
	return s.Stat(ctx, u, "/"+point)
}

// takenPoints are the names the placed mounts of a table hold, in lower
// case, but for the mount except (the one being moved).
func takenPoints(ms []*mount, except *mount) map[string]bool {
	taken := map[string]bool{PendingRoot: true, SpaceRoot: true}
	for _, m := range ms {
		if m.point != "" && !m.pending && m != except {
			taken[strings.ToLower(m.point)] = true
		}
	}
	return taken
}

// PlaceArrivals places at once whatever mounts of u have arrived and are
// not placed yet (a share from another server just accepted), so the
// answer that follows already says where they are. The mount table does
// the placing (buildMounts), as it would on u's next request.
func (s *Service) PlaceArrivals(ctx context.Context, u User) error {
	s.Invalidate(u.ID)
	_, err := s.mountsOf(ctx, u)
	return err
}
