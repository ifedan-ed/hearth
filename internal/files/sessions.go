package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/storage"
)

// Upload sessions of the sync API (docs/sync-api.md section 10): a file
// sent in numbered chunks of one fixed size, each with its hash, then
// joined and committed by a finish that may be asked again at any time.
// The session and its chunks are rows (migration sync_uploads); a chunk's
// bytes are staged in the primary store, out of sight, until the finish
// joins them. This file keeps the session; sessionfinish.go its finish.
//
// Invariants:
//
//   - A chunk is part of a session exactly when its row is: its bytes are
//     staged whole (storage.Stager: complete and flushed, or absent), its
//     length and hash checked, and only then is its row committed. A cut
//     connection or a death before that leaves bytes no row names, which
//     the staged-bytes sweep takes.
//   - Every change of a session's state locks its row first, in one
//     transaction: a chunk's record, a finish's claim, its gate and an
//     abort happen one after the other, never interleaved.
//   - A session's file is made only through the one write path (write.go
//     writeTo), whose recording transaction also marks the session
//     finished: the file and "finished" commit together, so no finish,
//     repeated or recovered, makes the file twice.
//   - What a session's time to live counts from is its last activity
//     (start, a chunk, a finish asked); a finished one's from its finish.

// The limits of upload sessions (docs/sync-api.md section 2): the sync API
// announces these in hello, and nothing else decides them.
const (
	// SessionChunkMin is the least size of every chunk but the last.
	SessionChunkMin = 1 << 20
	// SessionChunkMax is the most a chunk may be (and the body limit of
	// one request, bodyMax).
	SessionChunkMax = 50 << 20
	// SessionChunksMax bounds the chunks of one session.
	SessionChunksMax = 10000
	// SessionTTL is how long a session lives after its last activity, and
	// a finished one's answer after its finish.
	SessionTTL = 24 * time.Hour
)

// Errors of upload sessions (docs/sync-api.md 10, 14.2).
var (
	ErrUploadGone       = fault.New(404, "upload_gone", "No such upload: it expired, was aborted or never started")
	ErrUploadMismatch   = fault.Conflict("upload_mismatch", "An upload with this id was started with other values")
	ErrUploadFinished   = fault.Conflict("upload_finished", "The upload is finishing or finished")
	ErrUploadIncomplete = fault.Conflict("upload_incomplete", "Chunks of the upload are missing")
	ErrChunkRange       = fault.Invalid("chunk_range", "No such chunk in this upload")
	ErrChunkSize        = fault.Invalid("chunk_size", "The chunk is not this chunk's length")
	ErrSessionInvalid   = fault.Invalid("invalid", "Not a valid upload")
)

// sessionTiming is how a session's life is counted. Fixed in production;
// the tests shorten the lease and move the clock (export_test.go).
type sessionTiming struct {
	// ttl: SessionTTL.
	ttl time.Duration
	// lease is how long a finish's claim holds without being renewed: a
	// claim not renewed for this long belongs to a process that died.
	lease time.Duration
	// wait is how long a finish request waits for the join before it
	// answers 202 (docs/sync-api.md 10.5: 50 seconds).
	wait time.Duration
	// retry is the Retry-After of that 202.
	retry time.Duration
	// clock is the time sessions are judged by.
	clock func() time.Time
}

// sessions is the service's state for sessions: the timing and the
// finishes running in this process, so that a second finish asked here
// waits on the first instead of looking at the database in a loop.
type sessions struct {
	timing sessionTiming
	mu     sync.Mutex
	runs   map[int64]*sessionRun
}

func newSessions() *sessions {
	return &sessions{runs: map[int64]*sessionRun{}, timing: sessionTiming{ttl: SessionTTL, lease: 30 * time.Second,
		wait: 50 * time.Second, retry: 5 * time.Second, clock: time.Now}}
}

func (ss *sessions) now() time.Time { return ss.timing.clock().UTC().Truncate(time.Microsecond) }

// Session is an upload session as the sync API shows it.
type Session struct {
	ID string
	// State: "open", "finishing" or "finished".
	State     string
	Target    Target
	Size      int64
	Hash      []byte
	ChunkSize int64
	MTime     time.Time
	Exec      *bool
	IfMatch   string
	IfHash    []byte
	Chunks    []SessionChunk
	Expires   time.Time
	// Result is the file a finished session made, as recorded, and
	// Created whether it was made rather than replaced.
	Result  *store.FsEntry
	Created bool
}

// SessionChunk is one chunk stored.
type SessionChunk struct {
	N    int
	Size int64
	Hash []byte
}

// SessionStart is what a client asks to start (10.1). Exactly one of
// IfNoneMatch (a create) and IfMatch or IfHash (a replace) is given, as
// the target's form says.
type SessionStart struct {
	ID          string
	Target      Target
	Size        int64
	Hash        []byte
	ChunkSize   int64
	MTime       time.Time
	Exec        *bool
	IfNoneMatch bool
	IfMatch     string
	IfHash      []byte
}

// The kinds of upload session: section 10's, numbered chunks of one fixed
// size, and section 21's block uploads, whose chunks are those of the
// client's manifest (blocksession.go). Both share the row, the states,
// the lease, the gate and the finish; each door answers only for its own
// kind (another kind's session is "no such upload" there).
const (
	kindChunks = "chunks"
	kindBlocks = "blocks"
)

// chunkSizeOf is a section 10 session's chunk size (0 for a block upload,
// which has none).
func chunkSizeOf(row store.SyncUpload) int64 {
	if row.ChunkSize == nil {
		return 0
	}
	return *row.ChunkSize
}

// chunkCount is how many chunks a file of size bytes has in chunks of
// chunkSize.
func chunkCount(size, chunkSize int64) int64 { return (size + chunkSize - 1) / chunkSize }

// chunkLen is the length chunk n (from 1) must have.
func chunkLen(row store.SyncUpload, n int) int64 {
	cs := chunkSizeOf(row)
	return min(cs, row.Size-int64(n-1)*cs)
}

// validSessionID: 8 to 64 characters of [A-Za-z0-9_-] (10.1).
func validSessionID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// check refuses a start whose values are out of range (422 invalid) or
// whose conditions do not fit its target.
func (in SessionStart) check() error { return in.checkAs(kindChunks) }

// checkAs is check for a session of one kind: a block upload has no chunk
// size, and everything else is judged alike, in one order.
func (in SessionStart) checkAs(kind string) error {
	create := in.Target.File == 0
	chunks := kind == kindChunks
	switch {
	case !validSessionID(in.ID):
		return ErrSessionInvalid.With(map[string]any{"field": "id"})
	case create && (in.Target.Parent == 0 || in.Target.Name == ""), !create && (in.Target.Parent != 0 || in.Target.Name != ""):
		return ErrSessionInvalid.With(map[string]any{"field": "target"})
	case in.Size < 0:
		return ErrSessionInvalid.With(map[string]any{"field": "size"})
	case len(in.Hash) != sha256.Size:
		return ErrSessionInvalid.With(map[string]any{"field": "hash"})
	case chunks && (in.ChunkSize < SessionChunkMin || in.ChunkSize > SessionChunkMax):
		return ErrSessionInvalid.With(map[string]any{"field": "chunkSize"})
	case chunks && chunkCount(in.Size, in.ChunkSize) > SessionChunksMax:
		return ErrSessionInvalid.With(map[string]any{"field": "size"})
	case in.MTime.IsZero():
		return ErrSessionInvalid.With(map[string]any{"field": "mtime"})
	case create && (!in.IfNoneMatch || in.IfMatch != "" || in.IfHash != nil):
		return ErrSessionInvalid.With(map[string]any{"field": "ifNoneMatch"})
	case !create && (in.IfNoneMatch || in.IfMatch == "" && in.IfHash == nil):
		return ErrSessionInvalid.With(map[string]any{"field": "ifMatch"})
	}
	return nil
}

// options are the write options the session's finish writes with.
func (in SessionStart) options() WriteOptions {
	o := WriteOptions{MTime: in.MTime, IfMatch: in.IfMatch, IfHash: in.IfHash, Hash: in.Hash, Exec: in.Exec}
	if in.IfNoneMatch {
		o.IfNoneMatch = "*"
	}
	return o
}

// startOf is the start a session row was made from, to compare a repeated
// start with (10.1: the same id and exactly the same body).
func startOf(row store.SyncUpload) SessionStart {
	in := SessionStart{ID: row.UploadID, Size: row.Size, Hash: row.Hash, ChunkSize: chunkSizeOf(row), MTime: row.Mtime, Exec: row.Exec, IfHash: row.IfHash}
	if row.FileID != nil {
		in.Target.File = *row.FileID
	} else {
		in.Target.Parent, in.Target.Name, in.IfNoneMatch = *row.ParentID, *row.Name, true
	}
	if row.IfMatch != nil {
		in.IfMatch = *row.IfMatch
	}
	return in
}

// same says whether two starts ask the same thing.
func (in SessionStart) same(o SessionStart) bool {
	return in.ID == o.ID && in.Target == o.Target && in.Size == o.Size && bytes.Equal(in.Hash, o.Hash) &&
		in.ChunkSize == o.ChunkSize && in.MTime.Equal(o.MTime) && (in.Exec == nil) == (o.Exec == nil) &&
		(in.Exec == nil || *in.Exec == *o.Exec) && in.IfNoneMatch == o.IfNoneMatch && in.IfMatch == o.IfMatch &&
		bytes.Equal(in.IfHash, o.IfHash)
}

// sessRow is a session's row with whether a finish holds it at this
// moment. Leases are timed by the database's clock alone (the queries
// compute leased), so every instance judges a lease by the same time.
type sessRow struct {
	store.SyncUpload
	leased bool
}

// expired says whether a session is past its time to live at now: it is
// then gone for every request, before the sweep removes it. A session a
// finish holds is not expired, however old.
func (ss *sessions) expired(row sessRow, now time.Time) bool {
	if row.State == "finished" {
		return row.FinishedAt.Add(ss.timing.ttl).Before(now)
	}
	return row.ActiveAt.Add(ss.timing.ttl).Before(now) && !row.leased
}

// dead says whether a session was left mid-finish by a finish whose lease
// ran out (its process died, or stalled past its lease).
func dead(row sessRow) bool {
	return (row.State == "finishing" || row.State == "committing") && !row.leased
}

// getSession reads the person's session with this id.
func getSession(ctx context.Context, q *store.Queries, uid int64, id string) (sessRow, error) {
	r, err := q.GetSyncUpload(ctx, store.GetSyncUploadParams{UserID: uid, UploadID: id})
	return sessRow{r.SyncUpload, r.Leased}, err
}

// lockSession reads it with its row locked until the transaction ends.
func lockSession(ctx context.Context, q *store.Queries, uid int64, id string) (sessRow, error) {
	r, err := q.LockSyncUpload(ctx, store.LockSyncUploadParams{UserID: uid, UploadID: id})
	return sessRow{r.SyncUpload, r.Leased}, err
}

// StartSession starts an upload session, or answers the one already
// started with this id and the same values (created false; the start
// counts as activity). Its target and conditions are judged now, as a
// one-request write's would be before its body (early refusal), and again
// for good at the finish; quota is checked against the whole size now and
// again then, nothing reserved.
func (s *Service) StartSession(ctx context.Context, u User, in SessionStart) (Session, bool, error) {
	if in.Target.File == 0 && in.Exec == nil {
		x := false
		in.Exec = &x // a new file is not executable unless asked (10.1)
	}
	if err := in.check(); err != nil {
		return Session{}, false, err
	}
	in.MTime = in.MTime.UTC().Truncate(time.Microsecond)
	q := store.New(s.pool)
	for range 3 {
		row, err := s.liveSession(ctx, u, in.ID)
		switch {
		case err == nil:
			if row.Kind != kindChunks || !startOf(row.SyncUpload).same(in) {
				return Session{}, false, ErrUploadMismatch
			}
			if err := q.TouchSyncUpload(ctx, store.TouchSyncUploadParams{ID: row.ID, At: s.sessions.now()}); err != nil {
				return Session{}, false, err
			}
			if row, err = getSession(ctx, q, u.ID, in.ID); err != nil {
				return Session{}, false, err
			}
			out, err := s.sessionOf(ctx, row.SyncUpload)
			return out, false, err
		case !errors.Is(err, ErrUploadGone):
			return Session{}, false, err
		}
		if err := s.CheckWriteTo(ctx, u, in.Target, in.Size, in.options()); err != nil {
			return Session{}, false, err
		}
		p := store.AddSyncUploadParams{UserID: u.ID, UploadID: in.ID, Kind: kindChunks, Size: in.Size, Hash: in.Hash, ChunkSize: &in.ChunkSize,
			Mtime: in.MTime, ActiveAt: s.sessions.now(), Exec: in.Exec, IfHash: in.IfHash,
			// The device's epochs are a condition of the session, fixed
			// for its life like its etag (epochs.go; 10.1).
			Epochs: EpochsOf(ctx)}
		if in.Target.File != 0 {
			p.FileID = &in.Target.File
		} else {
			p.ParentID, p.Name = &in.Target.Parent, &in.Target.Name
		}
		if in.IfMatch != "" {
			p.IfMatch = &in.IfMatch
		}
		added, err := q.AddSyncUpload(ctx, p)
		if db.IsUniqueViolation(err) {
			continue // started at the same moment by a repeat: compare with it
		}
		if err != nil {
			return Session{}, false, err
		}
		out, err := s.sessionOf(ctx, added)
		return out, true, err
	}
	return Session{}, false, ErrUnavailable
}

// liveSession is the person's session with this id as it stands: settled
// if a finish left it with its lease run out, and ErrUploadGone when there
// is none or it expired (an expired one is forgotten on the way).
func (s *Service) liveSession(ctx context.Context, u User, id string) (sessRow, error) {
	if !validSessionID(id) {
		return sessRow{}, ErrUploadGone
	}
	q := store.New(s.pool)
	for range 3 {
		row, err := getSession(ctx, q, u.ID, id)
		if db.NotFound(err) {
			return row, ErrUploadGone
		}
		if err != nil {
			return row, err
		}
		switch {
		case dead(row):
			// Its finish died or stalled: its write's intent (if any) is
			// finished first, then the session is what that left.
			if err := s.settleSession(ctx, row); err != nil {
				return row, err
			}
			continue
		case s.sessions.expired(row, s.sessions.now()):
			err := s.forgetSession(ctx, row.ID)
			if errors.Is(err, errSessionCommitting) {
				continue // a finish passed its gate just now: look again
			}
			if err != nil {
				return row, err
			}
			return row, ErrUploadGone
		}
		return row, nil
	}
	return sessRow{}, ErrUnavailable
}

// liveSessionOf is liveSession for one door: a session of another kind is
// not one this door knows (ErrUploadGone), as if there were none.
func (s *Service) liveSessionOf(ctx context.Context, u User, id, kind string) (sessRow, error) {
	row, err := s.liveSession(ctx, u, id)
	if err == nil && row.Kind != kind {
		return sessRow{}, ErrUploadGone
	}
	return row, err
}

// settleSession puts right a session whose finish's lease ran out: an
// intent its finish committed is carried out (that records the file and
// marks the session finished in one transaction); then, with no intent of
// the session left and the lease still run out, the session is open again
// (ReopenSyncUpload checks both in its one statement, so a finish that
// passed its gate meanwhile is never undercut). A committing session with
// no intent is one whose write was undone, or one written to storage
// without intents (an external mount) whose finish died after its gate:
// whether the file was made there is unknown, and the next finish finds
// out (409 exists or 412).
//
// The wait for a held place is bounded by the finish's own wait: a place
// held longer answers 503, never a request open past it.
func (s *Service) settleSession(ctx context.Context, row sessRow) error {
	q := store.New(s.pool)
	its, err := q.SyncUploadIntents(ctx, row.ID)
	if err != nil {
		return err
	}
	for _, r := range its {
		fctx, cancel := context.WithTimeout(ctx, s.sessions.timing.wait)
		err := s.finish(fctx, intentOf(r), true)
		cancel()
		if err != nil {
			return ErrUnavailable
		}
	}
	// The row lock first, then the statement that looks for intents and
	// reopens: its snapshot begins once the lock is held, so a gate that
	// committed while this waited has its intent seen.
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := store.New(tx)
		if _, err := lockSession(ctx, tq, row.UserID, row.UploadID); err != nil {
			if db.NotFound(err) {
				return nil
			}
			return err
		}
		_, err := tq.ReopenSyncUpload(ctx, row.ID)
		return err
	})
}

// sessionOf is a session row with its chunks, as the API shows it.
func (s *Service) sessionOf(ctx context.Context, row store.SyncUpload) (Session, error) {
	in := startOf(row)
	out := Session{ID: row.UploadID, State: row.State, Target: in.Target, Size: row.Size, Hash: row.Hash, ChunkSize: chunkSizeOf(row),
		MTime: row.Mtime, Exec: row.Exec, IfMatch: in.IfMatch, IfHash: row.IfHash, Chunks: []SessionChunk{},
		Expires: row.ActiveAt.Add(s.sessions.timing.ttl)}
	switch row.State {
	case "committing":
		out.State = "finishing"
	case "finished":
		var e store.FsEntry
		if err := json.Unmarshal(row.Result, &e); err != nil {
			return out, fmt.Errorf("files: upload %d: its result: %w", row.ID, err)
		}
		out.Result, out.Created, out.Expires = &e, *row.Created, row.FinishedAt.Add(s.sessions.timing.ttl)
		return out, nil // its chunks are dropped once the file is made
	}
	chunks, err := store.New(s.pool).SyncUploadChunks(ctx, row.ID)
	if err != nil {
		return out, err
	}
	for _, c := range chunks {
		out.Chunks = append(out.Chunks, SessionChunk{N: int(c.N), Size: c.Size, Hash: c.Hash})
	}
	return out, nil
}

// SessionStatus is a session as it stands (10.3).
func (s *Service) SessionStatus(ctx context.Context, u User, id string) (Session, error) {
	row, err := s.liveSessionOf(ctx, u, id, kindChunks)
	if err != nil {
		return Session{}, err
	}
	return s.sessionOf(ctx, row.SyncUpload)
}

// chunkTarget is the place a session's chunks are staged for: among the
// uploads, so that a store encrypted at rest seals them as it seals every
// upload (CryptPolicy.SealFor), whatever folder the file will go to.
func chunkTarget(u User, row store.SyncUpload, n int) string {
	return "uploads/sync/" + strconv.FormatInt(u.ID, 10) + "/" + strconv.FormatInt(row.ID, 10) + "/" + strconv.Itoa(n)
}

// PutSessionChunk stores chunk n of a session: whole, of the length its
// number implies and with the hash announced, or not at all (10.2). The
// body is received before the session's row is locked, out of sight;
// sending a chunk again with the same hash changes nothing (unless the
// bytes stored for it are gone, then these take their place), with another
// hash replaces it.
func (s *Service) PutSessionChunk(ctx context.Context, u User, id string, n int, r io.Reader, size int64, hash []byte) (SessionChunk, error) {
	row, err := s.liveSessionOf(ctx, u, id, kindChunks)
	if err != nil {
		return SessionChunk{}, err
	}
	if row.State != "open" {
		return SessionChunk{}, ErrUploadFinished
	}
	if n < 1 || int64(n) > chunkCount(row.Size, chunkSizeOf(row.SyncUpload)) {
		return SessionChunk{}, ErrChunkRange
	}
	want := chunkLen(row.SyncUpload, n)
	if size != want {
		return SessionChunk{}, ErrChunkSize.With(map[string]int64{"expected": want})
	}
	if len(hash) != sha256.Size {
		return SessionChunk{}, ErrSessionInvalid.With(map[string]any{"field": "hash"})
	}
	return s.storeSessionChunk(ctx, u, row, n, r, size, hash, false)
}

// storeSessionChunk stores chunk n of session row, of either kind, once
// its door has judged n, size and hash against the session: the body
// staged out of sight with its length and hash checked as it passes, and
// only then its row committed under the session row's lock.
//
// byHash is a block upload's way: the chunk already stored is looked for
// by its hash, not its number, since one stored chunk serves every place
// the manifest names that hash (21.7). A chunk found so stands under the
// number it was first sent with, and these bytes are dropped (or take the
// place of bytes that are gone).
func (s *Service) storeSessionChunk(ctx context.Context, u User, row sessRow, n int, r io.Reader, size int64, hash []byte, byHash bool) (SessionChunk, error) {
	id := row.UploadID
	// stored is the chunk's row as it stands, if any.
	stored := func(ctx context.Context, q *store.Queries) (store.SyncUploadChunk, error) {
		if byHash {
			return q.SyncUploadChunkByHash(ctx, store.SyncUploadChunkByHashParams{UploadID: row.ID, Hash: hash})
		}
		return q.GetSyncUploadChunk(ctx, store.GetSyncUploadChunkParams{UploadID: row.ID, N: int32(n)})
	}
	sum := sha256.New()
	st, err := s.store.Stage(ctx, chunkTarget(u, row.SyncUpload, n), io.TeeReader(r, sum), size)
	if err != nil {
		// A body cut short or longer than announced: nothing was kept.
		return SessionChunk{}, chunkStoreErr(err)
	}
	got := sum.Sum(nil)
	drop := st.Ref // the staged bytes to remove at the end: these, or the ones they replace
	defer func() {
		if drop != "" {
			_ = s.store.Unstage(context.WithoutCancel(ctx), drop)
		}
	}()
	if !bytes.Equal(got, hash) {
		return SessionChunk{}, ErrHashMismatch.With(map[string]string{"expected": hashText(hash), "actual": hashText(got)})
	}
	s.crash("session:chunk-staged")
	q := store.New(s.pool)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := store.New(tx)
		cur, err := lockSession(ctx, tq, u.ID, id)
		if db.NotFound(err) || err == nil && cur.ID != row.ID {
			return ErrUploadGone
		}
		if err != nil {
			return err
		}
		now := s.sessions.now()
		if s.sessions.expired(cur, now) {
			return ErrUploadGone
		}
		if cur.State != "open" {
			return ErrUploadFinished
		}
		old, err := stored(ctx, tq)
		if err != nil && !db.NotFound(err) {
			return err
		}
		at := int32(n) // the row's number: this chunk's, or the one its hash is stored under
		if err == nil && byHash {
			at = old.N
		}
		keep := err == nil && bytes.Equal(old.Hash, got)
		if keep {
			// The same chunk again: what is stored stands, if its bytes do.
			if _, err := s.store.StagedInfo(ctx, old.Staged); errors.Is(err, storage.ErrNotFound) {
				keep = false
			} else if err != nil {
				return err
			}
		}
		if !keep {
			if err := tq.PutSyncUploadChunk(ctx, store.PutSyncUploadChunkParams{UploadID: cur.ID, N: at, Size: size, Hash: got, Staged: st.Ref}); err != nil {
				return err
			}
			drop = old.Staged // "" when there was none
		}
		return tq.TouchSyncUpload(ctx, store.TouchSyncUploadParams{ID: cur.ID, At: now})
	})
	if err != nil {
		// Not recorded, as far as this process knows; but a commit whose
		// answer was lost may have recorded these bytes. They go only if
		// no row names them, so a row never names bytes that are gone.
		drop = ""
		if c, gerr := stored(context.WithoutCancel(ctx), q); gerr == nil && c.Staged == st.Ref {
			return SessionChunk{N: n, Size: size, Hash: got}, nil
		} else if gerr == nil || db.NotFound(gerr) {
			drop = st.Ref
		}
		return SessionChunk{}, err
	}
	return SessionChunk{N: n, Size: size, Hash: got}, nil
}

// chunkStoreErr maps a failure to stage a chunk: a store out of space is
// 507 (10.2: the server's own space for uploads is full; retry later).
func chunkStoreErr(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return ErrQuota.With(map[string]string{"scope": "server"})
	}
	return mapStorageErr(err)
}

// AbortSession removes a session and its chunks (10.6); none is no error.
// A finished session is only forgotten: its file stays. A session whose
// write has passed its gate (committing) is not cut off: the abort waits
// for that write to end, so that once it has answered no file of this
// session can still appear (10.5: a client aborts before it plans again);
// past the finish's wait it answers 503 and the client asks again.
func (s *Service) AbortSession(ctx context.Context, u User, id string) error {
	return s.abortSession(ctx, u, id, kindChunks)
}

// abortSession is the abort of one door: a session of another kind is not
// this door's, and is left alone as if there were none.
func (s *Service) abortSession(ctx context.Context, u User, id, kind string) error {
	if !validSessionID(id) {
		return nil
	}
	q := store.New(s.pool)
	deadline := time.Now().Add(s.sessions.timing.wait)
	for {
		if time.Now().After(deadline) {
			return ErrUnavailable
		}
		row, err := getSession(ctx, q, u.ID, id)
		if db.NotFound(err) || err == nil && row.Kind != kind {
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case row.State == "committing" && row.leased:
			s.sessions.waitRun(ctx, row.ID, 200*time.Millisecond)
			continue
		case dead(row):
			// Bounded by the abort's own deadline, not a wait of its own.
			sctx, cancel := context.WithDeadline(ctx, deadline)
			err := s.settleSession(sctx, row)
			cancel()
			if err != nil {
				if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
					return ErrUnavailable // past the abort's own wait: asked again
				}
				return err
			}
			continue
		}
		err = s.forgetSession(ctx, row.ID)
		if errors.Is(err, errSessionCommitting) {
			continue // its finish passed the gate just now: wait for it
		}
		return err
	}
}

// errSessionCommitting: the session's finish passed its gate after the
// caller looked; the caller looks again.
var errSessionCommitting = errors.New("files: the upload's finish is committing")

// forgetSession removes a session's row and then its chunks' bytes,
// unless its finish is committing (errSessionCommitting). A finish that
// is only joining loses its session: its gate finds no row and it makes
// nothing.
func (s *Service) forgetSession(ctx context.Context, sid int64) error {
	var refs []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := store.New(tx)
		row, err := tq.SyncUploadByID(ctx, sid)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		cur, err := lockSession(ctx, tq, row.UserID, row.UploadID)
		if db.NotFound(err) || err == nil && cur.ID != sid {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.State == "committing" {
			return errSessionCommitting
		}
		chunks, err := tq.SyncUploadChunks(ctx, sid)
		if err != nil {
			return err
		}
		for _, c := range chunks {
			refs = append(refs, c.Staged)
		}
		return tq.DeleteSyncUpload(ctx, sid)
	})
	if err != nil {
		return err
	}
	s.unstageAll(ctx, refs)
	return nil
}

// dropChunks removes a finished session's chunks: rows, then bytes. The
// session's answer stays for its time to live; its chunks are not needed
// for it.
func (s *Service) dropChunks(ctx context.Context, sid int64) {
	refs, err := store.New(s.pool).DropSyncUploadChunks(ctx, sid)
	if err != nil {
		s.log.WarnContext(ctx, "files: a finished upload's chunks were not dropped; its expiry will", "upload", sid, "err", err)
		return
	}
	s.unstageAll(ctx, refs)
}

// unstageAll removes staged bytes whose rows are gone. A death before
// this leaves bytes no row names, which the staged-bytes sweep takes.
func (s *Service) unstageAll(ctx context.Context, refs []string) {
	for _, ref := range refs {
		if err := s.store.Unstage(context.WithoutCancel(ctx), ref); err != nil {
			s.log.WarnContext(ctx, "files: an upload's chunk was not removed; the sweep will", "staged", ref, "err", err)
		}
	}
}

// ExpireSessions removes the sessions past their time to live: unfinished
// ones idle for SessionTTL with no finish holding them, finished ones
// SessionTTL after their finish. It gives how many it removed.
func (s *Service) ExpireSessions(ctx context.Context) (int, error) {
	q := store.New(s.pool)
	n := 0
	for {
		rows, err := q.ExpiredSyncUploads(ctx, s.sessions.now().Add(-s.sessions.timing.ttl))
		if err != nil {
			return n, err
		}
		took := 0
		for _, r := range rows {
			row := sessRow{r.SyncUpload, r.Leased}
			if dead(row) {
				if err := s.settleSession(ctx, row); err != nil {
					s.log.WarnContext(ctx, "files: an expired upload could not be settled", "upload", row.ID, "err", err)
				}
				continue // the next sweep finds it settled
			}
			if !s.sessions.expired(row, s.sessions.now()) {
				continue // a finish holds it
			}
			if err := s.forgetSession(ctx, row.ID); err != nil && !errors.Is(err, errSessionCommitting) {
				return n, err
			}
			n++
			took++
		}
		if took == 0 || len(rows) < 500 {
			return n, nil
		}
	}
}

// newLease is a finish's claim on a session: random, so a renewal or a
// gate by any other finish is refused.
func newLease() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// chunkSet names the chunks a join read ("n:hash", in order): a finish
// over the same chunks knows the join's outcome without joining again.
func chunkSet(chunks []store.SyncUploadChunk) string {
	var b strings.Builder
	for i, c := range chunks {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(int(c.N)))
		b.WriteByte(':')
		b.WriteString(hex.EncodeToString(c.Hash))
	}
	return b.String()
}
