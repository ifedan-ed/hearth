package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/files/intent"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Writing a file's content: created or replaced, by every door (WebDAV
// PUT, the web upload, an Office save, the finish of an upload, the sync
// API, a copy, a version's restore). docs/sync-server.md 5.1 has the steps
// and what a kill between any two of them leaves.
//
// Invariants (S-numbers are docs/sync-server.md's):
//
//   - The body is received, hashed, scanned and flushed out of sight
//     before the hold is taken; nothing of it can be read at the place
//     until it is published, whole, in one step (S7). A body whose hash is
//     not the one announced, or that the scanner refuses in strict mode,
//     never reaches the place.
//   - The conditions are judged under the hold, on the row read there
//     (S6). Of any number of writers with one condition, one passes.
//   - A write that would change nothing (same hash, time and execute bit)
//     changes nothing: no version, no number, the etag kept (S9, S10).
//   - What the write displaces has a second name before the new bytes are
//     published (S8), and its version row commits with the entry's row.
//   - The entry's row, its hash, its new etag and its number commit
//     together, after the bytes are at the place (S1, S9, S10, S12).
//
// Storage without staging (external and remote mounts) is written under
// the hold with the backend's own Write: the conditions hold there too,
// but the bytes pass while the place is held and nothing displaced is
// kept (docs/sync-server.md section 8).

// WriteOptions refine a write.
type WriteOptions struct {
	// MTime sets the file's time (sync clients send theirs); zero: now.
	MTime time.Time
	// IfMatch: write only if the file's etag is still this ("*": exists).
	IfMatch string
	// IfNoneMatch "*": write only if nothing is there yet.
	IfNoneMatch string
	// IfHash: write only if the file's stored content hash is this.
	IfHash []byte
	// EntryID, when not 0: write only if the file at the path is this
	// entry (the sync API names files by id, byid.go).
	EntryID int64
	// Hash, when set, is the SHA-256 the sender announced for the body:
	// other bytes are refused (ErrHashMismatch) and nothing is stored.
	Hash []byte
	// Exec sets the execute bit; nil keeps it (false for a new file).
	Exec *bool
	// LockTokens are the WebDAV lock tokens the request holds.
	LockTokens []string
	// parentID, when not 0: the folder written into must be this entry
	// (WriteTo sets it for a create by the folder's id).
	parentID int64
}

// cond is the options' conditions.
func (o WriteOptions) cond() Cond {
	return Cond{IfMatch: o.IfMatch, IfNoneMatch: o.IfNoneMatch == "*", IfHash: o.IfHash, ID: o.EntryID}
}

// Done is what a change answers: the entry as the change's own
// transaction left it (not as a later read would find it: another change
// may have followed), seen through the mount it was reached by.
type Done struct {
	Node Node
	// Row is the entry's row as recorded.
	Row store.FsEntry
	// Created: the change made the entry; false when it replaced one.
	Created bool
	// Unchanged: the change found everything already so and did nothing.
	Unchanged bool
}

// Write stores r at p, creating or replacing a file. size is -1 when not
// known. The old content becomes a version; the new one is scanned for
// viruses, and counted against the quota.
func (s *Service) Write(ctx context.Context, u User, p string, r io.Reader, size int64, opt WriteOptions) (Node, bool, error) {
	d, err := s.WriteEntry(ctx, u, p, r, size, opt)
	return d.Node, d.Created, err
}

// WriteEntry is Write that also answers the entry's row as recorded.
func (s *Service) WriteEntry(ctx context.Context, u User, p string, r io.Reader, size int64, opt WriteOptions) (Done, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Done{}, err
	}
	return s.writeAs(ctx, u, l, r, size, opt, true)
}

// Target names where a write by id goes: a new file Name in the folder
// Parent, or the content of the file File.
type Target struct {
	Parent int64
	Name   string
	File   int64
}

// WriteTo is WriteEntry for the doors that name entries by id (the sync
// API). The body is received once; if the folder or file named was moved
// between the id's lookup and the hold, the write is tried again at its
// new place with the bytes already received, so it lands in that folder
// or file or nowhere, never at whatever now has the old path.
func (s *Service) WriteTo(ctx context.Context, u User, t Target, r io.Reader, size int64, opt WriteOptions) (Done, error) {
	return s.writeTo(ctx, u, t, r, size, opt, nil)
}

// writeTo is WriteTo for an upload session's finish too: gate, when not
// nil, ties the write's commit to the session (sessionfinish.go).
func (s *Service) writeTo(ctx context.Context, u User, t Target, r io.Reader, size int64, opt WriteOptions, gate *sessionGate) (Done, error) {
	id := t.File
	if id == 0 {
		id, opt.parentID = t.Parent, t.Parent
	} else {
		opt.EntryID = t.File
	}
	var w *writing
	var done Done
	err := s.ByID(ctx, u, id, func(p string) error {
		if t.File == 0 {
			p = path.Join(p, t.Name)
		}
		l, err := s.resolve(ctx, u, p)
		if err != nil {
			return err
		}
		if t.File == 0 && l.isMountRoot() {
			// A new file in a folder named by id, under a mount's name: the
			// name is the mount's (placement.go), not the mount's own top
			// to write over.
			return s.mountTaken(ctx, l.m)
		}
		if w == nil {
			w = &writing{s: s, u: u, l: l, opt: opt, size: size, announce: true, gate: gate}
			if err := w.receive(ctx, r); err != nil {
				return err
			}
		} else if err := w.retarget(ctx, l); err != nil {
			return err
		}
		done, err = w.finish(ctx)
		return err
	})
	if w != nil {
		w.drop(ctx)
	}
	return done, err
}

// writeAs writes r at l. announce says whether the write is told to the
// activity feed as a write ("created", "changed"); a copy or a version's
// restore tells of itself.
func (s *Service) writeAs(ctx context.Context, u User, l loc, r io.Reader, size int64, opt WriteOptions, announce bool) (Done, error) {
	w := &writing{s: s, u: u, l: l, opt: opt, size: size, announce: announce}
	defer w.drop(ctx)
	if err := w.receive(ctx, r); err != nil {
		return Done{}, err
	}
	return w.finish(ctx)
}

// writeStaged is WriteEntry for bytes that are staged whole in the primary
// store already (an upload put together in place): they are read once,
// for their hash and the scan, and published as they are. Refused, they
// stay the caller's. Made, they are the file's; or dropped here, when the
// place took a copy of them (storage that cannot stage) or already had
// them (an unchanged file). Where what goes to the place is sealed (its
// folder is encrypted at rest), plain staged bytes cannot be published:
// they go through the ordinary write, which seals them.
func (s *Service) writeStaged(ctx context.Context, u User, p string, st storage.Staged, opt WriteOptions) (Done, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Done{}, err
	}
	unstage := func() { _ = s.store.Unstage(context.WithoutCancel(ctx), st.Ref) }
	full, _ := stagingOf(l)
	fit := false
	if s.parts != nil {
		if fit, err = s.parts.PartsFit(ctx, full); err != nil {
			return Done{}, mapStorageErr(err)
		}
	}
	if !fit {
		r, err := s.store.ReadStaged(ctx, st.Ref)
		if err != nil {
			return Done{}, mapStorageErr(err)
		}
		defer r.Close()
		done, err := s.writeAs(ctx, u, l, r, st.Size, opt, true)
		if err == nil {
			unstage()
		}
		return done, err
	}
	w := &writing{s: s, u: u, l: l, opt: opt, size: st.Size, announce: true}
	if err := w.adopt(ctx, st); err != nil {
		return Done{}, err
	}
	done, err := w.finish(ctx)
	if err == nil && !w.handed {
		unstage()
	}
	return done, err
}

// writing is one write on its way: what the request asked, and what was
// received of it.
type writing struct {
	s        *Service
	u        User
	l        loc
	opt      WriteOptions
	size     int64
	announce bool
	// gate, when not nil, is the upload session this write finishes: its
	// commit is gated on the session and records the session finished
	// with it (sessionfinish.go).
	gate *sessionGate

	// inE2EE says the place is inside an end-to-end folder, where head,
	// the content's first bytes, must be a sealed file's (sealed).
	inE2EE bool
	head   []byte

	// received says the body was received out of sight, in the primary
	// store's staging (always, once receive succeeded); staged that the
	// place is on the primary store, where those bytes are published,
	// rather than storage that cannot stage, where they are copied to the
	// place under the hold (direct).
	received, staged bool
	// full is the place in the primary store (or spoolTarget), st the
	// received bytes, handed whether an intent has taken them over.
	full   string
	st     storage.Staged
	handed bool
	// kept says the staged bytes stay their owner's when the write is
	// refused (an upload put together in place: its finish may be asked
	// again), so drop leaves them.
	kept bool
	// body, sumh and c are the stream, its hash and the scan's watch; sum
	// the bytes' SHA-256 once all were read; settled the scan's word.
	body    io.Reader
	sumh    hash.Hash
	c       *content
	sum     []byte
	settled settled
}

// receive checks what can be checked before the body (the courtesy check
// of 8.2) and, on the primary store, receives the body out of sight:
// hashed, scanned, flushed. A body that is not the one announced, or that
// the scanner refuses, ends here: nothing of it was ever at the place.
func (w *writing) receive(ctx context.Context, r io.Reader) error {
	s, l := w.s, w.l
	early, err := w.early(ctx)
	if err != nil {
		return err
	}
	w.head, r = headOf(r)
	if err := w.sealed(); err != nil {
		return err
	}
	set, err := s.ScanSettings(ctx)
	if err != nil {
		return err
	}

	// Hash while receiving (the content hash sync clients compare, which
	// the virus scan's verdict memory uses too), and watch the bytes for
	// the virus scan (scanwrite.go): they go to the store, the hash and
	// the scan at once, so a large upload is not read twice. A large body
	// is watched beside its write (beside.go), so hashing it does not add
	// to the time the write takes.
	// A body of no announced length could not be judged against the quota
	// above: it is received only as far as the place has room (what is
	// there now gives its size back), not whole and then refused.
	var bound *capped
	if w.size < 0 {
		room, err := s.read().room(ctx, l.m)
		if err != nil {
			return err
		}
		if room >= 0 {
			bound = &capped{r: r, left: room + sizeOf(early), over: ErrQuota}
			r = bound
		}
	}
	w.sumh = sha256.New()
	w.c = newContent(ctx, s, set, w.sumh)
	body := watch(r, io.MultiWriter(w.sumh, w.c), w.size)
	w.body = body

	// Received out of sight in every case: for the primary store at the
	// place's own staging, for storage that cannot stage as spooled bytes
	// in the primary store. So a body that is refused (its hash, the
	// scan) is refused before anything at the place is touched, and no
	// body is ever received while a place is held.
	w.full, w.staged = stagingOf(l)
	w.st, err = s.store.Stage(ctx, w.full, w.body, w.size)
	// The watchers have seen every byte read before their results count.
	body.wait()
	w.settled = s.settle(ctx, w.c, l, err, func(ctx context.Context) (io.ReadCloser, error) { return s.store.ReadStaged(ctx, w.st.Ref) })
	if bound != nil && bound.hit {
		return ErrQuota
	}
	if err != nil {
		return mapStorageErr(err)
	}
	w.received = true
	if err := w.refusedByScan(ctx, w.settled, early); err != nil {
		return err
	}
	w.sum = w.sumh.Sum(nil)
	return w.announced()
}

// stagingOf is where the bytes of a write at l are staged for in the
// primary store, and whether they are published there (staged) or copied
// to storage that cannot stage (spooled).
func stagingOf(l loc) (full string, staged bool) {
	sub, primary := l.m.backend.(*storage.Sub)
	if primary && l.m.versioned {
		return sub.Full(l.inner), true
	}
	return spoolTarget, false
}

// adoptBuffer is the buffer staged bytes are read through for their hash.
const adoptBuffer = 1 << 20

// adopt is receive for bytes that are staged already, whole and flushed
// (an upload put together in place, uploads.go): the same checks before,
// then one read of them for the hash and the scan's watch, and no second
// copy. A refusal ends here as in receive, and the bytes stay their
// owner's (kept).
func (w *writing) adopt(ctx context.Context, st storage.Staged) error {
	s, l := w.s, w.l
	early, err := w.early(ctx)
	if err != nil {
		return err
	}
	set, err := s.ScanSettings(ctx)
	if err != nil {
		return err
	}
	w.sumh = sha256.New()
	w.c = newContent(ctx, s, set, w.sumh)
	w.full, w.staged = stagingOf(l)
	w.st, w.kept = st, true
	open := func(ctx context.Context) (io.ReadCloser, error) { return s.store.ReadStaged(ctx, st.Ref) }
	r, err := open(ctx)
	if err == nil {
		var n int64
		var body io.Reader
		w.head, body = headOf(r)
		if err = w.sealed(); err == nil {
			// The reader alone behind a plain io.Reader, so the copy goes
			// through this buffer whatever shortcuts the file offers.
			n, err = io.CopyBuffer(io.MultiWriter(w.sumh, w.c), struct{ io.Reader }{body}, make([]byte, adoptBuffer))
		}
		r.Close()
		if err == nil && n != st.Size {
			err = fmt.Errorf("files: staged bytes are %d long, expected %d", n, st.Size)
		}
	}
	w.settled = s.settle(ctx, w.c, l, err, open)
	if err != nil {
		return mapStorageErr(err)
	}
	w.received = true
	if err := w.refusedByScan(ctx, w.settled, early); err != nil {
		return err
	}
	w.sum = w.sumh.Sum(nil)
	return w.announced()
}

// early is the check made before a body is received (8.2's courtesy):
// the device's epochs (epochs.go), the name's rules, the edge of an
// end-to-end folder, the row at the place as it is now against the
// conditions and rights, and the quota for w.size when it is known. It answers that row (nil: nothing there).
func (w *writing) early(ctx context.Context) (*store.FsEntry, error) {
	s, l := w.s, w.l
	if err := s.read().judgeEpochs(ctx); err != nil {
		return nil, err
	}
	// The name written: a link to one file shows it at "/", so there the
	// name is the stored file's own.
	name := storage.Name(l.user)
	if l.user == "/" {
		name = storage.Name(l.inner)
	}
	if !ValidName(name) {
		return nil, ErrInvalid
	}
	if l.inner == "" {
		// A mount's root is written only when it is a file: one that a
		// person of another server shared.
		if e, err := s.ensure(ctx, l.m.key, l.m.backend, ""); err != nil {
			return nil, err
		} else if e.IsDir {
			return nil, ErrInvalid
		}
	}
	var err error
	if w.inE2EE, err = s.checkE2EEName(ctx, l); err != nil {
		return nil, err
	}
	early, err := s.entry(ctx, l.m.key, l.inner)
	if err != nil {
		return nil, err
	}
	if err := w.judge(early, false); err != nil {
		return nil, err
	}
	if w.size >= 0 {
		if err := s.read().checkQuota(ctx, l.m, w.size-sizeOf(early)); err != nil {
			return nil, err
		}
	}
	return early, nil
}

// sealed refuses plain bytes bound for an end-to-end folder.
func (w *writing) sealed() error {
	if !w.inE2EE {
		return nil
	}
	return checkSealed(w.head)
}

// announced refuses bytes that are not the bytes the sender announced.
func (w *writing) announced() error {
	if w.opt.Hash != nil && !bytes.Equal(w.opt.Hash, w.sum) {
		return ErrHashMismatch.With(map[string]string{"expected": hashText(w.opt.Hash), "actual": hashText(w.sum)})
	}
	return nil
}

// retarget points the write at another place: where the folder or file
// named by id is now (R40: an id means the entry where it is at the
// commit). What the early check judged for the old place is judged again
// for the new one (the name's rules there, the edge of an end-to-end
// folder, sealed bytes inside one); rights, conditions, locks and quota
// are judged under the hold as always. Bytes bound for a new place of the primary store are staged
// again for it, so that a store which seals by place (a folder encrypted
// at rest, another storage) seals them exactly as a write made there
// would.
func (w *writing) retarget(ctx context.Context, l loc) error {
	if l.inner == "" {
		return ErrInvalid
	}
	var err error
	if w.inE2EE, err = w.s.checkE2EEName(ctx, l); err != nil {
		return err
	}
	if err := w.sealed(); err != nil {
		return err
	}
	sub, primary := l.m.backend.(*storage.Sub)
	w.staged = primary && l.m.versioned
	if w.staged {
		if full := sub.Full(l.inner); full != w.full {
			if err := w.restage(ctx, full); err != nil {
				return err
			}
			w.full = full
		}
	}
	w.l = l
	return nil
}

// restage stages the received bytes again for full and drops the first
// staging. The bytes are read back as received (plain), so their hash
// and the scan's word stand.
func (w *writing) restage(ctx context.Context, full string) error {
	st := w.s.store
	r, err := st.ReadStaged(ctx, w.st.Ref)
	if err != nil {
		return mapStorageErr(err)
	}
	defer r.Close()
	again, err := st.Stage(ctx, full, r, w.st.Size)
	if err != nil {
		return mapStorageErr(err)
	}
	_ = st.Unstage(context.WithoutCancel(ctx), w.st.Ref)
	w.st = again
	return nil
}

// drop removes the staged bytes unless an intent took them over or they
// are kept for their owner.
func (w *writing) drop(ctx context.Context) {
	if w.received && !w.handed && !w.kept {
		w.handed = true
		_ = w.s.store.Unstage(context.WithoutCancel(ctx), w.st.Ref)
	}
}

// finish makes the received write visible and records it, under the hold
// of its place.
func (w *writing) finish(ctx context.Context) (Done, error) {
	if !w.staged {
		return w.direct(ctx)
	}
	s, l := w.s, w.l
	var done Done
	err := s.holdChange(ctx, section.Set{Excl: []section.Place{place(l.m.key, l.inner)}}, func(h *held) error {
		pe, old, err := w.judged(ctx, h)
		if err != nil {
			return err
		}
		if w.same(old) {
			done = Done{Node: node(l.m, *old), Row: *old, Unchanged: true}
			// Nothing to make: a session's finish is recorded here, as
			// having found the file already so.
			return w.gate.unchanged(ctx, h, *old)
		}
		if err := w.allowed(ctx, h, pe, old, w.st.Size); err != nil {
			return err
		}
		if w.kept {
			// The upload may have been dropped, or finished by another
			// request, since its bytes were read: gone, there is nothing to
			// publish (and steps would take them for published already).
			if _, err := s.store.StagedInfo(ctx, w.st.Ref); err != nil {
				return mapStorageErr(err)
			}
		}
		op := &writeOp{Full: w.full, Staged: w.st.Ref, Size: w.st.Size, Hash: w.sum, MTime: w.opt.MTime, Exec: w.opt.Exec, ETag: newETag(), Author: w.u.ID,
			Session: w.gate.id()}
		if old != nil {
			op.FileID = old.ID
			// The old content is kept as a version unless the new bytes
			// are the same bytes (a change of time or execute bit alone).
			if !bytes.Equal(old.ContentHash, w.sum) {
				op.Version = versionID()
			}
		}
		// From the intent on the staged bytes are the operation's: it
		// publishes them or, undone, drops them itself.
		w.handed = true
		var g gate // a nil interface for a write that is no session's, never a nil pointer in one
		if w.gate != nil {
			g = w.gate
		}
		if err := h.beginGated(ctx, intent.Write, place(l.m.key, l.inner), nil, op, g); err != nil {
			if errors.Is(err, errSessionLost) {
				w.handed = false // refused at the gate: no intent took them
			}
			return err
		}
		done = Done{Node: node(l.m, op.row), Row: op.row, Created: old == nil}
		return nil
	})
	if err != nil || done.Unchanged {
		return done, err
	}
	s.afterWrite(ctx, done.Row, w.c, w.settled)
	if !done.Created {
		// Thinning the versions is tidying, not part of the write.
		if err := s.expireVersions(context.WithoutCancel(ctx), done.Row); err != nil {
			s.log.WarnContext(ctx, "files: versions not thinned", "file", done.Row.ID, "err", err)
		}
	}
	w.tell(ctx, done)
	return done, nil
}

// judged reads, under the hold, the folder written into and the row at
// the place, and judges the write on them. The folder first: a write
// that names its folder by id must not be judged against whatever now has
// that folder's old path.
func (w *writing) judged(ctx context.Context, h *held) (store.FsEntry, *store.FsEntry, error) {
	l := w.l
	if l.inner == "" { // a mount that is one file (early): no folder above
		old, err := w.present(ctx, h)
		if err == nil {
			err = w.judge(old, true)
		}
		return store.FsEntry{}, old, err
	}
	pe, err := h.adopt(ctx, l.m.key, l.m.backend, storage.Parent(l.inner))
	if w.opt.parentID != 0 && (errors.Is(err, ErrNotFound) || err == nil && pe.ID != w.opt.parentID) {
		return pe, nil, errElsewhere
	}
	if err != nil {
		return pe, nil, err
	}
	if !pe.IsDir {
		return pe, nil, ErrNotDir.With(Refused{Entry: &pe})
	}
	old, err := w.present(ctx, h)
	if err != nil {
		return pe, nil, err
	}
	if err := w.judge(old, true); err != nil || old != nil {
		return pe, old, err
	}
	// A new file: its name must not be a mount's (placement.go).
	return pe, nil, h.mountNamed(ctx, l.m.key, l.inner)
}

// tell records the write in the activity feed.
func (w *writing) tell(ctx context.Context, done Done) {
	if !w.announce {
		return
	}
	action := "changed"
	if done.Created {
		action = "created"
	}
	w.s.activity(ctx, w.u, w.l, action, &done.Row, nil)
}

func sizeOf(e *store.FsEntry) int64 {
	if e == nil {
		return 0
	}
	return e.Size
}

// present is the row at the place under the hold: the cached one, or a
// file found on the backend with no row yet (adopted, as the scanner
// would, so that it is replaced and versioned like any other); nil when
// nothing is there.
func (w *writing) present(ctx context.Context, h *held) (*store.FsEntry, error) {
	e, err := h.adopt(ctx, w.l.m.key, w.l.m.backend, w.l.inner)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// judge refuses the write for what is at the place: a folder, missing
// rights, a condition that does not hold. held says whether old was read
// under the hold; the early check passes "the entry named by id is not
// here" on to the hold, where it is certain.
func (w *writing) judge(old *store.FsEntry, held bool) error {
	switch {
	case old != nil && old.IsDir:
		return ErrIsDir.With(Refused{Entry: old})
	case old == nil && !w.l.m.perm.Has(PermCreate):
		return noPerm("create")
	case old != nil && !w.l.m.perm.Has(PermUpdate):
		return noPerm("update")
	}
	err := w.opt.cond().judgeFile(old)
	if !held && errors.Is(err, errElsewhere) {
		return nil
	}
	return err
}

// same reports a write that would change nothing: the bytes, the time and
// the execute bit are what the file already has (docs/sync-api.md 9.2). A
// write that names no time means "now", which is a change.
func (w *writing) same(old *store.FsEntry) bool {
	return old != nil && bytes.Equal(old.ContentHash, w.sum) &&
		!w.opt.MTime.IsZero() && old.Mtime.Equal(w.opt.MTime.Truncate(time.Microsecond)) &&
		(w.opt.Exec == nil || *w.opt.Exec == old.Exec)
}

// allowed is what must hold besides the conditions, judged for good under
// the hold: no lock in the way, the storage's guard, room in the quota.
func (w *writing) allowed(ctx context.Context, h *held, pe store.FsEntry, old *store.FsEntry, size int64) error {
	l := w.l
	if err := w.s.locks.Check(ctx, l.m.key, l.inner, w.opt.LockTokens); err != nil {
		return lockedBy(err, old)
	}
	var oldID int64
	if old != nil {
		oldID = old.ID
	}
	if err := w.s.guard(ctx, w.u, l, oldID, OpWrite); err != nil {
		return err
	}
	return h.checkQuota(ctx, l.m, size-sizeOf(old))
}

// lockedBy is a lock's refusal carrying the entry it stands on.
func lockedBy(err error, e *store.FsEntry) error {
	if errors.Is(err, ErrLocked) && e != nil {
		return ErrLocked.With(Refused{Entry: e})
	}
	return err
}

// refusedByScan ends a write the virus scan refuses (strict mode): the
// owner's feed and the audit log are told; nothing was stored.
func (w *writing) refusedByScan(ctx context.Context, st settled, old *store.FsEntry) error {
	s, u, l := w.s, w.u, w.l
	switch st.outcome {
	case refused:
		uploadsRefused.WithLabelValues("infected").Inc()
		s.activity(ctx, u, l, "virus_found", old, map[string]any{"virus": st.signature})
		// In the audit log too, where admins see it (and the weekly
		// summary counts it): the feed above is only the owner's.
		if aerr := audit.Record(context.WithoutCancel(ctx), store.New(s.pool), audit.Actor{ID: u.ID, Name: u.Username}, audit.VirusFound,
			audit.Target{Type: "file", Name: l.user}, map[string]any{"virus": st.signature}); aerr != nil {
			s.log.ErrorContext(ctx, "virus finding not audited", "err", aerr)
		}
		return ErrInfected.With(map[string]string{"virus": st.signature})
	case noVerdict:
		// A warning per upload; the outage itself is reported once, as an
		// error, by the scanner's watch (internal/scan).
		uploadsRefused.WithLabelValues("scan_unavailable").Inc()
		s.log.WarnContext(ctx, "virus scan unavailable; upload refused", "user", u.ID, "storage", l.m.key)
		return ErrScanUnavailable
	}
	return nil
}

// writeOp is the intent of a write (intent.Write): everything needed to
// publish the staged bytes and record the file without the request.
type writeOp struct {
	// Full is the place in the primary store.
	Full string `json:"full"`
	// Staged names the bytes received; Size and Hash are theirs.
	Staged string `json:"staged"`
	Size   int64  `json:"size"`
	Hash   []byte `json:"hash"`
	// MTime is the time the writer gave (zero: the time of publishing);
	// Exec the execute bit to set (nil: keep); ETag the file's new etag.
	MTime time.Time `json:"mtime"`
	Exec  *bool     `json:"exec,omitempty"`
	ETag  string    `json:"etag"`
	// FileID is the entry replaced (0: none). Version, when not 0, is the
	// version id its present bytes are kept under; Author who wrote.
	FileID  int64 `json:"fileId,omitempty"`
	Version int64 `json:"version,omitempty"`
	Author  int64 `json:"author"`
	// Session, when not 0, is the upload session (sync_uploads.id) whose
	// finish this write is: the recording transaction marks it finished
	// with the file, so a finish asked again, or recovery, never makes the
	// file twice (docs/sync-api.md 10.5).
	Session int64 `json:"session,omitempty"`

	at  section.Place
	row store.FsEntry // the entry as recorded
}

func (o *writeOp) load(it intent.Intent) error {
	o.at = it.A
	return json.Unmarshal(it.Body, o)
}

// steps: the old bytes' second name, then the publishing. Staged bytes
// that are gone were published by an earlier run (nothing else removes
// the staged bytes of a live intent: write.go's undo deletes the intent
// with them, and the sweep spares what an intent names).
func (o *writeOp) steps(ctx context.Context, h *held) (bool, error) {
	st := h.s.store
	if _, err := st.StagedInfo(ctx, o.Staged); errors.Is(err, storage.ErrNotFound) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	if o.Version != 0 {
		vp := versionPath(o.FileID, o.Version)
		kept, err := exists(ctx, st, vp)
		if err != nil {
			return false, err
		}
		if !kept {
			if err := st.MakeDir(ctx, storage.Parent(vp)); err != nil {
				return false, err
			}
			// A file that is gone from the backend behind Hearth's back
			// has no bytes to keep: the write goes on without a version.
			if err := st.Link(ctx, o.Full, vp); err != nil && !errors.Is(err, storage.ErrNotFound) {
				return false, err
			}
		}
		h.s.crash("write:kept")
	}
	if storage.Parent(o.at.Path) == "" {
		// A storage's own folder is made on its first write.
		if err := st.MakeDir(ctx, storage.Parent(o.Full)); err != nil {
			return false, err
		}
	}
	if _, err := st.Publish(ctx, o.Staged, o.Full, o.MTime); err != nil {
		return false, err
	}
	return true, nil
}

func (o *writeOp) undo(ctx context.Context, h *held) {
	if o.Version != 0 {
		if err := h.s.store.Remove(ctx, versionPath(o.FileID, o.Version)); err != nil && !errors.Is(err, storage.ErrNotFound) {
			h.s.log.WarnContext(ctx, "files: an undone write left its version's bytes", "file", o.FileID, "version", o.Version, "err", err)
		}
	}
	if err := h.s.store.Unstage(ctx, o.Staged); err != nil {
		h.s.log.WarnContext(ctx, "files: an undone write left its staged bytes", "staged", o.Staged, "err", err)
	}
}

func (o *writeOp) record(ctx context.Context, h *held, tx rows, t *numbers, intentID int64) error {
	b, _, err := h.s.backendFor(ctx, o.at.Key)
	if err != nil {
		return err
	}
	info, err := b.Stat(ctx, o.at.Path)
	if err != nil {
		return err
	}
	// The file at the place is vouched for only if it is the one
	// published: when its size is not the staged bytes', something
	// changed it behind Hearth's back since, and its hash is unknown.
	hash := o.Hash
	if info.IsDir || (o.Size >= 0 && info.Size != o.Size) {
		hash = nil
	}
	old, err := tx.entry(ctx, o.at.Key, o.at.Path)
	if err != nil {
		return err
	}
	var parent *int64
	if o.at.Path != "" {
		pe, err := tx.adopt(ctx, o.at.Key, b, storage.Parent(o.at.Path))
		if err != nil {
			return err
		}
		parent = &pe.ID
	}
	// The lock order (feed.go): the folders above first, then the file's
	// own row, then what hangs on it, the head last (PutFile).
	if err := tx.propagate(ctx, o.at.Key, o.at.Path, info.Size-sizeOf(old)); err != nil {
		return err
	}
	if err := tx.q.LockEntry(ctx, store.LockEntryParams{StorageKey: o.at.Key, Path: o.at.Path}); err != nil {
		return err
	}
	if o.Version != 0 && old != nil && old.ID == o.FileID {
		kept, err := exists(ctx, h.s.store, versionPath(o.FileID, o.Version))
		if err != nil {
			return err
		}
		if kept {
			if err := tx.keptVersion(ctx, *old, o.Version, o.Author); err != nil {
				return err
			}
		}
	}
	if intentID != 0 {
		if _, err := intent.Delete(ctx, tx.db, intentID); err != nil {
			return err
		}
	}
	name := storage.Name(o.at.Path)
	o.row, err = tx.q.PutFile(ctx, store.PutFileParams{StorageKey: o.at.Key, Path: o.at.Path, ParentID: parent, Name: name,
		Size: info.Size, Mtime: mtimeOf(info), Etag: o.ETag, Mime: mimeOf(name, false), ContentHash: hash, Exec: o.Exec})
	if err != nil {
		return err
	}
	t.last[o.at.Key] = o.row.ChangeSeq
	if o.Session != 0 {
		return finishedSession(ctx, tx.q, o.Session, o.row, old == nil, h.s.sessions.now())
	}
	return nil
}

// keptVersion records that a file's content, as its row old describes it,
// is kept as version vid: the version's row with the content's hash, and
// what is known of the content (its virus check, finished or not, and
// its findings) moved to the version with it, since both are about the
// bytes, not the name.
func (r rows) keptVersion(ctx context.Context, old store.FsEntry, vid, author int64) error {
	var by *int64
	if author != 0 {
		by = &author
	}
	if err := r.q.AddVersion(ctx, store.AddVersionParams{FileID: old.ID, VersionID: vid, Size: old.Size, Mtime: old.Mtime, AuthorID: by,
		ContentHash: old.ContentHash}); err != nil {
		return err
	}
	if err := r.q.ScanToVersion(ctx, store.ScanToVersionParams{FileID: old.ID, VersionID: vid}); err != nil {
		return err
	}
	return r.q.FindingsToVersion(ctx, store.FindingsToVersionParams{FileID: old.ID, VersionID: vid})
}

// direct writes to storage that cannot stage (external and remote
// mounts): the bytes, received and checked already, are copied to the
// place with the backend's own Write under the hold.
func (w *writing) direct(ctx context.Context) (Done, error) {
	s, l := w.s, w.l
	var done Done
	err := s.holdChange(ctx, section.Set{Excl: []section.Place{place(l.m.key, l.inner)}}, func(h *held) error {
		pe, old, err := w.judged(ctx, h)
		if err != nil {
			return err
		}
		if err := w.allowed(ctx, h, pe, old, w.st.Size); err != nil {
			return err
		}
		if w.same(old) {
			done = Done{Node: node(l.m, *old), Row: *old, Unchanged: true}
			return w.gate.unchanged(ctx, h, *old)
		}
		// No intent here to gate: the session passes its gate on its own
		// before the far side is written (sessionfinish.go says what a
		// death between the two leaves).
		if err := w.gate.passNow(ctx, h); err != nil {
			return err
		}
		r, err := s.store.ReadStaged(ctx, w.st.Ref)
		if err != nil {
			return mapStorageErr(err)
		}
		_, werr := l.m.backend.Write(ctx, l.inner, r, w.st.Size)
		r.Close()
		if werr != nil {
			return mapStorageErr(werr)
		}
		if !w.opt.MTime.IsZero() {
			if t, ok := l.m.backend.(storage.ModTimeSetter); ok {
				_ = t.SetModTime(ctx, l.inner, w.opt.MTime)
			}
		}
		// Recorded as a staged write is, without an intent and with the
		// size as the backend reports it (-1: nothing to compare with).
		op := &writeOp{Size: -1, Hash: w.sum, Exec: w.opt.Exec, ETag: newETag(), Session: w.gate.id(), at: place(l.m.key, l.inner)}
		if err := h.recordNow(ctx, op); err != nil {
			return err
		}
		done = Done{Node: node(l.m, op.row), Row: op.row, Created: old == nil}
		return nil
	})
	if err != nil || done.Unchanged {
		return done, err
	}
	s.afterWrite(ctx, done.Row, w.c, w.settled)
	w.tell(ctx, done)
	return done, nil
}

// spoolTarget is the place the primary store is told bytes are staged for
// when they are bound for storage that cannot stage: among the uploads,
// so that a store encrypted at rest seals them as it seals uploads.
const spoolTarget = "uploads/spool"

// hashText is a content hash as the sync API writes it.
func hashText(sum []byte) string { return "sha256:" + shaText(sum) }
