package files

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Retention and legal hold (docs/plans/organisations.md, O7), as the file
// tree keeps them. A person's own files' trash and their files' old
// versions are kept at least the longest keep_days of the policies
// covering them, and while a legal hold is on the person nothing of
// theirs is deleted for good: emptying the trash, deleting an item from
// it, the daily expiry and the versions' thinning all leave such items
// alone. Policies cover people, so this is their own files ("home:<id>");
// spaces' libraries keep Hearth's ordinary rules.
//
// The checks run only where something would be deleted for good: one
// statement for a trash item or a thinning that drops versions; the daily
// expiry judges every row in its own query (ExpiredTrashFree).

// Refusals of retention.
var (
	ErrHeld = fault.New(403, "legal_hold", "Your organisation keeps this: it cannot be deleted for good")
	ErrKept = fault.New(403, "kept", "Your organisation keeps deleted files for a while: this cannot be deleted for good yet")
)

// retention is what keeps a storage's deleted things: at least days, or
// for as long as held.
type retention struct {
	days int
	held bool
}

// keeps says whether something deleted (or set aside as a version) at
// when must stay now.
func (r retention) keeps(when, now time.Time) bool {
	return r.held || r.days > 0 && now.Before(when.Add(time.Duration(r.days)*24*time.Hour))
}

// retentionOf is a storage's retention: its person's, for their own
// files; its library's, for a space's library; none for any other
// storage.
func (s *Service) retentionOf(ctx context.Context, key string) (retention, error) {
	if strings.HasPrefix(key, "lib:") || strings.HasPrefix(key, "tf:") {
		r, err := store.New(s.pool).RetentionOfLibrary(ctx, key)
		if db.NotFound(err) {
			return retention{}, nil
		}
		return retention{days: int(r.KeepDays), held: r.Held}, err
	}
	id, ok := strings.CutPrefix(key, "home:")
	if !ok {
		return retention{}, nil
	}
	uid, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return retention{}, nil
	}
	r, err := store.New(s.pool).RetentionOf(ctx, uid)
	return retention{days: int(r.KeepDays), held: r.Held}, err
}

// mayPurge refuses to delete a trash item for good while retention keeps
// it.
func (s *Service) mayPurge(ctx context.Context, it store.TrashItem) error {
	r, err := s.retentionOf(ctx, it.OwnerKey)
	switch {
	case err != nil:
		return err
	case r.held:
		return ErrHeld
	case r.keeps(it.DeletedAt, time.Now()):
		return ErrKept
	}
	return nil
}

// versionsKept leaves out of drop the versions retention keeps: a version
// is kept from when it was set aside (its id is that time in
// microseconds).
func (s *Service) versionsKept(ctx context.Context, fileID int64, drop []int64) ([]int64, error) {
	e, err := store.New(s.pool).GetEntryByID(ctx, fileID)
	if err != nil {
		return nil, err
	}
	r, err := s.retentionOf(ctx, e.StorageKey)
	if err == nil && (strings.HasPrefix(e.StorageKey, "lib:") || strings.HasPrefix(e.StorageKey, "tf:")) {
		// Keep one copy of the exact approved content through successive
		// draft uploads, even in a library with no retention period; and
		// the content a check-out began with (the first set aside since),
		// for discarding it.
		var approved, checkedOut int64
		err = s.pool.QueryRow(ctx, `SELECT
			(SELECT coalesce(max(v.version_id), 0)
				FROM file_versions v JOIN space_approved_files a ON a.file_id = v.file_id
				WHERE v.file_id = $1 AND v.content_hash = a.content_hash),
			(SELECT coalesce(min(v.version_id), 0)
				FROM file_versions v JOIN space_doc_meta m ON m.file_id = v.file_id
				WHERE v.file_id = $1 AND v.version_id >= extract(epoch FROM m.checked_out_at) * 1000000)`, fileID).Scan(&approved, &checkedOut)
		if err == nil {
			drop = slices.DeleteFunc(drop, func(id int64) bool { return id == approved || id == checkedOut })
		}
	}
	if err != nil || (!r.held && r.days == 0) {
		return drop, err
	}
	now := time.Now()
	out := drop[:0]
	for _, vid := range drop {
		if !r.keeps(time.UnixMicro(vid), now) {
			out = append(out, vid)
		}
	}
	return out, nil
}
