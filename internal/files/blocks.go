package files

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/blocks"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/storage"
)

// Block transfer (docs/sync-api.md section 21; docs/sync-server.md section
// 14): a large file seen as a row of chunks cut by its content
// (internal/blocks, the chunker `cdc1`), so that an upload sends only the
// chunks the server cannot find in files the person can already read, and
// a download fetches only the ranges the device lacks.
//
// What it is not: a chunk store. Every file stays one whole, plain file on
// its storage. A manifest is an index into a file, kept in Postgres,
// derived from the file's bytes and made again whenever in doubt; a "chunk
// the server has" is a byte range of a current file. This file keeps the
// manifests, the chunk index and the lookup; blocksession.go the upload
// session; blockbuild.go the build of a file from chunks; blockcut.go the
// cutting of files that arrived whole.
//
// Invariants (BL-numbers are the contract's, 21.9):
//
//   - BL1. Nothing here is the only description of a file's bytes: with
//     every manifest, index row and session removed, every file reads as
//     before, with its recorded hash.
//   - BL2. A chunk is looked for only in the current files of the areas of
//     21.6 (the target's mount and the mounts the client named, each at or
//     below its root and outside the person's other mounts nested in it)
//     and among the session's own received chunks. The lookup of an area
//     that is a whole storage reads the index by (storage, chunk hash);
//     that of an area that is part of one (a share) reads only the index
//     rows of the area's own files. Either way what lies outside the
//     area's storage, or outside the share, neither answers nor changes
//     the answer's time.
//   - BL3. Bytes read from a source are hashed at that moment and used
//     only if they are the manifest's chunk (blockbuild.go). An index row
//     is a hint; a wrong one costs a read and is removed.
//   - BL4. A block upload's file is made by the one write path (write.go
//     writeTo) with the session's gate, exactly as section 10's.
//   - BL5. A session's chunks are its own rows and staged bytes, removed
//     with it and with nothing else.
//   - BL6. A manifest kept here was cut by this server's chunker from the
//     bytes whose SHA-256 is its key: a client's manifest is kept only
//     when the server's own cutter, run over the same bytes, cut at the
//     same places (blockbuild.go).
//
// Manifests are keyed by the file's entry, with the content they were cut
// at: a lookup finds one only through that entry, while its row still has
// that content on that storage. So a commit of new content, the scanner's
// "hash unknown", a move to the trash (whose rows take the trash's storage
// key) and a delete all retire a file's manifest and index rows in their
// own transaction without writing them; a rename or a move inside the
// storage keeps them. Never by content alone: on a storage that holds a
// share, "this content is already cut" would tell the share's recipient
// that the owner holds those bytes somewhere they may not look. Manifests
// whose entry no longer has their content are removed by the daily sweep.

// Errors of block transfer (docs/sync-api.md 21.5, 21.7, 21.8).
var (
	ErrBlocksUnsupported = fault.Conflict("blocks_unsupported", "This file does not travel by blocks: send or fetch it whole")
	ErrManifestInvalid   = fault.Invalid("manifest_invalid", "Not a valid manifest")
	ErrBlocksMissing     = fault.Conflict("blocks_missing", "Chunks of the upload are missing")
)

// blocksUnsupported is `blocks_unsupported` with its reason: "e2ee",
// "storage", "small", "large" or "hash_unknown".
func blocksUnsupported(reason string) error {
	return ErrBlocksUnsupported.With(map[string]string{"reason": reason})
}

// blockKey is a chunk's (or a content's) SHA-256 as a map key.
type blockKey = [blocks.HashSize]byte

func keyOf(sum []byte) (k blockKey) {
	copy(k[:], sum)
	return k
}

// blockArea is one mount's part of a storage (21.6): the files at or
// below its root, outside the subtrees of the person's other mounts
// nested in it. The root and the roots of the person's other mounts on
// the storage (nested: the statement keeps those inside the area) are
// carried by their entry ids: the lookup's statements take the area from where
// those entries are at the statement's own instant, and find nothing if
// the root is no longer at the path read here (R30: a path remembered
// from before decides nothing).
type blockArea struct {
	key, root string
	rootID    int64
	nested    []int64
}

// blockAreas are the areas a block upload of the person may take chunks
// from: the mount that holds the storage path targetPath of storage
// targetKey, then the mounts named in sources, each only if the person may
// read there at this moment. The mounts are read afresh from the database
// (SyncMounts), never from the cached table. strict: a named mount that is
// not the person's is ErrNotFound (the start, 21.5); otherwise it is left
// out (a finish, where its chunks are then simply not found).
func (s *Service) blockAreas(ctx context.Context, u User, targetKey, targetPath string, sources []string, strict bool) ([]blockArea, error) {
	ms, err := s.SyncMounts(ctx, u, false)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*SyncMount, len(ms))
	var target *SyncMount
	for i := range ms {
		m := &ms[i]
		byID[m.ID] = m
		// The target's mount is the one whose root is nearest above it.
		if m.Key == targetKey && storage.Within(targetPath, m.RootPath) && (target == nil || len(m.RootPath) > len(target.RootPath)) {
			target = m
		}
	}
	var out []blockArea
	seen := map[string]bool{}
	add := func(m *SyncMount) {
		if seen[m.ID] || !m.Perm.Has(PermRead) {
			return
		}
		seen[m.ID] = true
		a := blockArea{key: m.Key, root: m.RootPath, rootID: m.RootID, nested: []int64{}}
		for i := range ms {
			// Every other mount of the person on this storage: the
			// statement leaves out those whose roots lie in the area now.
			if o := &ms[i]; o != m && o.Key == m.Key && o.RootID != m.RootID {
				a.nested = append(a.nested, o.RootID)
			}
		}
		out = append(out, a)
	}
	if target != nil {
		add(target)
	}
	for _, id := range sources {
		m := byID[id]
		if m == nil {
			if strict {
				return nil, ErrNotFound
			}
			continue
		}
		add(m)
	}
	return out, nil
}

// blockSource is where a chunk was found: the bytes [off, off+size) of the
// file with this id at path of storage key, while that file's content is
// still content (the content its manifest was cut at).
type blockSource struct {
	key, path string
	id        int64
	content   []byte
	off       int64
	size      int64
}

// lookupBatch bounds the hashes of one statement of a whole storage's
// lookup.
const lookupBatch = 5000

// findBlocks looks for chunks in the areas, in their order (the target's
// first): for each hash found, one current file that holds it. prefer,
// when not 0, is the file taken first among several (the one a block
// upload replaces). It is 21.6's lookup. An area that is a whole storage
// is asked by the storage's chunk index, a batch of hashes at a time; an
// area that is part of one (a share) from its own files only, in one
// statement whatever the number of hashes (its cost is the area's index
// rows), so that nothing of the rest of that storage is read
// (queries/syncblocks.sql says why).
func (s *Service) findBlocks(ctx context.Context, areas []blockArea, hashes []blockKey, prefer int64) (map[blockKey]blockSource, error) {
	found := make(map[blockKey]blockSource, len(hashes))
	q := store.New(s.pool)
	for _, a := range areas {
		var want [][]byte
		for i := range hashes {
			if _, ok := found[hashes[i]]; !ok {
				want = append(want, hashes[i][:])
			}
		}
		if len(want) == 0 {
			break
		}
		add := func(chunk, content []byte, off int64, size int32, id int64, path string) {
			found[keyOf(chunk)] = blockSource{key: a.key, path: path, id: id, content: content, off: off, size: int64(size)}
		}
		if a.root != "" {
			rows, err := q.BlockSourcesIn(ctx, store.BlockSourcesInParams{StorageKey: a.key, Hashes: want, RootPath: a.root, RootID: a.rootID,
				NestedIds: a.nested, Prefer: prefer})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				add(r.ChunkHash, r.ContentHash, r.Off, r.Len, r.ID, r.Path)
			}
			continue
		}
		for ; len(want) > 0; want = want[min(len(want), lookupBatch):] {
			rows, err := q.BlockSources(ctx, store.BlockSourcesParams{StorageKey: a.key, Hashes: want[:min(len(want), lookupBatch)], RootID: a.rootID,
				NestedIds: a.nested, Prefer: prefer})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				add(r.ChunkHash, r.ContentHash, r.Off, r.Len, r.ID, r.Path)
			}
		}
	}
	return found, nil
}

// distinctHashes are a manifest's chunk hashes, each once.
func distinctHashes(m blocks.Manifest) []blockKey {
	seen := make(map[blockKey]bool, len(m.Hashes))
	var out []blockKey
	for _, h := range m.Hashes {
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// needOf are the indexes of the manifest's chunks that has does not
// have, each chunk at its first place only, ascending (21.5's `need`).
func needOf(m blocks.Manifest, has func(h blockKey, size int64) bool) []int {
	seen := make(map[blockKey]bool, len(m.Hashes))
	out := []int{}
	for i, h := range m.Hashes {
		if seen[h] {
			continue
		}
		seen[h] = true
		if !has(h, int64(m.Sizes[i])) {
			out = append(out, i)
		}
	}
	return out
}

// primaryKey says whether a storage key is of the primary store (the
// kinds the hash job reads too: homes, team folders, libraries; exactly
// the storages that stage and keep versions): only there are files cut
// and block uploads taken.
func primaryKey(key string) bool {
	kind, _, _ := strings.Cut(key, ":")
	for _, k := range hashKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// What a cut found instead of a manifest (sync_manifests.mark).
const (
	// markLarge: more chunks than a manifest may hold; the file travels
	// whole (`large`).
	markLarge = "large"
	// markMismatch: the file's bytes were not its recorded hash (changed
	// behind Hearth's back); answered `hash_unknown` until the row's hash
	// changes.
	markMismatch = "mismatch"
)

// addManifest keeps the manifest of file id of storage key at the
// content m describes: its row and one index row per distinct chunk (its
// first place). The caller has cut m from that file's own bytes. A
// manifest of that content already there stands (the same bytes cut the
// same); one of another content or storage is of bytes the file no longer
// has there and goes first. Nothing is kept unless the file still has
// that content on that storage. mark, when not "", keeps what the cut
// found instead of a manifest (m then carries only the size and hash).
func (s *Service) addManifest(ctx context.Context, id int64, key string, m blocks.Manifest, mark string) error {
	p := store.AddManifestParams{FileID: id, StorageKey: key, ContentHash: m.Hash[:], Size: m.Size, Mark: mark, Hashes: []byte{}, Sizes: []byte{}}
	if mark == "" {
		p.Hashes, p.Sizes = m.PackHashes(), m.PackSizes()
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := store.New(tx)
		if err := tq.DropOtherManifest(ctx, store.DropOtherManifestParams{FileID: id, ContentHash: m.Hash[:], StorageKey: key}); err != nil {
			return err
		}
		n, err := tq.AddManifest(ctx, p)
		if err != nil || n == 0 || mark != "" {
			return err
		}
		c := store.AddManifestChunksParams{FileID: id, StorageKey: key, ContentHash: m.Hash[:]}
		seen := make(map[blockKey]bool, len(m.Hashes))
		var at int64
		for i, h := range m.Hashes {
			if !seen[h] {
				seen[h] = true
				c.ChunkHashes = append(c.ChunkHashes, h[:])
				c.Offs = append(c.Offs, at)
				c.Lens = append(c.Lens, int32(m.Sizes[i]))
			}
			at += int64(m.Sizes[i])
		}
		return tq.AddManifestChunks(ctx, c)
	})
}

// dropManifest removes a file's manifest of one content and its index
// rows: found to name bytes that are not its chunks (21.9: harmless,
// removed when found).
func (s *Service) dropManifest(ctx context.Context, id int64, content []byte) {
	if err := store.New(s.pool).DropManifest(ctx, store.DropManifestParams{FileID: id, ContentHash: content}); err != nil {
		s.log.WarnContext(ctx, "files: a stale manifest was not removed", "file", id, "err", err)
		return
	}
	s.log.WarnContext(ctx, "files: a manifest named bytes that are not its chunk's; removed, to be cut again", "file", id)
}

// FileManifest is the answer to a manifest request (21.8): the manifest of
// the file's content as this server cut it from that file, or Computing
// while the cutting job has it.
type FileManifest struct {
	Row       store.FsEntry
	Manifest  blocks.Manifest
	Computing bool
}

// ManifestOf is the manifest of the file with this id, of the version
// ifMatch names (ErrPrecondition carrying the row otherwise). It belongs
// to the content whose hash the row had when it was read: the row is the
// etag's, the manifest is this file's at that row's hash, and a manifest
// is right for exactly the bytes of its hash. A file that does not travel by
// blocks is ErrBlocksUnsupported with the reason; one not cut yet is
// handed to the cutting job, ahead of its backlog, and answered Computing.
func (s *Service) ManifestOf(ctx context.Context, u User, id int64, ifMatch string) (FileManifest, error) {
	_, row, err := s.PathOfID(ctx, u, id)
	if err != nil {
		return FileManifest{}, err
	}
	out := FileManifest{Row: row}
	switch {
	case row.IsDir:
		return out, ErrIsDir.With(Refused{Entry: &row})
	case row.Etag != ifMatch:
		return out, failed(FailedIfMatch, &row)
	}
	if reason, err := s.uncuttable(ctx, row); err != nil {
		return out, err
	} else if reason != "" {
		return out, blocksUnsupported(reason)
	}
	mr, err := store.New(s.pool).GetManifest(ctx, store.GetManifestParams{FileID: row.ID, ContentHash: row.ContentHash, StorageKey: row.StorageKey})
	if db.NotFound(err) {
		s.queueCut(ctx, []int64{row.ID}, true)
		out.Computing = true
		return out, nil
	}
	if err != nil {
		return out, err
	}
	switch mr.Mark {
	case markLarge:
		return out, blocksUnsupported("large")
	case markMismatch:
		// Its bytes were read and are not the recorded hash's: the
		// server does not know this file's hash after all.
		return out, blocksUnsupported("hash_unknown")
	}
	if out.Manifest, err = blocks.Unpack(mr.Size, mr.ContentHash, mr.Hashes, mr.Sizes); err != nil {
		return out, err
	}
	return out, nil
}

// uncuttable says why a file has no manifest by rule ("" when it may have
// one): on storage where the feature is off (anything but the primary
// store), inside an end-to-end folder, too small, or its hash not known.
func (s *Service) uncuttable(ctx context.Context, row store.FsEntry) (string, error) {
	if !primaryKey(row.StorageKey) {
		return "storage", nil
	}
	// Whether it is in an end-to-end folder must be known, not guessed:
	// a failure to read the folders' marks is a failure, never "plain".
	if m, err := s.e2eeRoot(ctx, row.StorageKey, row.Path); err != nil {
		return "", err
	} else if m != nil {
		return "e2ee", nil
	}
	switch {
	case row.Size < blocks.MinFile:
		return "small", nil
	case row.ContentHash == nil:
		return "hash_unknown", nil
	}
	return "", nil
}

// SweepManifests removes the manifests no current file of their storage
// has any more (their index rows go with them); it gives how many.
func (s *Service) SweepManifests(ctx context.Context) (int64, error) {
	q := store.New(s.pool)
	var total int64
	for ctx.Err() == nil {
		n, err := q.SweepManifests(ctx)
		if err != nil {
			return total, err
		}
		total += n
		if n == 0 {
			break
		}
	}
	return total, ctx.Err()
}
