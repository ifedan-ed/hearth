package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"slices"

	"github.com/jackc/pgx/v5"

	"hearth/internal/blocks"
	"hearth/internal/db/store"
	"hearth/internal/storage"
)

// The build of a block upload's file (docs/sync-api.md 21.7): the bytes
// of the manifest's chunks, in order, as the body of the one write path
// (write.go writeTo), which receives them out of sight, hashes the whole,
// scans it and commits it as any upload. A chunk comes from the session's
// received chunks or from a byte range of a file the person can read
// (blocks.go: the areas of 21.6).
//
// Invariants:
//
//   - No byte leaves this body that is not the manifest's (BL3): each
//     chunk is read whole into memory (at most 8 MiB, the largest chunk),
//     hashed, and passed on only if its SHA-256 and length are the
//     manifest's for its place. So a source that changed, a stale index
//     row or a damaged staged chunk can cost a read, never put a wrong
//     byte in the file the write path receives.
//   - A source's bytes are opened together with its row, with the place
//     held shared (read.go openPlace), and only while that row still has
//     the content the index named. Once opened they no longer follow the
//     name, so a run of chunks read from one opening is of one content.
//   - A chunk that cannot be had ends the build: the write path drops
//     what it received (nothing was ever at the place), and the finish
//     answers `blocks_missing` naming what the client must send.
//   - The server's own cutter runs over the bytes as they pass. The
//     client's manifest is kept as the made file's manifest only if every
//     cut it names is one the server's cutter made and the whole is the
//     hash it names (BL6); otherwise nothing is kept and the cutting job
//     cuts the file like any other.

// sourceTries bounds how often one chunk is looked for again after a
// source turned out not to hold it.
const sourceTries = 3

// errSourceGone: a source no longer holds the chunk the index named there
// (the file changed, moved or went; or its bytes are not the chunk's).
var errSourceGone = errors.New("files: a block's source no longer holds it")

// errBlockMissing ends a build whose chunk could not be had; the finish
// answers `blocks_missing` (blockBody.refusal).
var errBlockMissing = errors.New("files: a block of the upload is missing")

// blockBody reads a block upload's file, chunk by chunk.
type blockBody struct {
	ctx  context.Context
	s    *Service
	u    User
	prep *blockPrep
	got  map[blockKey]store.SyncUploadChunk
	// first is each chunk's first place in the manifest (what `need`
	// names).
	first map[blockKey]int

	// next is the chunk to read; buf holds the chunk being passed on, pos
	// how much of it has been; held is that chunk's hash while buf is
	// valid (a chunk named twice in a row is passed on again unread).
	next   int
	buf    []byte
	pos    int
	held   blockKey
	holds  bool
	eof    bool
	closed bool

	// run is a source file opened for a run of chunks that follow one
	// another in it.
	run *sourceRun

	// cut is the server's own cutter over the bytes passed on; cutsMatch
	// stays true while every cut of the manifest is one of its cuts.
	cut       blocks.Cutter
	cutsMatch bool

	// missing is the chunk that ended the build (-1: none); lost the
	// received chunk whose staged bytes were gone or damaged.
	missing int
	lost    *store.SyncUploadChunk
}

// sourceRun is a range of a source file, opened once, from which chunks
// are read one after another: at is the offset the next read begins at,
// left how many bytes of the range remain.
type sourceRun struct {
	r    io.ReadCloser
	src  blockSource
	at   int64
	left int64
}

// newBlockBody is the body of a block upload's build: prep is the plan
// with the sources as decided for this finish, chunks the chunks received
// (read under the session's lock by the claim).
func (s *Service) newBlockBody(ctx context.Context, u User, prep *blockPrep, chunks []store.SyncUploadChunk) *blockBody {
	b := &blockBody{ctx: ctx, s: s, u: u, prep: prep, got: receivedOf(chunks), first: make(map[blockKey]int, len(prep.m.Hashes)),
		cutsMatch: true, missing: -1}
	for i, h := range prep.m.Hashes {
		if _, ok := b.first[h]; !ok {
			b.first[h] = i
		}
	}
	return b
}

func (b *blockBody) Read(p []byte) (int, error) {
	if b.pos == len(b.buf) {
		if b.next == len(b.prep.m.Sizes) {
			b.eof = true
			return 0, io.EOF
		}
		if err := b.ctx.Err(); err != nil {
			return 0, err
		}
		if err := b.load(b.next); err != nil {
			return 0, err
		}
		b.check(b.next)
		b.next++
		b.pos = 0
		b.s.crash("blocks:chunk")
	}
	n := copy(p, b.buf[b.pos:])
	b.pos += n
	return n, nil
}

// load puts chunk i, verified, into buf.
func (b *blockBody) load(i int) error {
	h, size := b.prep.m.Hashes[i], int(b.prep.m.Sizes[i])
	if b.holds && b.held == h && len(b.buf) == size {
		return nil // the same chunk again (a run of equal bytes): as held
	}
	b.holds = false
	if cap(b.buf) < size {
		b.buf = make([]byte, 0, max(size, blocks.Normal))
	}
	b.buf = b.buf[:size]
	b.pos = size // nothing to pass on until the chunk is verified
	if c, ok := b.got[h]; ok {
		return b.loadReceived(i, c)
	}
	src, ok := b.prep.found[h]
	for try := 0; ; try++ {
		if ok && src.size == int64(size) {
			err := b.readSource(src, i)
			if err == nil {
				b.held, b.holds = h, true
				return nil
			}
			if !errors.Is(err, errSourceGone) {
				return err
			}
		}
		if try == sourceTries {
			break
		}
		// Looked for again, now, in the areas as they are now: another
		// file may hold it, or the same one where it has moved to.
		if err := b.s.lookBlocks(b.ctx, b.u, b.prep, []blockKey{h}); err != nil {
			return err
		}
		if src, ok = b.prep.found[h]; !ok {
			break
		}
	}
	delete(b.prep.found, h)
	b.missing = i
	return errBlockMissing
}

// loadReceived reads a received chunk from its staged bytes. They were
// checked when they arrived and are checked again here; bytes that are
// gone or no longer the chunk's are a lost chunk, which the finish asks
// for again.
func (b *blockBody) loadReceived(i int, c store.SyncUploadChunk) error {
	lost := func() error {
		// Never "not found": that would name the target (as stagedChunks).
		b.lost, b.missing = &c, i
		return ErrUnavailable
	}
	r, err := b.s.store.ReadStaged(b.ctx, c.Staged)
	if errors.Is(err, storage.ErrNotFound) {
		return lost()
	}
	if err != nil {
		return err
	}
	defer r.Close()
	if err := readChunk(r, b.buf, true); errors.Is(err, errSourceGone) {
		return lost()
	} else if err != nil {
		return err
	}
	if sum := sha256.Sum256(b.buf); sum != b.prep.m.Hashes[i] {
		return lost()
	}
	b.held, b.holds = b.prep.m.Hashes[i], true
	return nil
}

// readChunk fills buf from r. A source that ends early is errSourceGone;
// last says the source must end with the chunk (a staged chunk is exactly
// its bytes).
func readChunk(r io.Reader, buf []byte, last bool) error {
	if _, err := io.ReadFull(r, buf); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errSourceGone
	} else if err != nil {
		return mapStorageErr(err)
	}
	if last {
		var one [1]byte
		if n, _ := r.Read(one[:]); n != 0 {
			return errSourceGone
		}
	}
	return nil
}

// readSource reads chunk i from src into buf and verifies it:
// errSourceGone when the source no longer holds it.
func (b *blockBody) readSource(src blockSource, i int) error {
	size := int64(len(b.buf))
	if r := b.run; r == nil || r.src.id != src.id || !bytes.Equal(r.src.content, src.content) || r.at != src.off || r.left < size {
		b.endRun()
		if err := b.openRun(src, i); err != nil {
			return err
		}
	}
	r := b.run
	err := readChunk(r.r, b.buf, false)
	if err == nil {
		r.at, r.left = r.at+size, r.left-size
		if sum := sha256.Sum256(b.buf); sum == b.prep.m.Hashes[i] {
			return nil
		}
		err = errSourceGone
	}
	b.endRun()
	if errors.Is(err, errSourceGone) {
		// The row said this content and the bytes are not its chunk: the
		// index is stale or the file changed behind Hearth's back.
		// Harmless, since nothing unverified is used; removed (21.9).
		b.s.dropManifest(context.WithoutCancel(b.ctx), src.id, src.content)
	}
	return err
}

// openRun opens src's file for chunk i and the chunks after it that
// follow in the same file (so a file whose old content supplies most of
// the new one is opened a few times, not once per chunk). The bytes are
// opened under the hold of the file's place, only if the entry there is
// the one the index named and still has that content.
func (b *blockBody) openRun(src blockSource, i int) error {
	m := b.prep.m
	length := src.size
	for j, at := i+1, src.off+src.size; j < len(m.Sizes); j++ {
		h := m.Hashes[j]
		if _, received := b.got[h]; received {
			break
		}
		nx, ok := b.prep.found[h]
		if !ok || nx.id != src.id || !bytes.Equal(nx.content, src.content) || nx.off != at || nx.size != int64(m.Sizes[j]) {
			break
		}
		length, at = length+nx.size, at+nx.size
	}
	backend, _, err := b.s.backendFor(b.ctx, src.key)
	if err != nil {
		return err
	}
	r, _, err := b.s.openPlace(b.ctx, src.key, backend, src.path, src.id, func(e *store.FsEntry) (int64, int64, error) {
		if !bytes.Equal(e.ContentHash, src.content) {
			return 0, 0, errSourceGone
		}
		return src.off, length, nil
	})
	switch {
	case errors.Is(err, errElsewhere), errors.Is(err, ErrNotFound), errors.Is(err, ErrIsDir):
		return errSourceGone // moved, gone or replaced by a folder since the lookup
	case err != nil:
		return err
	}
	b.run = &sourceRun{r: r, src: src, at: src.off, left: length}
	return nil
}

func (b *blockBody) endRun() {
	if b.run != nil {
		b.run.r.Close()
		b.run = nil
	}
}

// check runs the server's cutter over chunk i as it is passed on: the
// manifest's cut after it must be the cutter's own next cut (for the last
// chunk: no cut before its end).
func (b *blockBody) check(i int) {
	if !b.cutsMatch {
		return
	}
	taken, cut := b.cut.Next(b.buf)
	last := i == len(b.prep.m.Sizes)-1
	if taken != len(b.buf) || !cut && !last {
		b.cutsMatch = false
	}
}

// whole says whether every chunk was read and verified.
func (b *blockBody) whole() bool { return b.eof }

// refusal is the finish's answer when the build ended for want of a
// chunk: `blocks_missing` naming what the session needs now (the chunk
// that ended it among them), the first 1000 (21.7). A lost chunk's row
// goes first, so that the status asks for it too.
func (b *blockBody) refusal(ctx context.Context, row store.SyncUpload) error {
	if b.missing < 0 {
		return nil
	}
	if b.lost != nil {
		b.s.dropLostChunk(ctx, row.ID, *b.lost)
	}
	// A source that went because the target itself changed (another
	// writer won): the condition is what failed, and saying so spares the
	// client sending chunks for a write that can no longer pass.
	in := startOf(row)
	if err := b.s.CheckWriteTo(ctx, b.u, in.Target, row.Size, in.options()); err != nil {
		return err
	}
	need := []int{b.first[b.prep.m.Hashes[b.missing]]}
	if now, err := b.s.blockNeed(ctx, b.u, row); errors.Is(err, pgx.ErrNoRows) {
		// The session went under the build (an abort): the finish answers
		// what the session now is, not this.
	} else if err != nil {
		b.s.log.WarnContext(ctx, "files: what a block upload needs could not be read; the missing chunk alone is named", "upload", row.ID, "err", err)
	} else {
		need = append(need, now...)
		slices.Sort(need)
		need = slices.Compact(need)
	}
	return ErrBlocksMissing.With(map[string]any{"need": need[:min(len(need), blocksMissingMax)]})
}

// blocksMissingMax is how many chunks a `blocks_missing` names at most.
const blocksMissingMax = 1000

// made keeps the client's manifest as the manifest of the file just
// made, if it is the server's own: every chunk was verified here, the
// whole was the manifest's hash (the write path refuses anything else),
// the server's cutter cut where the manifest does, and the row recorded
// has those bytes on storage whose files are cut. Anything else keeps
// nothing, and so does a death before this: the cutting job cuts the
// file as it cuts every file that arrived whole.
func (b *blockBody) made(ctx context.Context, row store.FsEntry) {
	if !b.eof || !b.cutsMatch || !bytes.Equal(row.ContentHash, b.prep.m.Hash[:]) {
		return
	}
	if reason, err := b.s.uncuttable(ctx, row); err != nil || reason != "" {
		return
	}
	if err := b.s.addManifest(ctx, row.ID, row.StorageKey, b.prep.m, ""); err != nil {
		b.s.log.WarnContext(ctx, "files: a block upload's manifest was not kept; the cutting job makes it", "file", row.ID, "err", err)
	}
}

func (b *blockBody) Close() error {
	if !b.closed {
		b.closed = true
		b.endRun()
	}
	return nil
}
