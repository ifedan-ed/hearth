package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/blocks"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// Block uploads (docs/sync-api.md 21.5 to 21.7): an upload session of
// another kind. The row, the states, the lease, the gate, the finish, the
// abort and the expiry are section 10's own (sessions.go,
// sessionfinish.go); what differs is the plan. In place of numbered
// chunks of one size there is the client's manifest, kept with the
// session for its life (sync_upload_plans) and given to nobody, and the
// chunks the client sends are only those the server could not find in
// files the person can already read (blocks.go). The finish builds the
// file from received chunks and ranges of such files (blockbuild.go) and
// commits it through the one write path.
//
// A received chunk is a row of sync_upload_chunks like section 10's, its
// bytes staged the same way; it is looked up by its hash, since one
// stored chunk serves every place the manifest names that hash.

// BlockStart is what a client asks to start (21.5): as SessionStart, with
// the manifest in place of the size, hash and chunk size, and the other
// mounts whose files may supply chunks.
type BlockStart struct {
	ID          string
	Target      Target
	Manifest    blocks.Manifest
	Sources     []string
	MTime       time.Time
	Exec        *bool
	IfNoneMatch bool
	IfMatch     string
	IfHash      []byte
}

// BlockSession is a block upload as the sync API shows it (21.5, 21.7).
type BlockSession struct {
	ID string
	// State: "open", "finishing" or "finished".
	State string
	// Need are the indexes of the manifest's chunks the client must still
	// send, ascending, each chunk at its first place only: true when it
	// was read, a hint.
	Need    []int
	Expires time.Time
	// Result is the file a finished session made, as recorded.
	Result  *store.FsEntry
	Created bool
}

// BlockChunk is one chunk stored: its place in the manifest as it was
// sent.
type BlockChunk struct {
	Index int
	Size  int64
	Hash  []byte
}

// session is the start as section 10's, for what the two kinds share:
// the checks of id, target, time and conditions, and the write's options.
// It has no chunk size (0, as startOf gives for a block upload's row).
func (in BlockStart) session() SessionStart {
	return SessionStart{ID: in.ID, Target: in.Target, Size: in.Manifest.Size, Hash: in.Manifest.Hash[:],
		MTime: in.MTime, Exec: in.Exec, IfNoneMatch: in.IfNoneMatch, IfMatch: in.IfMatch, IfHash: in.IfHash}
}

// check refuses a start whose values are out of range: section 10's rules
// for what the kinds share (422 invalid), the manifest's own (422
// manifest_invalid with the rule broken), the sources' number.
func (in BlockStart) check() error {
	// The manifest first: a file too small for blocks is its own refusal.
	var inv *blocks.ErrInvalid
	if err := in.Manifest.Check(); errors.As(err, &inv) {
		return ErrManifestInvalid.With(map[string]string{"reason": inv.Reason})
	} else if err != nil {
		return err
	}
	if err := in.session().checkAs(kindBlocks); err != nil {
		return err
	}
	if len(in.Sources) > blocks.SourcesMax || slices.Contains(in.Sources, "") {
		return ErrSessionInvalid.With(map[string]any{"field": "sources"})
	}
	return nil
}

// planOf reads a block upload's plan: the client's manifest.
func (s *Service) planOf(ctx context.Context, q *store.Queries, row store.SyncUpload) (blocks.Manifest, error) {
	p, err := q.SyncUploadPlan(ctx, row.ID)
	if err != nil {
		return blocks.Manifest{}, fmt.Errorf("files: upload %d: its plan: %w", row.ID, err)
	}
	return blocks.Unpack(row.Size, row.Hash, p.Hashes, p.Sizes)
}

// StartBlockSession starts a block upload, or answers the one already
// started with this id and the same values (created false). Everything is
// as StartSession: the target and conditions judged now and again for
// good at the finish, quota checked against the whole size now and then
// (a chunk that is not sent costs what one that is sent costs: 21.6). A
// target that does not take block uploads is ErrBlocksUnsupported; a named
// source that is not the person's is ErrNotFound.
func (s *Service) StartBlockSession(ctx context.Context, u User, in BlockStart) (BlockSession, bool, error) {
	if in.Target.File == 0 && in.Exec == nil {
		x := false
		in.Exec = &x // a new file is not executable unless asked (10.1)
	}
	if in.Sources == nil {
		in.Sources = []string{}
	}
	if err := in.check(); err != nil {
		return BlockSession{}, false, err
	}
	in.MTime = in.MTime.UTC().Truncate(time.Microsecond)
	sin := in.session()
	q := store.New(s.pool)
	for range 3 {
		row, err := s.liveSession(ctx, u, in.ID)
		switch {
		case err == nil:
			if same, err := s.sameBlockStart(ctx, q, row.SyncUpload, in); err != nil {
				return BlockSession{}, false, err
			} else if !same {
				return BlockSession{}, false, ErrUploadMismatch
			}
			if err := q.TouchSyncUpload(ctx, store.TouchSyncUploadParams{ID: row.ID, At: s.sessions.now()}); err != nil {
				return BlockSession{}, false, err
			}
			if row, err = getSession(ctx, q, u.ID, in.ID); err != nil {
				return BlockSession{}, false, err
			}
			out, err := s.blockSessionOf(ctx, u, row.SyncUpload)
			return out, false, err
		case !errors.Is(err, ErrUploadGone):
			return BlockSession{}, false, err
		}
		key, at, err := s.blockPlace(ctx, u, in.Target, true)
		if err != nil {
			return BlockSession{}, false, err
		}
		if err := s.CheckWriteTo(ctx, u, in.Target, sin.Size, sin.options()); err != nil {
			return BlockSession{}, false, err
		}
		// The sources must be the person's now (404 otherwise); which
		// chunks they hold is asked below, once the session exists.
		if _, err := s.blockAreas(ctx, u, key, at, in.Sources, true); err != nil {
			return BlockSession{}, false, err
		}
		p := store.AddSyncUploadParams{UserID: u.ID, UploadID: in.ID, Kind: kindBlocks, Size: sin.Size, Hash: sin.Hash, Sources: in.Sources,
			Mtime: in.MTime, ActiveAt: s.sessions.now(), Exec: in.Exec, IfHash: in.IfHash,
			// Fixed for the session's life, as section 10's (epochs.go).
			Epochs: EpochsOf(ctx)}
		if in.Target.File != 0 {
			p.FileID = &in.Target.File
		} else {
			p.ParentID, p.Name = &in.Target.Parent, &in.Target.Name
		}
		if in.IfMatch != "" {
			p.IfMatch = &in.IfMatch
		}
		var added store.SyncUpload
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			tq := store.New(tx)
			var err error
			if added, err = tq.AddSyncUpload(ctx, p); err != nil {
				return err
			}
			return tq.AddSyncUploadPlan(ctx, store.AddSyncUploadPlanParams{UploadID: added.ID, Hashes: in.Manifest.PackHashes(), Sizes: in.Manifest.PackSizes()})
		})
		if db.IsUniqueViolation(err) {
			continue // started at the same moment by a repeat: compare with it
		}
		if err != nil {
			return BlockSession{}, false, err
		}
		out, err := s.blockSessionOf(ctx, u, added)
		return out, true, err
	}
	return BlockSession{}, false, ErrUnavailable
}

// sameBlockStart says whether a session row was started with exactly
// these values (21.5: the same id and the same body).
func (s *Service) sameBlockStart(ctx context.Context, q *store.Queries, row store.SyncUpload, in BlockStart) (bool, error) {
	if row.Kind != kindBlocks {
		return false, nil
	}
	was, now := startOf(row), in.session()
	if !was.same(now) || !slices.Equal(row.Sources, in.Sources) {
		return false, nil
	}
	p, err := q.SyncUploadPlan(ctx, row.ID)
	if err != nil {
		return false, err
	}
	return bytes.Equal(p.Hashes, in.Manifest.PackHashes()) && bytes.Equal(p.Sizes, in.Manifest.PackSizes()), nil
}

// blockPlace is where a target is on its storage now: the file's own
// place, or the new name's in its folder (ErrNotFound when the file or
// folder is not there for this person, as for any write by id). refuse:
// a target that does not take block uploads is ErrBlocksUnsupported
// (21.5): on storage where the feature is off (external and remote
// mounts), or inside an end-to-end folder, whose files go whole and
// sealed (21.10).
func (s *Service) blockPlace(ctx context.Context, u User, t Target, refuse bool) (key, at string, err error) {
	id := t.File
	if id == 0 {
		id = t.Parent
	}
	_, e, err := s.PathOfID(ctx, u, id)
	if err != nil {
		return "", "", err
	}
	key, at = e.StorageKey, e.Path
	if t.File == 0 {
		at = path.Join(at, t.Name)
	}
	if !refuse {
		return key, at, nil
	}
	if !primaryKey(key) {
		return "", "", blocksUnsupported("storage")
	}
	if m, err := s.e2eeRoot(ctx, key, at); err != nil {
		return "", "", err
	} else if m != nil {
		return "", "", blocksUnsupported("e2ee")
	}
	return key, at, nil
}

// blockPrep is a block upload's plan with what the server holds of it:
// for each chunk not received, where it was found when it was last looked
// for (lookBlocks: in the areas of 21.6 as they were at that look). Made
// afresh for every answer and every finish; nothing is pinned by it.
type blockPrep struct {
	m blocks.Manifest
	// row is the session, whose target and named sources say which mounts
	// are the areas.
	row store.SyncUpload
	// prefer is the file the upload replaces (0: none), taken first as a
	// source: its old content supplies most chunks, in order.
	prefer int64
	found  map[blockKey]blockSource
}

// prepareBlocks reads a block upload's plan and looks its chunks up in
// the areas the person can read now. It asks the index for every distinct
// chunk, received or not: the finish decides under the session's lock
// which are received, and a chunk both received and found is taken from
// the received bytes.
func (s *Service) prepareBlocks(ctx context.Context, u User, row store.SyncUpload) (*blockPrep, error) {
	m, err := s.planOf(ctx, store.New(s.pool), row)
	if err != nil {
		return nil, err
	}
	p := &blockPrep{m: m, row: row, prefer: startOf(row).Target.File, found: map[blockKey]blockSource{}}
	if err := s.lookBlocks(ctx, u, p, distinctHashes(m)); err != nil {
		return nil, err
	}
	return p, nil
}

// lookBlocks looks hashes up for p, now: the person's mounts are read
// again and the areas decided afresh at every call (21.6: the files the
// person can read at that moment), so a look made minutes into a build
// never rests on a mount list or a right read before it. What is found
// replaces what p held for those hashes; what is no longer found is
// forgotten.
func (s *Service) lookBlocks(ctx context.Context, u User, p *blockPrep, hashes []blockKey) error {
	for _, h := range hashes {
		delete(p.found, h)
	}
	in := startOf(p.row)
	key, at, err := s.blockPlace(ctx, u, in.Target, false)
	if errors.Is(err, ErrNotFound) {
		// The target is gone or out of reach: nothing is found, and the
		// finish's own check of the target says so.
		return nil
	}
	if err != nil {
		return err
	}
	areas, err := s.blockAreas(ctx, u, key, at, p.row.Sources, false)
	if err != nil {
		return err
	}
	s.crash("blocks:areas")
	found, err := s.findBlocks(ctx, areas, hashes, p.prefer)
	if err != nil {
		return err
	}
	for h, src := range found {
		p.found[h] = src
	}
	return nil
}

// need are the chunks still to be sent, given the chunks received.
func (p *blockPrep) need(chunks []store.SyncUploadChunk) []int {
	got := receivedOf(chunks)
	return needOf(p.m, func(h blockKey, size int64) bool {
		if _, ok := got[h]; ok {
			return true
		}
		src, ok := p.found[h]
		return ok && src.size == size
	})
}

// receivedOf are a session's received chunks by their hash.
func receivedOf(chunks []store.SyncUploadChunk) map[blockKey]store.SyncUploadChunk {
	got := make(map[blockKey]store.SyncUploadChunk, len(chunks))
	for _, c := range chunks {
		got[keyOf(c.Hash)] = c
	}
	return got
}

// blockNeed is what a block upload still needs, now.
func (s *Service) blockNeed(ctx context.Context, u User, row store.SyncUpload) ([]int, error) {
	p, err := s.prepareBlocks(ctx, u, row)
	if err != nil {
		return nil, err
	}
	chunks, err := store.New(s.pool).SyncUploadChunks(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return p.need(chunks), nil
}

// blockSessionOf is a block upload's row as the API shows it.
func (s *Service) blockSessionOf(ctx context.Context, u User, row store.SyncUpload) (BlockSession, error) {
	out := BlockSession{ID: row.UploadID, State: row.State, Need: []int{}, Expires: row.ActiveAt.Add(s.sessions.timing.ttl)}
	switch row.State {
	case "committing":
		out.State = "finishing"
	case "finished":
		var e store.FsEntry
		if err := json.Unmarshal(row.Result, &e); err != nil {
			return out, fmt.Errorf("files: upload %d: its result: %w", row.ID, err)
		}
		out.Result, out.Created, out.Expires = &e, *row.Created, row.FinishedAt.Add(s.sessions.timing.ttl)
		return out, nil
	}
	var err error
	out.Need, err = s.blockNeed(ctx, u, row)
	return out, err
}

// BlockSessionStatus is a block upload as it stands (21.7): what is still
// wanted is computed again at each request.
func (s *Service) BlockSessionStatus(ctx context.Context, u User, id string) (BlockSession, error) {
	row, err := s.liveSessionOf(ctx, u, id, kindBlocks)
	if err != nil {
		return BlockSession{}, err
	}
	return s.blockSessionOf(ctx, u, row.SyncUpload)
}

// PutBlockChunk stores the chunk at index of a block upload's manifest
// (21.7): of that chunk's size and hash as the manifest gave them, its
// bytes hashing to it, whole or not at all. One stored chunk serves every
// place the manifest names its hash; sending one again changes nothing
// (unless its stored bytes are gone, then these take their place).
func (s *Service) PutBlockChunk(ctx context.Context, u User, id string, index int, r io.Reader, size int64, hash []byte) (BlockChunk, error) {
	row, err := s.liveSessionOf(ctx, u, id, kindBlocks)
	if err != nil {
		return BlockChunk{}, err
	}
	if row.State != "open" {
		return BlockChunk{}, ErrUploadFinished
	}
	if len(hash) != sha256.Size {
		return BlockChunk{}, ErrSessionInvalid.With(map[string]any{"field": "hash"})
	}
	if index < 0 || index >= blocks.ChunksMax {
		return BlockChunk{}, ErrChunkRange
	}
	pc, err := store.New(s.pool).SyncUploadPlanChunk(ctx, store.SyncUploadPlanChunkParams{UploadID: row.ID, I: int32(index)})
	if db.NotFound(err) {
		return BlockChunk{}, ErrChunkRange // outside the manifest
	}
	if err != nil {
		return BlockChunk{}, err
	}
	if size != int64(pc.Size) {
		return BlockChunk{}, ErrChunkSize.With(map[string]int64{"expected": int64(pc.Size)})
	}
	if !bytes.Equal(hash, pc.Hash) {
		return BlockChunk{}, ErrHashMismatch.With(map[string]string{"expected": hashText(pc.Hash), "actual": hashText(hash)})
	}
	c, err := s.storeSessionChunk(ctx, u, row, index, r, size, hash, true)
	return BlockChunk{Index: index, Size: c.Size, Hash: c.Hash}, err
}

// FinishBlockSession finishes a block upload (21.7): the file built from
// the received chunks and from ranges of files the person can read,
// through the one write path, exactly as FinishSession. Chunks that are
// neither received nor found are ErrBlocksMissing naming them (the
// session stays open).
func (s *Service) FinishBlockSession(ctx context.Context, u User, id string) (SessionFinish, error) {
	return s.finishSession(ctx, u, id, kindBlocks)
}

// AbortBlockSession removes a block upload and its chunks, as
// AbortSession; a session of section 10's is not this door's.
func (s *Service) AbortBlockSession(ctx context.Context, u User, id string) error {
	return s.abortSession(ctx, u, id, kindBlocks)
}
