package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files/intent"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// How every change of the tree is made (docs/sync-server.md; the
// contract's 8.2 and 18.1). An operation runs inside a hold of its places
// (internal/files/section), judges its conditions on the rows it reads
// there, writes an intent before it touches the primary store
// (internal/files/intent), and deletes the intent in the transaction that
// records what it did.
//
// Invariants this file keeps (S-numbers are docs/sync-server.md's):
//
//   - Every write to fs_entries at a place, and every change of the bytes
//     at it, happens inside hold, with the place in the set (S2).
//   - Inside a hold, every statement on fs_entries, the feed and the
//     intents goes through the hold's connection (held.q, held.db).
//     Nothing called from inside a hold may start a hold: it would wait
//     for a lock its own caller has. Reads of other tables made from
//     inside (a storage's guard, the scan's settings) may use the pool:
//     holds are at most half of it (section.New), and each uses one
//     connection of its own, so the pool always has one left for them.
//   - A hold whose set an intent touches does nothing until that intent's
//     operation is finished (S5). It is finished under a hold of its own
//     places, exclusively, by the one function that also runs it the
//     first time (perform), and only if the intent is still there once
//     that hold is had: so it is finished exactly once however many
//     holders found it.
//   - Finishing only goes forward (S5): an intent, once committed, is
//     either undone at once by the operation that wrote it, before
//     anything became visible, or carried out.

// errStuck answers a request whose places an earlier, unfinished
// operation holds that could not be finished now (holdAs). It is
// ErrUnavailable's status and code, so clients try again, with words that
// say where an administrator settles it if it stays.
var errStuck = &fault.Error{Status: 503, Code: "unavailable",
	Message:    "An earlier operation here is not finished yet; it is tried again every minute (an administrator can settle it with " + SettleCommand + ")",
	RetryAfter: 5 * time.Second}

// ErrUnavailable answers an operation that could not be brought to its
// end right now: the storage or the database failed after the point where
// the change began to show. The operation stays recorded as an intent and
// is finished later; the caller is told to try again, and what it then
// finds tells it whether the change was made (docs/sync-api.md 8.5, 14.1).
var ErrUnavailable = &fault.Error{Status: 503, Code: "unavailable", Message: "The storage is not available right now",
	// Every 503 of the sync API carries Retry-After (docs/sync-api.md 1.9).
	RetryAfter: 5 * time.Second}

// dbx is the database handle the row helpers work on: the pool, a hold's
// connection, or a transaction of either.
type dbx interface {
	store.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// rows are the operations on fs_entries and the feed, on one database
// handle. Outside a hold the handle is the pool and rows only reads;
// inside one it is the hold's connection.
type rows struct {
	s  *Service
	db dbx
	q  *store.Queries
}

// read are the rows as the pool sees them, for reading.
func (s *Service) read() rows { return rows{s: s, db: s.pool, q: store.New(s.pool)} }

// held is an operation inside its hold.
type held struct {
	rows
	conn *pgxpool.Conn
	set  section.Set
}

// place is a path in a storage, as the hold knows it.
func place(key, inner string) section.Place { return section.Place{Key: key, Path: inner} }

// maxFinishRounds bounds how often a hold lets go to finish intents it
// found before it gives up: more than one round means intents keep
// appearing on its places, which only a failing storage does.
const maxFinishRounds = 3

// hold runs fn holding set, after finishing every intent that touches it:
// for what reads or puts right (a listing's adoption, a read of the
// bytes, the scanner's and the background jobs' own changes). A change a
// person or a client asks for holds with holdChange.
func (s *Service) hold(ctx context.Context, set section.Set, fn func(h *held) error) error {
	return s.holdAs(ctx, set, false, fn)
}

// holdChange is hold for a change a door asks for: when the request
// carries a device's epochs (epochs.go), the hold also has the fence, and
// judges them before fn. Every
// operation that changes a file or folder on someone's behalf holds so.
func (s *Service) holdChange(ctx context.Context, set section.Set, fn func(h *held) error) error {
	return s.holdAs(ctx, set, true, fn)
}

// holdAs is hold, and holdChange when change is set.
func (s *Service) holdAs(ctx context.Context, set section.Set, change bool, fn func(h *held) error) error {
	_, judge := epochsOf(ctx)
	judge = judge && change
	set.Fence = judge
	set = farSet(set)
	for round := 0; ; round++ {
		var pending []intent.Intent
		err := s.sections.Do(ctx, set, func(sh *section.Hold) error {
			var err error
			if pending, err = intent.Touching(ctx, sh.Conn(), set); err != nil || len(pending) > 0 {
				return err
			}
			conn := sh.Conn()
			h := &held{rows: rows{s: s, db: conn, q: store.New(conn)}, conn: conn, set: set}
			if judge {
				// First: under another epoch every other condition was
				// judged by the client on a past that is not this one.
				if err := h.judgeEpochs(ctx); err != nil {
					return err
				}
			}
			return fn(h)
		})
		if err != nil || len(pending) == 0 {
			return err
		}
		if round >= maxFinishRounds {
			return ErrUnavailable
		}
		// Their owners are dead (a live one would hold its places, and this
		// hold could not have had them). They are finished under holds of
		// their own, then this hold is taken again.
		for _, it := range pending {
			if err := s.finish(ctx, it, true); err != nil {
				s.log.ErrorContext(ctx, "files: an unfinished operation could not be finished", "intent", it.ID, "kind", it.Kind, "err", err,
					"settle", SettleCommand)
				// Kept for a person: its own answer says so. Anything else
				// (the storage failing, or a step it refuses) is retried by
				// recovery every minute, and the answer names the command
				// that settles it if it never goes.
				if errors.Is(err, errUnjudged) {
					return errUnjudged
				}
				return errStuck
			}
		}
	}
}

// farSet marks a set whose places include storage on another server
// (an external mount's "ext:", another server's share's "remote:") as
// Remote, so its hold counts under the ceiling of such holds and never
// takes the room of the holds of this server's own storage.
func farSet(set section.Set) section.Set {
	for _, ps := range [][]section.Place{set.Excl, set.Shared} {
		for _, p := range ps {
			if isFarKey(p.Key) {
				set.Remote = true
				return set
			}
		}
	}
	return set
}

// isFarKey says whether a storage key is storage on another server.
func isFarKey(key string) bool {
	return strings.HasPrefix(key, "ext:") || strings.HasPrefix(key, "remote:")
}

// finish carries out an intent's operation under an exclusive hold of its
// places, unless it was finished meanwhile. wait false leaves an intent
// whose places are held (a live operation) alone: section.ErrBusy.
func (s *Service) finish(ctx context.Context, it intent.Intent, wait bool) error {
	run := s.sections.Do
	if !wait {
		run = s.sections.Try
	}
	set := farSet(section.Set{Excl: it.Places()})
	return run(ctx, set, func(sh *section.Hold) error {
		conn := sh.Conn()
		cur, ok, err := intent.Get(ctx, conn, it.ID)
		if err != nil || !ok {
			return err
		}
		var op operation
		switch cur.Kind {
		case intent.Write:
			op = &writeOp{}
		case intent.Meta:
			op = &metaOp{}
		case intent.Move:
			op = &moveOp{}
		case intent.Trash:
			op = &trashOp{}
		case intent.Untrash:
			op = &untrashOp{}
		default:
			return fmt.Errorf("files: intent %d of unknown kind %q", cur.ID, cur.Kind)
		}
		h := &held{rows: rows{s: s, db: conn, q: store.New(conn)}, conn: conn, set: set}
		return h.perform(ctx, cur, op, false)
	})
}

// Recover finishes every operation a dead process left unfinished. It runs
// when the server starts and from a timed job (another instance may have
// died); intents of operations that are running right now are left to
// them. It gives how many it finished.
func (s *Service) Recover(ctx context.Context) (int, error) {
	all, err := intent.All(ctx, s.pool)
	if err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, it := range all {
		switch err := s.finish(ctx, it, false); {
		case err == nil:
			n++
		case errors.Is(err, section.ErrBusy):
			// Live.
		default:
			s.log.ErrorContext(ctx, "files: an unfinished operation could not be finished", "intent", it.ID, "kind", it.Kind, "err", err,
				"settle", SettleCommand)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return n, firstErr
}

// begin commits op as an intent of kind on places a (and b) and carries
// it out: the one way an operation changes the primary store. Everything
// the operation judged (conditions, rights, locks, quota) was judged
// before, under this hold.
func (h *held) begin(ctx context.Context, kind intent.Kind, a section.Place, b *section.Place, op operation) error {
	return h.beginGated(ctx, kind, a, b, op, nil)
}

// beginGated is begin with a gate: a statement run in the same transaction
// that commits the intent, which may refuse the operation (then nothing
// was committed). An upload session's finish passes one, so that its
// session is "committing" exactly when the write's intent exists
// (sessionfinish.go): an abort can then tell for certain whether the file
// can still be made.
func (h *held) beginGated(ctx context.Context, kind intent.Kind, a section.Place, b *section.Place, op operation, g gate) error {
	h.s.crash(string(kind) + ":judged")
	var it intent.Intent
	var err error
	if g == nil {
		// One statement, committed on its own: no transaction around it
		// (two more round trips on every write, which Notes' statement
		// budget counts).
		it, err = intent.Add(ctx, h.db, kind, a, b, op)
	} else {
		err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			if err := g.pass(ctx, tx); err != nil {
				return err
			}
			var err error
			it, err = intent.Add(ctx, tx, kind, a, b, op)
			return err
		})
	}
	if err != nil {
		return err
	}
	if g != nil {
		g.committed()
	}
	return h.perform(ctx, it, op, true)
}

// gate is what beginGated asks before an intent: pass runs in the
// intent's transaction; committed is told once that transaction has
// committed.
type gate interface {
	pass(ctx context.Context, tx pgx.Tx) error
	committed()
}

// stagedAge is how old staged bytes must be before the sweep takes them:
// far longer than any upload stays staged before its hold (a body is
// staged, then published within the same request).
const stagedAge = 48 * time.Hour

// SweepStaged removes staged bytes that no operation will publish: older
// than stagedAge and named by no intent (those are an unfinished
// operation's, which recovery publishes). It gives how many it removed.
func (s *Service) SweepStaged(ctx context.Context) (int, error) {
	all, err := intent.All(ctx, s.pool)
	if err != nil {
		return 0, err
	}
	// The chunks of upload sessions stay staged for the session's life
	// (sessions.go): every name a chunk's row holds is claimed too. Read
	// after the intents and before the store's listing, so a chunk staged
	// meanwhile is younger than stagedAge and is spared anyway.
	chunks, err := store.New(s.pool).AllSyncUploadStaged(ctx)
	if err != nil {
		return 0, err
	}
	claimed := make(map[string]bool, len(chunks))
	for _, ref := range chunks {
		claimed[ref] = true
	}
	for _, it := range all {
		if it.Kind == intent.Write {
			var op writeOp
			if err := json.Unmarshal(it.Body, &op); err != nil {
				return 0, fmt.Errorf("files: intent %d: %w", it.ID, err)
			}
			claimed[op.Staged] = true
		}
	}
	return s.store.SweepStaged(ctx, stagedAge, func(ref string) bool { return claimed[ref] })
}

// perform carries out an intent: the operation's steps on the primary
// store, each of which first looks whether it already happened, then the
// recording transaction. live is true the first time (the request that
// wrote the intent runs it) and false when a dead process's intent is
// finished; the steps are the same.
//
// What it returns: nil when the operation is recorded; a refusal when
// live and a step failed before anything became visible (then everything
// is as it was and the intent is gone); ErrUnavailable when it could not
// be brought to its end (the intent stays).
func (h *held) perform(ctx context.Context, it intent.Intent, op operation, live bool) error {
	// Once the intent is committed the operation no longer follows its
	// request: a client that goes away must not leave a file between two
	// steps for recovery to find.
	ctx = context.WithoutCancel(ctx)
	if err := op.load(it); err != nil {
		return fmt.Errorf("files: intent %d: %w", it.ID, err)
	}
	h.s.crash(string(it.Kind) + ":intent")
	shown, err := op.steps(ctx, h)
	if err != nil && !shown && !errors.Is(err, storage.ErrPartial) {
		// Nothing shows yet. The request that began it undoes what it did
		// and refuses; recovery leaves the intent for a later try (it never
		// undoes: the request may have been answered by another path).
		if !live {
			return err
		}
		// The intent goes first, what the steps made after. The other order
		// would let a death between the two leave an intent whose staged
		// bytes are gone, which recovery reads as "published" and records
		// with a hash that is not the bytes'. In this order a death leaves
		// at most a second name or staged bytes that no intent names:
		// garbage the sweep takes, never a false record. If the intent
		// cannot be deleted nothing is undone: recovery carries the
		// operation out, and the caller is told it may have happened.
		if _, derr := intent.Delete(ctx, h.db, it.ID); derr != nil {
			h.s.log.ErrorContext(ctx, "files: an undone operation's intent was not deleted", "intent", it.ID, "err", derr)
			return ErrUnavailable
		}
		h.s.crash(string(it.Kind) + ":withdrawn")
		op.undo(ctx, h)
		return mapStorageErr(err)
	}
	if err != nil {
		h.s.log.ErrorContext(ctx, "files: an operation stopped after it began to show; it will be finished", "intent", it.ID, "kind", it.Kind, "err", err)
		return ErrUnavailable
	}
	h.s.crash(string(it.Kind) + ":shown")
	if err := h.recordTx(ctx, op, it.ID); err != nil {
		h.s.log.ErrorContext(ctx, "files: an operation was carried out but not recorded; it will be recorded", "intent", it.ID, "kind", it.Kind, "err", err)
		return ErrUnavailable
	}
	h.s.crash(string(it.Kind) + ":recorded")
	return nil
}

// recordTx runs an operation's recording transaction on the hold's
// connection, again when Postgres picked it as a deadlock's victim, and
// tells the feed's hook the numbers it took once it has committed.
//
// A commit whose answer is lost (the connection failed after the server
// committed) is told apart from one that failed by the intent, which the
// transaction deletes: gone means recorded. Without that the operation
// would be reported as failed while it is done.
func (h *held) recordTx(ctx context.Context, op operation, intentID int64) error {
	var t *numbers
	err := h.s.retryDeadlock(ctx, "an operation's record", func() error {
		if err := h.s.failRows("rows"); err != nil {
			return err
		}
		t = &numbers{last: map[string]int64{}}
		err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			if err := op.record(ctx, h, rows{s: h.s, db: tx, q: store.New(tx)}, t, intentID); err != nil {
				return err
			}
			return h.s.failRows("commit")
		})
		if err == nil {
			// The tests' stand-in for a commit that landed and whose answer
			// was lost.
			err = h.s.failRows("answer")
		}
		return err
	})
	if err != nil && intentID != 0 {
		if _, still, gerr := intent.Get(ctx, h.db, intentID); gerr == nil && !still {
			err = nil
		}
	}
	if err != nil {
		return err
	}
	for key, seq := range t.last {
		h.s.numbered(key, seq)
	}
	return nil
}

// recordNow records an operation that has no intent: one on storage that
// cannot stage or rename atomically (external mounts), whose backend step
// the caller has just made under this hold.
func (h *held) recordNow(ctx context.Context, op operation) error {
	return h.recordTx(context.WithoutCancel(ctx), op, 0)
}

// operation is one kind of intent: how it is carried out and recorded.
type operation interface {
	// load reads the intent's places and body into the operation (its
	// exported fields are the body, as JSON).
	load(it intent.Intent) error
	// steps are the operation's steps on the primary store, in order, each
	// skipped when it already happened. shown says whether the step that
	// changes what a name shows has happened; an error with shown false
	// (and not storage.ErrPartial) means nothing shows yet.
	steps(ctx context.Context, h *held) (shown bool, err error)
	// undo takes back the steps before the visible one (the second name
	// given to bytes about to be displaced, the staged bytes).
	undo(ctx context.Context, h *held)
	// record is the recording transaction's body, on tx: the rows, the
	// folders above, the intent's deletion (intentID 0: there is none) and
	// the numbers, taken last. It may run more than once (a transaction picked as a deadlock's victim
	// is run again), so it keeps nothing between runs but what steps left.
	record(ctx context.Context, h *held, tx rows, t *numbers, intentID int64) error
}

// crash is the tests' hook between two steps (crash_test.go kills the
// process there). Nil in production. The points, in an operation's order:
// "<kind>:judged" (the conditions held; no intent yet), "<kind>:intent"
// (the intent is committed; no step made), "write:kept" and "move:kept"
// (what is about to be displaced has its second name), "<kind>:shown"
// (the visible step is made; nothing recorded), "<kind>:recorded" (the
// recording transaction committed; the hold not yet ended); and, on the
// way of an undo, "<kind>:withdrawn" (the intent deleted, what the steps
// made not yet removed).
func (s *Service) crash(point string) {
	if s.crashAt != nil {
		s.crashAt(point)
	}
}

// failRows is the tests' way to make a recording transaction fail (nil
// outside tests): "rows" before it begins, "commit" when all but the
// commit is done, "answer" after the commit (its answer lost).
func (s *Service) failRows(point string) error {
	if s.failAt != nil {
		return s.failAt(point)
	}
	return nil
}

// primaryOps is what the operations need of the primary store beyond
// Backend: staging, second names, rename-over and resumable moves
// (storage/staging.go). files.New checks the store has them.
type primaryOps interface {
	storage.Backend
	storage.Stager
	storage.Linker
	storage.Replacer
	storage.Mover
}

// mark is what a place of the primary store held when an operation
// judged it: enough to tell later, when the operation is finished after a
// crash, whether the bytes there are still those, or something put there
// since behind Hearth's back.
type mark struct {
	Dir   bool      `json:"dir"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	ETag  string    `json:"etag,omitempty"`
}

func markOf(info storage.Info) *mark {
	return &mark{Dir: info.IsDir, Size: info.Size, MTime: info.ModTime.UTC().Truncate(time.Microsecond), ETag: info.ETag}
}

// is reports whether info is still what m marks. A folder is a folder (a
// folder's own time changes with what is put in it, and an S3 folder has
// none); a file must have the same size, time and, where the store gives
// one, tag.
func (m *mark) is(info storage.Info) bool {
	if m == nil || m.Dir != info.IsDir {
		return m == nil
	}
	if m.Dir {
		return true
	}
	return m.Size == info.Size && m.MTime.Equal(info.ModTime.UTC().Truncate(time.Microsecond)) &&
		(m.ETag == "" || info.ETag == "" || m.ETag == info.ETag)
}

// copied reports whether info may be a copy of the file m marks, made by
// a step cut short (an S3 copy before the source's removal): a file of
// the same size, and of the same tag where both tags are of whole objects
// (a tag with a "-" is of an object put or copied in parts, which a copy
// does not keep).
func (m *mark) copied(info storage.Info) bool {
	if m == nil || m.Dir || info.IsDir || m.Size != info.Size {
		return false
	}
	whole := m.ETag != "" && info.ETag != "" && !strings.Contains(m.ETag, "-") && !strings.Contains(info.ETag, "-")
	return !whole || strings.Trim(m.ETag, `"`) == strings.Trim(info.ETag, `"`)
}

// errUnjudged: an operation found a place it was carrying out changed
// behind Hearth's back in a way it cannot settle without losing one of
// the two (its source replaced, or its target already holding other
// bytes). It neither goes on nor undoes: its intent stays, its places
// answer 503, and the log says why, every minute, until a person settles
// it with SettleCommand (stuck.go).
var errUnjudged = fault.New(503, "unavailable", "Changed outside Hearth in the middle of an operation; kept as it is until an administrator settles it ("+SettleCommand+")")

// look is what the primary store holds at full, nil when nothing: asked
// under the hold before an intent is written. Nothing there means the
// entry went behind Hearth's back, which the operation records as such
// (an operation's steps take "the source is not there" for "an earlier
// run already did this", which on a first run would record a move, a
// trash item or a restore of bytes that are nowhere: R37, R41); what is
// there is marked in the intent, so that a later run can tell it from
// something put in its place (stepSource).
func (h *held) look(ctx context.Context, full string) (*mark, error) {
	info, err := h.s.store.Stat(ctx, full)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return markOf(info), nil
}

// stepSource says whether a renaming step from source to target is still
// to be made: false when the source is gone (an earlier run made it). It
// refuses (errUnjudged) when the source is not what was marked when the
// operation was judged (something put at the old place since), and when
// the target already holds a file the source is not a copy of (something
// put at the new place; an S3 move cut short leaves a copy of the source
// there, which may be completed). occupied says the target is expected to
// hold something (a one-step replace's occupant).
func stepSource(ctx context.Context, st storage.Backend, source, target string, was *mark, occupied bool) (bool, error) {
	src, err := st.Stat(ctx, source)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !was.is(src) {
		return false, errUnjudged
	}
	if occupied {
		return true, nil
	}
	dst, err := st.Stat(ctx, target)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return true, nil
	case err != nil:
		return false, err
	case dst.IsDir != src.IsDir:
		return false, errUnjudged
	case !src.IsDir && dst.Size != src.Size:
		// (Tags are not compared: S3 gives a copy made in parts a tag of
		// its own.)
		return false, errUnjudged
	}
	return true, nil
}

// exists reports whether p is there in the primary store.
func exists(ctx context.Context, b storage.Backend, p string) (bool, error) {
	_, err := b.Stat(ctx, p)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}
