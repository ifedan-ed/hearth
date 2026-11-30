package changes

import (
	"context"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// HaveHashes is the sync API's hash check (docs/sync-api.md section 12):
// for each hash, one file of the named mount that has those bytes now.
// It answers only within the mount, by the mount's own membership (its
// root, less the person's other mounts nested in it), so a person with a
// share learns nothing of the owner's other files. internal/files answers
// the storage's part; the trash and versions never answer (R20).
func (f *Feed) HaveHashes(ctx context.Context, u files.User, mount string, hashes [][]byte) ([]files.Have, error) {
	var out []files.Have
	err := f.settled(ctx, u, false, func(v *view, _ *store.Queries) error {
		m := v.byID[mount]
		if m == nil {
			return ErrNotFound
		}
		var err error
		out, err = f.d.Files.HaveHashes(ctx, m.key, m.rootPath, m.nested, hashes)
		return err
	})
	return out, err
}
