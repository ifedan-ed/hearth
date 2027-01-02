// Package section is the critical section every change of a file or
// folder runs in (docs/sync-api.md 8.2, docs/sync-server.md section 3): it
// holds places, nothing more. It knows nothing of files, rows or
// backends; internal/files decides what to do while holding.
//
// A place is a path in a storage. A hold has places held exclusively and
// places held shared; holding a place either way also holds every folder
// above it shared.
//
// Invariants:
//
//   - H1. While a hold has a place exclusively, no other hold, in this
//     process or any other process on the same database, has that place
//     (exclusively or shared) or any place below it.
//   - H2. While a hold has a place shared, no other hold has it, or any
//     folder above it, exclusively.
//   - H3. A hold ends when its function returns, when its process dies or
//     when its connection breaks, and never otherwise: there is no
//     timeout that could end it under a running operation.
//   - H4. An operation uses exactly one database connection while it
//     holds: the one the hold gives it. So operations that hold can never
//     wait for a connection that another holder needs to finish.
//   - H5. Holds do not deadlock each other: the in-process queues are
//     taken in ascending order before the database is asked, and the
//     database's locks in ascending key order in one statement. (Should
//     Postgres still name a hold as a deadlock's victim, it has nothing
//     yet and asks again.)
//   - H6. While a hold has the fence (Set.Fence), no transaction holds
//     it exclusively (LockFence); while one does, no hold has it.
//
// How: one Postgres advisory lock per place, session level (it must
// outlive the transactions the operation commits while holding), in the
// two-key form with a class of its own, so it shares no key space with
// Hearth's other advisory locks. The second key is a 32-bit hash of the
// place: two places with one hash wait on each other more than they
// must, which costs time and never correctness.
//
// The fence. A hold may also have the fence, an advisory lock of a class
// of its own, held shared from before its places until it ends.
// Whoever takes the fence exclusively (LockFence, in a transaction)
// waits until every hold that has it has ended. internal/changes takes
// it to make new restore epochs (docs/sync-api.md 6.8), and a sync
// client's write has it while it judges the device's epochs and records
// its change (8.1, internal/files epochs.go): so no new epoch is made
// between that judgment and the change. A hold asks for the fence
// without waiting, first, before any place; while new epochs hold it or
// wait for it the hold lets go of everything (queues, its place under
// the ceiling, its connection) and asks again after a pause. Holds
// waiting so take no room from the others, and those that do not ask
// for it (reads, the other doors) never wait for it.
package section

import (
	"context"
	"errors"
	"hash/fnv"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// lockClass is the first key of every lock of this package's places
// ("HFSE"); fenceClass is the fence's ("HFEN"), whose second key is
// always fenceKey.
const (
	lockClass  int32 = 0x48465345
	fenceClass int32 = 0x4846454e
	fenceKey   int32 = 0
)

// ErrBusy is what Try answers when another hold has one of the places.
var ErrBusy = errors.New("section: a place is held")

// Place is a path in a storage; Path "" is the storage's root.
type Place struct {
	Key  string
	Path string
}

// Above reports whether p is a folder above q (in the same storage).
func (p Place) Above(q Place) bool {
	return p.Key == q.Key && p.Path != q.Path && (p.Path == "" || strings.HasPrefix(q.Path, p.Path+"/"))
}

// id is the place's lock key.
func (p Place) id() int32 {
	h := fnv.New32a()
	h.Write([]byte(p.Key))
	h.Write([]byte{0})
	h.Write([]byte(p.Path))
	return int32(h.Sum32())
}

// above are the folders above p, the storage's root left out: the root
// is never moved, renamed or deleted through a hold, so sharing it would
// only make every operation of a storage take one more lock.
func (p Place) above() []Place {
	var out []Place
	for path := p.Path; ; {
		i := strings.LastIndexByte(path, '/')
		if i < 0 {
			return out
		}
		path = path[:i]
		out = append(out, Place{Key: p.Key, Path: path})
	}
}

// Set names what to hold.
type Set struct {
	Excl   []Place
	Shared []Place
	// Fence: hold the fence shared too (H6), for as long as the places.
	Fence bool
	// Remote: the places are in storage on another server (external
	// storage, another server's share), so the hold may last as long as
	// that server takes to answer. Such holds count under a ceiling of
	// their own (New's maxRemote), never under the one of the holds that
	// only wait for this server: however many of them wait on slow or
	// stuck servers, a hold of this server's own storage always finds
	// room. That is also what lets a mount of this same server work: its
	// outer hold waits for the inner write, which is a hold of local
	// storage (the inner request never reaches another server's storage:
	// internal/files FromMount).
	Remote bool
}

// Overlaps reports whether a hold of s excludes a hold that has other
// exclusively: other is one of s's places, above one of them, or below
// one that s holds exclusively. It is the rule of H1 and H2 on places,
// for finding the intents a hold must finish first.
func (s Set) Overlaps(other Place) bool {
	for _, p := range s.Excl {
		if p == other || p.Above(other) || other.Above(p) {
			return true
		}
	}
	for _, p := range s.Shared {
		if p == other || other.Above(p) {
			return true
		}
	}
	return false
}

// Sections makes holds on one database.
type Sections struct {
	pool *pgxpool.Pool
	log  *slog.Logger
	// queues line up this process's holders of one exclusive place in
	// memory, so that many writers of one file use one connection, not
	// one each while they wait: one queue per place held or waited for,
	// keyed by the place's lock key, made on first use and dropped when
	// nobody is in it. Holds of different places never wait for each
	// other here. (A fixed set of 64 stripes did, one pair in 64: a write
	// to external storage holds its place while it talks to the other
	// server, so a local write sharing its stripe waited for that server,
	// and a mount of this same Hearth waited for itself for good.)
	mu     sync.Mutex
	queues map[int32]*queue
	// room bounds the holds in progress, so holders never take every
	// connection of the pool from the requests that hold nothing;
	// remoteRoom bounds the holds over another server's storage
	// (Set.Remote) apart from them.
	room       chan struct{}
	remoteRoom chan struct{}
	// unlocked: holds exclude nobody (Unlocked).
	unlocked bool
}

// Unlocked makes "holds" that hold nothing: the function runs on a
// connection of its own and that is all. It exists for one purpose: the
// tests that prove a race or a crash test can fail run the same scenario
// once without the protection and must see the fault it prevents. The
// server never makes one.
func Unlocked(pool *pgxpool.Pool, maxHolds int, log *slog.Logger) *Sections {
	s := New(pool, maxHolds, 1, log)
	s.unlocked = true
	return s
}

// New makes holds on pool: at most maxHolds at once over this server's
// own storage and, besides them, at most maxRemote over storage on
// another server (Set.Remote); each at least one.
func New(pool *pgxpool.Pool, maxHolds, maxRemote int, log *slog.Logger) *Sections {
	maxHolds, maxRemote = max(maxHolds, 1), max(maxRemote, 1)
	return &Sections{pool: pool, log: log, room: make(chan struct{}, maxHolds), remoteRoom: make(chan struct{}, maxRemote),
		queues: map[int32]*queue{}}
}

// Hold is what an operation has while it holds its places.
type Hold struct {
	conn *pgxpool.Conn
	set  Set
}

// Conn is the hold's connection: every statement of the operation goes
// through it (H4). It must not be kept after the hold's function returns.
func (h *Hold) Conn() *pgxpool.Conn { return h.conn }

// Set is what the hold has.
func (h *Hold) Set() Set { return h.set }

// Do runs fn holding set, waiting for other holders as long as ctx
// allows. fn must not call Do or Try itself.
func (s *Sections) Do(ctx context.Context, set Set, fn func(h *Hold) error) error {
	return s.hold(ctx, set, true, fn)
}

// Try is Do that does not wait for another holder: it answers ErrBusy at
// once when a place is held. Recovery uses it: an intent whose places are
// held belongs to a live operation.
func (s *Sections) Try(ctx context.Context, set Set, fn func(h *Hold) error) error {
	return s.hold(ctx, set, false, fn)
}

// queue is one place's line: a one-slot channel rather than a mutex, so
// a waiter whose request ends stops waiting; users counts the holds in it
// or waiting for it, so the last to leave drops it.
type queue struct {
	slot  chan struct{}
	users int
}

// join is the queue of the place with lock key id, counting one more
// user.
func (s *Sections) join(id int32) *queue {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.queues[id]
	if q == nil {
		q = &queue{slot: make(chan struct{}, 1)}
		s.queues[id] = q
	}
	q.users++
	return q
}

// leave counts one user less, dropping the queue when it was the last.
func (s *Sections) leave(id int32, q *queue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.users--; q.users == 0 {
		delete(s.queues, id)
	}
}

// wanted is one lock to take.
type wanted struct {
	id   int32
	excl bool
}

// locks turns a set into the locks to take, ascending by key: each place
// in its own mode, every folder above shared; exclusive wins where one
// key is wanted both ways.
func locks(set Set) []wanted {
	mode := map[int32]bool{}
	share := func(p Place) {
		if id := p.id(); !mode[id] {
			mode[id] = false
		}
	}
	for _, p := range set.Excl {
		mode[p.id()] = true
	}
	for _, p := range set.Excl {
		for _, a := range p.above() {
			share(a)
		}
	}
	for _, p := range set.Shared {
		share(p)
		for _, a := range p.above() {
			share(a)
		}
	}
	out := make([]wanted, 0, len(mode))
	for id, excl := range mode {
		out = append(out, wanted{id, excl})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// How long a hold waits for its places with its room and connection in
// hand, at first and each time it asks again. Another hold may have a
// place for as long as a slow server on the other side of a copy takes: a
// few requests for places there would otherwise take all the room there
// is, and everybody else's changes would wait with them.
const (
	placeWaitFirst = 2 * time.Second
	placeWaitAgain = 50 * time.Millisecond
)

// hold is holdOnce, again after a pause for as long as the fence is
// taken, or a place after its wait ran out. A hold that wants the fence asks for it without waiting and,
// when new epochs hold it or wait for it, lets go of its queues, its
// place under the ceiling and its connection before it pauses: so holds
// waiting for new epochs never take the room that readers and the other
// doors need (they wait for nothing of the fence's).
func (s *Sections) hold(ctx context.Context, set Set, wait bool, fn func(h *Hold) error) error {
	pause := fenceWaitFirst
	deadlocks := 0
	patience := placeWaitFirst
	for {
		err := s.holdOnce(ctx, set, wait, patience, fn)
		var dl *fenceDeadlock
		if errors.As(err, &dl) {
			// A deadlock's victim gave the fence back with its places: it
			// starts again from the fence, as often as an unfenced hold
			// asks again (H5), then answers the deadlock.
			if deadlocks++; deadlocks > deadlockRetries {
				return dl.err
			}
			continue
		}
		if errors.Is(err, errPlaceBusy) {
			patience = placeWaitAgain
		} else if !errors.Is(err, errFenceBusy) {
			return err
		}
		if !wait {
			return ErrBusy
		}
		t := time.NewTimer(pause)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
		pause = min(2*pause, fenceWaitMax)
	}
}

// holdOnce takes set's queues, a place under the ceiling, a connection,
// the fence when asked for, then the places (waiting for them no longer
// than patience), and runs fn.
func (s *Sections) holdOnce(ctx context.Context, set Set, wait bool, patience time.Duration, fn func(h *Hold) error) error {
	want := locks(set)
	if s.unlocked {
		want = nil
	}

	// This process's queues first, ascending (H5): want is sorted by key,
	// and each exclusive key is in it once.
	type joined struct {
		id int32
		q  *queue
	}
	var lines []joined
	taken := 0
	defer func() {
		for i, l := range lines {
			if i < taken {
				<-l.q.slot
			}
			s.leave(l.id, l.q)
		}
	}()
	for _, w := range want {
		if !w.excl {
			continue
		}
		l := joined{w.id, s.join(w.id)}
		lines = append(lines, l)
		if wait {
			select {
			case l.q.slot <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
		} else {
			select {
			case l.q.slot <- struct{}{}:
			default:
				return ErrBusy
			}
		}
		taken++
	}

	room := s.room
	if set.Remote {
		room = s.remoteRoom
	}
	select {
	case room <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-room }()

	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer s.release(ctx, conn)

	if set.Fence && !s.unlocked {
		// First, before any place: a hold that cannot have it has
		// nothing that anyone waits for.
		got, err := tryFence(ctx, conn)
		if err != nil {
			return err
		}
		if !got {
			return errFenceBusy
		}
	}
	ids := make([]int32, len(want))
	excl := make([]bool, len(want))
	for i, w := range want {
		ids[i], excl[i] = w.id, w.excl
	}
	for attempt := 0; ; attempt++ {
		got, err := take(ctx, conn, ids, excl, wait, patience)
		if err == nil && got {
			break
		}
		// Whatever part was taken is given back before anything else. When
		// that fails the connection is beyond use (a wait given up closes
		// it): the first error is the answer, and release closes it.
		if uerr := unlockAll(ctx, conn); uerr != nil {
			if err == nil {
				err = uerr
			}
			return err
		}
		switch {
		case err == nil:
			return ErrBusy
		case isLockTimeout(err):
			return errPlaceBusy
		case isDeadlock(err) && attempt < deadlockRetries:
			if set.Fence && !s.unlocked {
				// unlockAll gave the fence back too: start again from it.
				return &fenceDeadlock{err}
			}
			continue
		default:
			return err
		}
	}
	return fn(&Hold{conn: conn, set: set})
}

// take asks for every lock in one statement. Postgres evaluates the
// volatile functions of a select list after the ORDER BY sort (since
// 9.6, so that they run in the order asked for), so the locks are taken
// ascending by key. The wait's bound is set below the sort, so before the
// first lock, for this statement alone.
func take(ctx context.Context, conn *pgxpool.Conn, ids []int32, excl []bool, wait bool, patience time.Duration) (bool, error) {
	if wait {
		_, err := conn.Exec(ctx, `SELECT CASE WHEN x THEN pg_advisory_lock($1::int, k) ELSE pg_advisory_lock_shared($1::int, k) END
			FROM (SELECT set_config('lock_timeout', $4::text, true) AS bound OFFSET 0) AS b, unnest($2::int[], $3::bool[]) AS t(k, x)
			WHERE b.bound <> '' ORDER BY k`, lockClass, ids, excl, strconv.FormatInt(patience.Milliseconds(), 10))
		return err == nil, err
	}
	var all bool
	err := conn.QueryRow(ctx, `SELECT coalesce(bool_and(got), true) FROM (
			SELECT CASE WHEN x THEN pg_try_advisory_lock($1::int, k) ELSE pg_try_advisory_lock_shared($1::int, k) END AS got
			FROM unnest($2::int[], $3::bool[]) AS t(k, x) ORDER BY k) AS taken`, lockClass, ids, excl).Scan(&all)
	return all, err
}

// tryFence asks for the fence shared without waiting: false while new
// epochs hold it or wait for it (Postgres refuses a shared request behind
// a waiting exclusive one).
func tryFence(ctx context.Context, conn *pgxpool.Conn) (bool, error) {
	var got bool
	err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock_shared($1::int, $2::int)`, fenceClass, fenceKey).Scan(&got)
	return got, err
}

// errFenceBusy: the fence was not had; the hold let go of everything and
// asks again (hold).
var errFenceBusy = errors.New("section: the fence is taken")

// errPlaceBusy: a place was not had in time; the hold let go of
// everything and asks again (hold).
var errPlaceBusy = errors.New("section: a place is taken for long")

// fenceDeadlock: a fenced hold was a deadlock's victim; err is
// Postgres's. hold starts it again from the fence, a bounded number of
// times.
type fenceDeadlock struct{ err error }

func (d *fenceDeadlock) Error() string { return d.err.Error() }

// deadlockRetries is how often a hold picked as a deadlock's victim asks
// again before it answers the deadlock.
const deadlockRetries = 4

// Backing off while the fence is taken: from the first wait, doubled up
// to the last.
const (
	fenceWaitFirst = 10 * time.Millisecond
	fenceWaitMax   = 250 * time.Millisecond
)

// LockFence takes the fence exclusively until tx ends (H6): it waits for
// every hold that has the fence, and holds asking for it pause until tx
// ends. Nothing that holds the fence may call it.
func LockFence(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int, $2::int)`, fenceClass, fenceKey)
	return err
}

// unlockAll gives back every advisory lock of the connection's session.
func unlockAll(ctx context.Context, conn *pgxpool.Conn) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, err := conn.Exec(ctx, `SELECT pg_advisory_unlock_all()`)
	return err
}

// release ends the hold: the locks given back and the connection
// returned, or, when the locks could not be given back, the connection
// closed, which makes Postgres release them (H3). A connection is never
// returned to the pool still holding a place.
func (s *Sections) release(ctx context.Context, conn *pgxpool.Conn) {
	if err := unlockAll(ctx, conn); err != nil {
		s.log.WarnContext(ctx, "section: locks not given back; closing the connection", "err", err)
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = conn.Conn().Close(closeCtx)
		cancel()
	}
	conn.Release()
}

func isLockTimeout(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "55P03"
}

func isDeadlock(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "40P01"
}
