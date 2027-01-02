package files

import (
	"context"
	"strconv"

	"hearth/internal/db/store"
)

// DeleteHome removes everything a person's own storage holds, for good:
// their files, the trash and versions of them, their previews, the
// uploads they left unfinished, and the file rows (with them the shares,
// favourites, tags and comments on those files, which hang off the rows).
// The account itself is internal/users' to remove; this runs first, so a
// failure leaves an account that can be deleted again rather than bytes
// nobody owns. Running it twice is harmless.
func (s *Service) DeleteHome(ctx context.Context, userID int64) error {
	if err := s.removeStorage(ctx, homeKey(userID)); err != nil {
		return err
	}
	if err := s.primary.Remove(ctx, "users/"+strconv.FormatInt(userID, 10)); err != nil && mapStorageErr(err) != ErrNotFound {
		return err
	}
	if err := s.primary.Remove(ctx, "uploads/"+strconv.FormatInt(userID, 10)); err != nil && mapStorageErr(err) != ErrNotFound {
		return err
	}
	// Others' views of the files shared from here change.
	s.Invalidate()
	return nil
}

// removeStorage removes what belongs to one storage on the primary store
// apart from its own folder: its trash (bytes, versions and rows), the
// versions and previews of its files (kept by file id, outside the
// storage's folder), its file rows, and, once nothing that was moved
// elsewhere is still sealed under them, its at-rest encryption keys (so
// copies of its files in old backups cannot be opened either).
func (s *Service) removeStorage(ctx context.Context, key string) error {
	q := store.New(s.pool)
	trash, err := q.ListTrash(ctx, []string{key})
	if err != nil {
		return err
	}
	for _, it := range trash {
		if err := s.purge(ctx, it); err != nil {
			return err
		}
	}
	if err := s.removeFileData(ctx, key); err != nil {
		return err
	}
	if err := q.DeleteStorageEntries(ctx, key); err != nil {
		return err
	}
	return s.dropKeys(ctx, key)
}

// removeFileData removes the versions and previews of every file a
// storage's rows name.
func (s *Service) removeFileData(ctx context.Context, key string) error {
	ids, err := store.New(s.pool).EntryIDsOfStorage(ctx, key)
	if err != nil {
		return err
	}
	for _, id := range ids {
		for _, dir := range []string{"versions/", "previews/"} {
			if err := s.primary.Remove(ctx, dir+strconv.FormatInt(id, 10)); err != nil && mapStorageErr(err) != ErrNotFound {
				return err
			}
		}
	}
	return nil
}
