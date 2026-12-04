package files

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/storage"
)

// The store's mark: proof that the primary store is the store.
//
// Hearth records what it finds on a backend: a file that is no longer
// there is removed from the cache for good, and its shares, favourites,
// tags, versions and comments go with its row, while every sync client is
// told it was deleted. That is right for a file someone removed by hand,
// and a disaster when the whole store is not there: a disk that was not
// mounted (the container then sees an empty folder), STORAGE_DIR pointed
// elsewhere, a bucket emptied, a database restored before its files. A
// storage's own folder that is missing reads as an empty folder (it is
// made on first write, storage.Sub), so one listing of a person's files
// would then drop everything they have.
//
// So the store carries a mark, a small file at its top (as Nextcloud's
// data folder carries .ncdata), and "not there" counts as "gone" only
// while the mark is there:
//
//   - ClaimStore, at start: a store without the mark is given it when
//     that is safe (the database lists nothing in it yet, or the store
//     holds its folders: an installation from before the mark).
//     Otherwise the program does not start, and says why.
//   - storeThere, while running: asked before rows are removed because
//     the backend no longer has them (cache.go reconcileHeld, a move's
//     missing source, a delete of what is not there). Without the mark
//     nothing is removed and the request answers 503.
//
// The mark is in every backup of the store, so a restored store has it.

// StoreMark is the mark's name at the top of the primary store.
const StoreMark = ".hearth-store"

// storeMarkText is what the file says to whoever finds it.
const storeMarkText = "This file marks the folder as Hearth's file store. Do not delete it:\n" +
	"without it Hearth does not start, so that a disk that is not mounted\n" +
	"is never mistaken for a store whose files were all deleted.\n"

// storeFolders are the folders of the primary store that hold what the
// database lists: people's files, team folders and libraries.
var storeFolders = []string{"users", "teamfolders", "sites"}

// ErrStoreAway refuses to record files as gone while the primary store
// itself is not there (its mark is missing).
var ErrStoreAway = &fault.Error{Status: 503, Code: "store_away", Message: "The file store is not available right now",
	RetryAfter: 30 * time.Second}

// ClaimStore proves primary is the store the database describes, marking
// it when it has no mark yet and that is safe. An error means the program
// must not run on it: the database lists files and the store is empty.
func ClaimStore(ctx context.Context, pool *pgxpool.Pool, primary storage.Backend) error {
	switch _, err := primary.Stat(ctx, StoreMark); {
	case err == nil:
		return nil
	case !errors.Is(err, storage.ErrNotFound):
		return fmt.Errorf("files: the store's mark (%s) could not be read: %w", StoreMark, err)
	}
	listed, err := store.New(pool).PrimaryStoreListed(ctx)
	if err != nil {
		return err
	}
	if listed {
		held := false
		for _, dir := range storeFolders {
			if _, err := primary.Stat(ctx, dir); err == nil {
				held = true
				break
			} else if !errors.Is(err, storage.ErrNotFound) {
				return fmt.Errorf("files: the store could not be read: %w", err)
			}
		}
		if !held {
			return fmt.Errorf("files: the file store is empty, but the database lists files in it: the disk is probably not mounted, "+
				"or the storage setting points somewhere else. Nothing was changed. If the store really is meant to be empty "+
				"(the files are lost, or will be restored into it while Hearth runs), create an empty file named %s at its top and start again", StoreMark)
		}
	}
	if _, err := primary.Write(ctx, StoreMark, strings.NewReader(storeMarkText), int64(len(storeMarkText))); err != nil {
		return fmt.Errorf("files: the store could not be marked (%s): %w", StoreMark, err)
	}
	return nil
}

// onPrimary says whether a storage's files are in the primary store.
func onPrimary(key string) bool {
	_, ok := StoragePrefix(key)
	return ok || inTrash(key)
}

// storeThere is asked before a row of storage key is removed because the
// backend no longer has its file: nil while the store's mark is there (or
// the storage is not on the primary store, whose far sides fail aloud),
// ErrStoreAway while it is not. One Stat, on a path taken only when
// something is about to be removed.
func (s *Service) storeThere(ctx context.Context, key string) error {
	if !onPrimary(key) {
		return nil
	}
	switch _, err := s.primary.Stat(ctx, StoreMark); {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrNotFound):
		s.log.ErrorContext(ctx, "files: the store's mark is missing: nothing is recorded as deleted until it is back", "mark", StoreMark, "storage", key)
		return ErrStoreAway
	default:
		return mapStorageErr(err)
	}
}
