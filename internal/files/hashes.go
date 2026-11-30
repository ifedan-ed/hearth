package files

import (
	"context"

	"hearth/internal/db/store"
)

// HaveHashes: which of these contents a part of a storage holds now
// (docs/sync-api.md 11.3 and section 12). The sync API's hash check asks
// it for one mount (internal/changes); Photos' check is to ask it for a
// person's files. One file is named per hash found; hashes nobody has are
// absent.
//
// It answers for current files only, for good (R20): a file in the trash
// has moved to the trash item's own storage key, and a version's bytes are
// rows of file_versions, so neither is ever found. A file whose hash is not
// known yet is not found either. The answer is a hint, true when it was
// read: the copy that may follow carries the hash as its condition.

// HashesMax bounds the hashes of one check (the sync API's hashesMax).
const HashesMax = 1000

// Have is one file that holds a content asked for.
type Have struct {
	Hash []byte
	ID   int64
	Size int64
}

// HaveHashes looks in storage key at or below root ("" for the whole
// storage), leaving out the subtrees below the paths in nested.
func (s *Service) HaveHashes(ctx context.Context, key, root string, nested []string, hashes [][]byte) ([]Have, error) {
	if len(hashes) == 0 {
		return []Have{}, nil
	}
	if nested == nil {
		nested = []string{}
	}
	rows, err := store.New(s.pool).HaveHashes(ctx, store.HaveHashesParams{StorageKey: key, Hashes: hashes, RootPath: root, Nested: nested})
	if err != nil {
		return nil, err
	}
	out := make([]Have, 0, len(rows))
	for _, r := range rows {
		out = append(out, Have{Hash: r.ContentHash, ID: r.ID, Size: r.Size})
	}
	return out, nil
}
