package shares

import (
	"context"
	"errors"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Shares made on the strength of other shares. Someone whose share
// includes "May share on" can share the item, or anything in it, with
// others and by link. Such a share is its maker's word and must not
// outlive it: when the share that reached the maker is removed, narrowed
// or expires, what the maker shared on from it is judged again against
// what the maker still holds (files.RightsOf), and removed or narrowed to
// match, and so on down the chain. Links are judged at every opening too
// (public.go, open), which also covers the ways access ends that pass no
// share's hands (a group left, a file moved out of the shared folder).

// narrowed is a share's rights within what its maker holds now, and
// whether a share remains: one always includes reading, except an
// upload-only drop (capPerm).
func narrowed(perm, held files.Perm) (files.Perm, bool) {
	perm &= held
	return perm, perm.Has(files.PermRead) || perm == files.PermCreate
}

// settleDepth bounds a chain of reshares followed in one go.
const settleDepth = 32

// settle judges again what the people in who shared on from row, after
// row was removed or narrowed and their mount tables dropped. It never
// fails the change that caused it: what cannot be judged now is logged,
// and a link is judged again when it is opened.
func (s *Service) settle(ctx context.Context, row store.Share, who []int64) {
	if len(who) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	e, err := store.New(s.pool).GetEntryByID(ctx, row.FileID)
	if err != nil {
		// The item itself is gone: its shares went with it.
		return
	}
	s.settleUnder(ctx, e.StorageKey, e.Path, who, map[int64]bool{row.ID: true}, 0)
}

// settleUnder is settle for the item at path of storage key: each share
// the makers hold on it or inside it, and then what its recipients made
// of that.
func (s *Service) settleUnder(ctx context.Context, key, path string, makers []int64, seen map[int64]bool, depth int) {
	if len(makers) == 0 || depth > settleDepth {
		return
	}
	q := store.New(s.pool)
	rows, err := q.ResharesUnder(ctx, store.ResharesUnderParams{Makers: makers, StorageKey: key, Path: path})
	if err != nil {
		s.log.WarnContext(ctx, "shares: reshares not judged again", "storage", key, "path", path, "err", err)
		return
	}
	for _, r := range rows {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		held, err := s.files.RightsOf(ctx, files.User{ID: r.OwnerID}, r.FileID)
		if err != nil && !errors.Is(err, files.ErrNotFound) {
			s.log.WarnContext(ctx, "shares: a reshare not judged again", "share", r.ID, "err", err)
			continue
		}
		perm, keep := narrowed(files.Perm(r.Permissions), held)
		keep = keep && err == nil && held.Has(files.PermShare)
		if keep && perm == files.Perm(r.Permissions) {
			// As it was: nothing made from it changes either.
			continue
		}
		who, _ := q.ShareRecipients(ctx, r.ID)
		if keep {
			err = q.SetSharePermissions(ctx, store.SetSharePermissionsParams{ID: r.ID, Permissions: int32(perm)})
		} else {
			err = s.drop(ctx, r.ID)
		}
		if err != nil {
			s.log.WarnContext(ctx, "shares: a reshare not removed or narrowed", "share", r.ID, "err", err)
			continue
		}
		s.files.Invalidate(who...)
		s.files.Narrowed(ctx, files.Narrowing{Entries: []int64{r.FileID}})
		s.settleUnder(ctx, key, r.ItemPath, who, seen, depth+1)
	}
}

// drop deletes a share by its id, telling the other server of a
// federated one.
func (s *Service) drop(ctx context.Context, id int64) error {
	q := store.New(s.pool)
	row, err := q.GetShare(ctx, id)
	if err != nil {
		return err
	}
	if err := q.DeleteShare(ctx, id); err != nil {
		return err
	}
	if row.ShareType == TypeRemote {
		s.notifyRemoteUnshare(ctx, row)
	}
	return nil
}
