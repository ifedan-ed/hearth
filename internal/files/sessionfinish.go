package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files/intent"
	"hearth/internal/storage"
)

// The finish of an upload session (docs/sync-api.md 10.5): the chunks
// joined in order into the one write path (write.go writeTo: received out
// of sight, hashed, scanned, then judged and made visible under the hold),
// with the session's conditions and announced hash.
//
// How a finish can be asked again at any time and make the file once:
//
//   - A finish claims the session (open to finishing) with a random lease
//     in a transaction that locks the session's row, and renews the lease
//     while it works. A lease not renewed for sessionTiming.lease belongs
//     to a dead process: the session is open again (settleSession).
//   - The join runs apart from the request: a request waits for it at most
//     sessionTiming.wait and then answers 202; a finish asked meanwhile
//     waits on the same join instead of starting another.
//   - The gate: the write's intent is committed in the same transaction
//     that moves the session from finishing to committing, and only if the
//     lease is still this finish's (hold.go beginGated). So a finish whose
//     session was aborted, or taken over after its lease ran out, makes
//     nothing; and a committing session always has an intent (or its
//     record) behind it, which an abort waits for.
//   - The write's recording transaction marks the session finished with the
//     file's row (write.go writeOp.record), also when recovery records it
//     after a death: the session is finished exactly when the file is made.
//     Only success is remembered; after a refusal the session is open, and
//     the next finish is judged afresh.

// SessionFinish is what a finish answers: the file made (Done), or that
// the join is still running (Pending, with when to ask again).
type SessionFinish struct {
	Done    Done
	Pending bool
	Retry   time.Duration
}

// sessionRun is one finish's join in this process.
type sessionRun struct {
	done chan struct{}
}

// waitRun waits until the finish of session sid running in this process
// ends, or at most d (also when none runs here: another instance's join is
// watched by looking at its row again).
func (ss *sessions) waitRun(ctx context.Context, sid int64, d time.Duration) {
	ss.mu.Lock()
	run := ss.runs[sid]
	ss.mu.Unlock()
	t := time.NewTimer(d)
	defer t.Stop()
	if run == nil {
		select {
		case <-t.C:
		case <-ctx.Done():
		}
		return
	}
	select {
	case <-run.done:
	case <-t.C:
	case <-ctx.Done():
	}
}

// claimed is the outcome of a finish's look at its session.
type claimed struct {
	row    store.SyncUpload
	chunks []store.SyncUploadChunk
	lease  string // set when this finish took the session
	// blocks is a block upload's plan with the sources decided for this
	// finish (blockbuild.go); nil for section 10's sessions.
	blocks *blockPrep
}

// FinishSession finishes an upload session: the file its chunks make, at
// its target, with its conditions (10.5). It answers the same Done to
// every finish once the file is made; Pending while a join runs longer
// than the request may wait.
func (s *Service) FinishSession(ctx context.Context, u User, id string) (SessionFinish, error) {
	return s.finishSession(ctx, u, id, kindChunks)
}

// finishSession is the finish of a session of either kind: only the
// claim's look at what is missing and the join's body differ.
func (s *Service) finishSession(ctx context.Context, u User, id, kind string) (SessionFinish, error) {
	ss := s.sessions
	deadline := time.Now().Add(ss.timing.wait)
	for {
		c, err := s.claimSession(ctx, u, id, kind)
		if err != nil {
			return SessionFinish{}, err
		}
		switch {
		case c.row.State == "finished":
			return s.finishedOf(c.row)
		case c.lease == "":
			// Another finish is joining: wait for it, then look again.
			left := time.Until(deadline)
			if left <= 0 {
				return SessionFinish{Pending: true, Retry: ss.timing.retry}, nil
			}
			ss.waitRun(ctx, c.row.ID, min(left, 250*time.Millisecond))
			if ctx.Err() != nil {
				return SessionFinish{}, ctx.Err()
			}
			continue
		}
		run := s.startJoin(ctx, u, c)
		t := time.NewTimer(time.Until(deadline))
		select {
		case <-run.done:
			t.Stop()
		case <-t.C:
			return SessionFinish{Pending: true, Retry: ss.timing.retry}, nil
		case <-ctx.Done():
			t.Stop()
			return SessionFinish{}, ctx.Err()
		}
		if run.err == nil {
			// Made by this finish: answered as recorded, also if an abort
			// forgot the session in the moment since.
			return SessionFinish{Done: run.made}, nil
		}
		if errors.Is(run.err, errSessionLost) {
			continue // no longer ours: the next look says what it is
		}
		return s.afterRefusal(ctx, u, id, run.err)
	}
}

// afterRefusal is a finish's answer when its join ended without making
// the file. The session may have been finished meanwhile all the same (a
// dead finish's intent carried out by this one's hold, before its own
// write was refused), or removed (aborted under it): what the session now
// is decides. Otherwise a refusal is the answer; any other failure too, as
// "it may have happened" (500), which the client resolves by asking again.
func (s *Service) afterRefusal(ctx context.Context, u User, id string, err error) (SessionFinish, error) {
	row, lerr := s.liveSession(ctx, u, id)
	switch {
	case errors.Is(lerr, ErrUploadGone):
		if errors.Is(err, ErrInfected) {
			return SessionFinish{}, err // removed with the refusal (10.5)
		}
		return SessionFinish{}, ErrUploadGone
	case lerr == nil && row.State == "finished":
		return s.finishedOf(row.SyncUpload)
	}
	return SessionFinish{}, err
}

// finishedOf is a finished session's answer.
func (s *Service) finishedOf(row store.SyncUpload) (SessionFinish, error) {
	var e store.FsEntry
	if err := json.Unmarshal(row.Result, &e); err != nil {
		return SessionFinish{}, err
	}
	return SessionFinish{Done: Done{Row: e, Created: *row.Created}}, nil
}

// claimSession looks at the session under its row's lock and, when it is
// open and whole, takes it for this finish. What it refuses leaves the
// session as it was (open).
func (s *Service) claimSession(ctx context.Context, u User, id, kind string) (claimed, error) {
	ss := s.sessions
	row, err := s.liveSessionOf(ctx, u, id, kind)
	if err != nil {
		return claimed{}, err
	}
	var c claimed
	if kind == kindBlocks && row.State == "open" {
		// The sources are decided now (21.7: again at every finish), before
		// the session's row is locked: finding them reads the person's
		// mounts and the chunk index, which no chunk's request waits for.
		if c.blocks, err = s.prepareBlocks(ctx, u, row.SyncUpload); err != nil {
			return claimed{}, err
		}
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := store.New(tx)
		cur, err := lockSession(ctx, tq, u.ID, id)
		if db.NotFound(err) || err == nil && cur.ID != row.ID {
			return ErrUploadGone
		}
		if err != nil {
			return err
		}
		now := ss.now()
		c.row = cur.SyncUpload
		switch {
		case ss.expired(cur, now):
			return ErrUploadGone
		case cur.State == "finished", cur.leased:
			// Every finish asked counts as activity (10.1).
			return tq.TouchSyncUpload(ctx, store.TouchSyncUploadParams{ID: cur.ID, At: now})
		case cur.State != "open":
			// A dead finish's, met between liveSession and this lock:
			// settled on the next look.
			return errSessionLost
		}
		if c.chunks, err = tq.SyncUploadChunks(ctx, cur.ID); err != nil {
			return err
		}
		if err := tq.TouchSyncUpload(ctx, store.TouchSyncUploadParams{ID: cur.ID, At: now}); err != nil {
			return err
		}
		if kind == kindBlocks {
			if c.blocks == nil {
				return errSessionLost // opened again since the first look: look again
			}
			if need := c.blocks.need(c.chunks); len(need) > 0 {
				return &touched{ErrBlocksMissing.With(map[string]any{"need": need[:min(len(need), blocksMissingMax)]})}
			}
		} else if missing := missingChunks(cur.SyncUpload, c.chunks); len(missing) > 0 {
			return &touched{ErrUploadIncomplete.With(map[string]any{"missing": missing})}
		}
		// The same chunks joined before and found to be other bytes than
		// announced: the outcome is known without joining them again.
		if cur.JoinedSet != nil && *cur.JoinedSet == joinedKey(kind, c.chunks) && !bytes.Equal(cur.JoinedHash, cur.Hash) {
			return &touched{ErrHashMismatch.With(map[string]string{"expected": hashText(cur.Hash), "actual": hashText(cur.JoinedHash)})}
		}
		c.lease = newLease()
		n, err := tq.ClaimSyncUpload(ctx, store.ClaimSyncUploadParams{ID: cur.ID, Lease: c.lease, LeaseSecs: ss.timing.lease.Seconds(), At: now})
		if err == nil && n == 0 {
			return errSessionLost // not open after all (cannot be under the lock; looked at again)
		}
		return err
	})
	var t *touched
	if errors.As(err, &t) {
		// Refused after the activity was recorded: the transaction rolled
		// back, so record it again on its own (a refused finish is
		// activity too).
		_ = store.New(s.pool).TouchSyncUpload(context.WithoutCancel(ctx), store.TouchSyncUploadParams{ID: c.row.ID, At: ss.now()})
		if errors.Is(t.err, ErrBlocksMissing) {
			// Where the target's condition no longer holds, that is the
			// answer (21.7): when another writer replaced the file whose
			// old content was to supply the chunks, they are all missing,
			// and there is nothing to send for a write that cannot pass.
			in := startOf(c.row)
			if cerr := s.CheckWriteTo(WithEpochs(ctx, c.row.Epochs), u, in.Target, c.row.Size, in.options()); cerr != nil {
				return claimed{}, cerr
			}
		}
		return claimed{}, t.err
	}
	if errors.Is(err, errSessionLost) {
		return s.claimSession(ctx, u, id, kind)
	}
	return c, err
}

// joinedKey names what a join read, for remembering a whole that was not
// the announced hash: section 10's chunks by number and hash. A block
// upload's by its plan alone: a join that read every chunk with its
// manifest's hash read the bytes the manifest fixes, so the whole it gave
// is the whole every later join gives (the manifest is wrong; 21.7).
func joinedKey(kind string, chunks []store.SyncUploadChunk) string {
	if kind == kindBlocks {
		return "manifest"
	}
	return chunkSet(chunks)
}

// touched carries a refusal out of claimSession's transaction.
type touched struct{ err error }

func (t *touched) Error() string { return t.err.Error() }

// missingChunks are the numbers of the chunks not stored, the first 100
// (10.5).
func missingChunks(row store.SyncUpload, chunks []store.SyncUploadChunk) []int {
	have := make(map[int32]bool, len(chunks))
	for _, c := range chunks {
		have[c.N] = true
	}
	var out []int
	for n := int64(1); n <= chunkCount(row.Size, chunkSizeOf(row)) && len(out) < 100; n++ {
		if !have[int32(n)] {
			out = append(out, int(n))
		}
	}
	return out
}

// errSessionLost: the finish no longer holds its session (aborted, or
// taken over after its lease ran out); it makes nothing, and whoever asked
// looks at the session again.
var errSessionLost = errors.New("files: the upload's finish lost its session")

// joinRun is a join that FinishSession waits on: err is its outcome once
// done is closed.
type joinRun struct {
	sessionRun
	made Done
	err  error
}

// startJoin runs the join of a claimed session apart from the request
// (10.5: it does not depend on the request staying open), keeping the
// lease while it works.
func (s *Service) startJoin(ctx context.Context, u User, c claimed) *joinRun {
	ss := s.sessions
	run := &joinRun{sessionRun: sessionRun{done: make(chan struct{})}}
	ss.mu.Lock()
	ss.runs[c.row.ID] = &run.sessionRun
	ss.mu.Unlock()
	jctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		defer func() {
			cancel()
			ss.mu.Lock()
			if ss.runs[c.row.ID] == &run.sessionRun {
				delete(ss.runs, c.row.ID)
			}
			ss.mu.Unlock()
			close(run.done)
		}()
		gate := &sessionGate{sid: c.row.ID, lease: c.lease}
		// A lease lost before the gate stops the join; after it the write
		// is the session's own (its record also ends the lease), and a lost
		// renewal must not cut its last steps short.
		stop := s.keepLease(jctx, c.row.ID, c.lease, func() {
			if !gate.passed.Load() {
				cancel()
			}
		})
		run.made, run.err = s.join(jctx, u, c, gate)
		stop()
	}()
	return run
}

// keepLease renews a finish's lease until stop is called; a renewal that
// finds the session no longer this finish's cancels the join (an abort,
// or a takeover after a stall). Once the write is past its gate the
// cancellation no longer reaches it (an operation with an intent follows
// no request), which is right: it is then the session's file.
func (s *Service) keepLease(ctx context.Context, sid int64, lease string, lost func()) (stop func()) {
	ss := s.sessions
	every := max(ss.timing.lease/3, 10*time.Millisecond)
	end := make(chan struct{})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		t := time.NewTicker(every)
		defer t.Stop()
		q := store.New(s.pool)
		for {
			select {
			case <-end:
				return
			case <-t.C:
			}
			n, err := q.RenewSyncUpload(context.WithoutCancel(ctx), store.RenewSyncUploadParams{ID: sid, Lease: lease, LeaseSecs: ss.timing.lease.Seconds()})
			if err != nil {
				s.log.WarnContext(ctx, "files: an upload's lease was not renewed", "upload", sid, "err", err)
				continue
			}
			if n == 0 {
				lost()
				return
			}
		}
	}()
	return func() { close(end); <-ended }
}

// join makes the session's file: the chunks, read in order, go through
// the one write path, gated on this finish's lease. A refusal gives the
// session back open (a virus removes it: 10.5's table); a hash that is not
// the announced one is remembered with the chunks it came from.
func (s *Service) join(ctx context.Context, u User, c claimed, gate *sessionGate) (Done, error) {
	row := c.row
	// The epochs the session was started with are judged with the
	// finishing request's, if it named any (epochs.go: both must hold).
	ctx = WithEpochs(ctx, row.Epochs)
	s.crash("session:join")
	in := startOf(row)
	var body joinBody = &stagedChunks{ctx: ctx, s: s, chunks: c.chunks}
	if c.blocks != nil {
		body = s.newBlockBody(ctx, u, c.blocks, c.chunks)
	}
	defer body.Close()
	done, err := s.writeTo(ctx, u, in.Target, body, row.Size, in.options(), gate)
	s.crash("session:joined")
	bg := context.WithoutCancel(ctx)
	if err == nil {
		// The chunks served their purpose; the session keeps only its
		// answer (a recovered finish's chunks go with the session's expiry).
		s.dropChunks(bg, row.ID)
		body.made(bg, done.Row)
		return Done{Row: done.Row, Created: done.Created}, nil
	}
	q := store.New(s.pool)
	if errors.Is(err, errSessionLost) {
		return Done{}, err
	}
	if r := body.refusal(bg, row); r != nil {
		err = r
	}
	switch {
	case errors.Is(err, ErrUploadIncomplete), errors.Is(err, ErrBlocksMissing):
		// Asked for again: nothing else to remember.
	case errors.Is(err, ErrInfected):
		// Removed, chunks and all, before the refusal is answered.
		ferr := s.forgetSession(bg, row.ID)
		if ferr == nil {
			return Done{}, err
		}
		// Given back instead, so that it is not held for the lease's time;
		// the next finish scans it again and removes it then.
		s.log.WarnContext(ctx, "files: an infected upload's session was not removed", "upload", row.ID, "err", ferr)
	case errors.Is(err, ErrHashMismatch):
		if actual := mismatchActual(err); body.whole() && actual != nil {
			if jerr := q.JoinedSyncUpload(bg, store.JoinedSyncUploadParams{ID: row.ID, JoinedSet: joinedKey(row.Kind, c.chunks), JoinedHash: actual}); jerr != nil {
				s.log.WarnContext(ctx, "files: an upload's joined hash was not kept", "upload", row.ID, "err", jerr)
			}
		}
	}
	if _, rerr := q.ReleaseSyncUpload(bg, store.ReleaseSyncUploadParams{ID: row.ID, Lease: c.lease}); rerr != nil {
		// The lease runs out by itself; the session is open then.
		s.log.WarnContext(ctx, "files: an upload was not given back after a refused finish", "upload", row.ID, "err", rerr)
	}
	return Done{}, err
}

// mismatchActual is the hash a hash_mismatch refusal says the bytes had.
func mismatchActual(err error) []byte {
	f, ok := fault.As(err)
	if !ok {
		return nil
	}
	d, ok := f.Details.(map[string]string)
	if !ok {
		return nil
	}
	h, ok := strings.CutPrefix(d["actual"], "sha256:")
	if !ok {
		return nil
	}
	sum, err := hex.DecodeString(h)
	if err != nil || len(sum) != sha256.Size {
		return nil
	}
	return sum
}

// joinBody is what a join reads: the file's bytes in order, from section
// 10's chunks (stagedChunks) or a block upload's received chunks and
// source ranges (blockBody).
type joinBody interface {
	io.ReadCloser
	// whole says whether every byte was read, each chunk checked.
	whole() bool
	// refusal is the finish's answer when the join failed because a chunk
	// could not be had (its bytes lost, a source changed): the session is
	// left asking for it. nil: the write's own error stands.
	refusal(ctx context.Context, row store.SyncUpload) error
	// made is told the file once it is made, as recorded.
	made(ctx context.Context, row store.FsEntry)
}

// stagedChunks reads a session's chunks one after another from their
// staged bytes, opening each only when the one before is done.
type stagedChunks struct {
	ctx    context.Context
	s      *Service
	chunks []store.SyncUploadChunk
	next   int
	cur    io.ReadCloser
	eof    bool
	// lost is the chunk whose staged bytes were found gone.
	lost *store.SyncUploadChunk
}

func (c *stagedChunks) Read(p []byte) (int, error) {
	for {
		if c.cur == nil {
			if c.next == len(c.chunks) {
				c.eof = true
				return 0, io.EOF
			}
			r, err := c.s.store.ReadStaged(c.ctx, c.chunks[c.next].Staged)
			if errors.Is(err, storage.ErrNotFound) {
				// Gone: the session was aborted under the join (then the
				// finish answers what the session now is), or the bytes
				// were lost behind Hearth's back (join asks for the chunk
				// again). Never "not found": that would name the target.
				c.lost = &c.chunks[c.next]
				return 0, ErrUnavailable
			}
			if err != nil {
				return 0, err
			}
			c.cur = r
			c.next++
		}
		n, err := c.cur.Read(p)
		if errors.Is(err, io.EOF) {
			c.cur.Close()
			c.cur = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

// whole says whether every chunk was read to its end.
func (c *stagedChunks) whole() bool { return c.eof }

// refusal: a chunk's bytes are gone while its row stands: the row goes,
// and the finish asks for the chunk (10.5's own way back: 409 naming it),
// so a client that trusts the status sends it again.
func (c *stagedChunks) refusal(ctx context.Context, row store.SyncUpload) error {
	if c.lost == nil {
		return nil
	}
	if !c.s.dropLostChunk(ctx, row.ID, *c.lost) {
		return nil
	}
	return ErrUploadIncomplete.With(map[string]any{"missing": []int{int(c.lost.N)}})
}

// made: section 10's sessions leave nothing behind.
func (c *stagedChunks) made(context.Context, store.FsEntry) {}

// dropLostChunk removes the row of a chunk whose bytes were found gone,
// if it still names those bytes; it says whether it did.
func (s *Service) dropLostChunk(ctx context.Context, sid int64, c store.SyncUploadChunk) bool {
	n, err := store.New(s.pool).DropLostSyncUploadChunk(ctx, store.DropLostSyncUploadChunkParams{UploadID: sid, N: c.N, Staged: c.Staged})
	if err != nil {
		s.log.WarnContext(ctx, "files: a lost chunk's row was not removed", "upload", sid, "chunk", c.N, "err", err)
		return false
	}
	if n == 1 {
		s.log.WarnContext(ctx, "files: an upload's chunk was found without its bytes; it is asked for again", "upload", sid, "chunk", c.N)
	}
	return n == 1
}

func (c *stagedChunks) Close() error {
	if c.cur != nil {
		return c.cur.Close()
	}
	return nil
}

// sessionGate ties a write to the session whose finish it is. Its methods
// do nothing on nil (a write that is no session's finish).
type sessionGate struct {
	sid   int64
	lease string
	// passed is set once the gate let the write through.
	passed atomic.Bool
}

// id is the session's id for the write's intent (0: none).
func (g *sessionGate) id() int64 {
	if g == nil {
		return 0
	}
	return g.sid
}

// pass is the gate itself, run in the transaction that commits the
// write's intent: the session goes from finishing to committing only if
// this finish still holds it.
func (g *sessionGate) pass(ctx context.Context, tx pgx.Tx) error {
	if g == nil {
		return nil
	}
	n, err := store.New(tx).GateSyncUpload(ctx, store.GateSyncUploadParams{ID: g.sid, Lease: g.lease})
	if err != nil {
		return err
	}
	if n == 0 {
		return errSessionLost
	}
	return nil
}

// committed records that the gate's transaction committed: from then on
// the write is the session's own (keepLease no longer stops it).
func (g *sessionGate) committed() {
	if g != nil {
		g.passed.Store(true)
	}
}

// passNow passes the gate on its own, for a write that has no intent (to
// storage that cannot stage): committed before the far side is written.
func (g *sessionGate) passNow(ctx context.Context, h *held) error {
	if g == nil {
		return nil
	}
	if err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error { return g.pass(ctx, tx) }); err != nil {
		return err
	}
	g.committed()
	return nil
}

// unchanged records the finish of a write that found the file already so
// (same bytes, time and execute bit): the session is finished with the
// file as it is, under the hold that found it, gated as a write is.
func (g *sessionGate) unchanged(ctx context.Context, h *held, row store.FsEntry) error {
	if g == nil {
		return nil
	}
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := g.pass(ctx, tx); err != nil {
			return err
		}
		return finishedSession(ctx, store.New(tx), g.sid, row, false, h.s.sessions.now())
	})
}

// finishedSession marks session sid finished with the file row made (in
// the transaction that records it).
func finishedSession(ctx context.Context, q *store.Queries, sid int64, row store.FsEntry, created bool, at time.Time) error {
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	return q.FinishSyncUpload(ctx, store.FinishSyncUploadParams{ID: sid, Created: created, Result: raw, At: at})
}

// CheckWriteTo is the check a write by id makes before its body (8.2's
// early refusal), for an upload session's start: the target found by id
// (404, 409 not_folder), the name's rules, the conditions on what is there
// now (412, 409 exists or hash_unknown), rights, a lock in the way (423)
// and the quota for size (507). Everything is judged again, for good,
// under the hold of the finish.
func (s *Service) CheckWriteTo(ctx context.Context, u User, t Target, size int64, opt WriteOptions) error {
	id := t.File
	if id == 0 {
		id, opt.parentID = t.Parent, t.Parent
	} else {
		opt.EntryID = t.File
	}
	if t.File == 0 {
		if _, pe, err := s.PathOfID(ctx, u, t.Parent); err != nil {
			return err
		} else if !pe.IsDir {
			return ErrNotDir.With(Refused{Entry: &pe})
		}
	}
	return s.ByID(ctx, u, id, func(p string) error {
		if t.File == 0 {
			p = path.Join(p, t.Name)
		}
		l, err := s.resolve(ctx, u, p)
		if err != nil {
			return err
		}
		if t.File == 0 && l.isMountRoot() {
			// A new file under a mount's name (placement.go).
			return s.mountTaken(ctx, l.m)
		}
		w := &writing{s: s, u: u, l: l, opt: opt, size: size}
		old, err := w.early(ctx)
		if err != nil {
			return err
		}
		return lockedBy(s.locks.Check(ctx, l.m.key, l.inner, opt.LockTokens), old)
	})
}

// intentOf is an intent row as internal/files/intent reads it.
func intentOf(r store.FsIntent) intent.Intent { return intent.From(r) }
