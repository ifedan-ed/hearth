package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// The race tests of the write path at the service every door shares
// (docs/sync-api.md 18.1, 18.4; docs/sync-server.md section 11): A1, A2,
// A4, A6, D1 to D4. The same tests through the doors themselves (the sync
// API, WebDAV and the web API, mixed) are in internal/httpapi.
//
// Each is run with -race. A test that cannot fail proves nothing:
// TestRacesFailWithoutHolds runs the same bodies on a service whose holds
// hold nothing and must see each fault they prevent.

// raceRounds is how often each race is run: the contract asks 200 for A1.
// FILES_RACE_ROUNDS lowers it for a quick run while building.
func raceRounds(def int) int {
	if n, err := strconv.Atoi(os.Getenv("FILES_RACE_ROUNDS")); err == nil && n > 0 {
		return n
	}
	return def
}

// raceEnv is a service with one person, and counts taken straight from
// the database.
type raceEnv struct {
	*env
	u files.User
}

func newRaceEnv(t *testing.T) *raceEnv {
	e := newEnv(t, nil)
	return &raceEnv{env: e, u: e.user("dan")}
}

func (e *raceEnv) count(sql string, args ...any) int64 {
	e.t.Helper()
	var n int64
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *raceEnv) head() int64 {
	return e.count(`SELECT coalesce((SELECT seq FROM fs_feed_heads WHERE storage_key = $1), 0)`, "home:"+strconv.FormatInt(e.u.ID, 10))
}

func (e *raceEnv) row(p string) store.FsEntry {
	e.t.Helper()
	r, err := e.q.GetEntry(e.ctx, store.GetEntryParams{StorageKey: "home:" + strconv.FormatInt(e.u.ID, 10), Path: strings.TrimPrefix(p, "/")})
	if err != nil {
		e.t.Fatalf("row of %s: %v", p, err)
	}
	return r
}

// together starts n goroutines at once and waits for them.
func together(n int, fn func(i int)) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			fn(i)
		}()
	}
	close(start)
	wg.Wait()
}

// a1Round: n writers put different contents to one file with one
// If-Match. It gives what went wrong, if anything: more or fewer than one
// winner, a content that is not the winner's, another count of versions or
// numbers than one.
func a1Round(e *raceEnv, p string, round, n int) error {
	before := e.row(p)
	// Versions made seconds apart are thinned to one (as in Nextcloud), so
	// they are counted by their ids, which only grow: the ones made in
	// this round are those above the last id before it.
	lastVersion, head := e.count(`SELECT coalesce(max(version_id), 0) FROM file_versions WHERE file_id = $1`, before.ID), e.head()
	var wins, refused atomic.Int32
	var winner, odd atomic.Value
	together(n, func(i int) {
		body := fmt.Sprintf("round %d writer %d", round, i)
		_, _, err := e.svc.Write(e.ctx, e.u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{IfMatch: before.Etag})
		switch {
		case err == nil:
			wins.Add(1)
			winner.Store(body)
		case errors.Is(err, files.ErrPrecondition):
			refused.Add(1)
		default:
			odd.Store(err)
		}
	})
	if err := odd.Load(); err != nil {
		return fmt.Errorf("a writer got %v", err)
	}
	if wins.Load() != 1 || int(refused.Load()) != n-1 {
		return fmt.Errorf("%d writers won and %d were refused, of %d with one If-Match", wins.Load(), refused.Load(), n)
	}
	if got := e.read(e.u, p); got != winner.Load().(string) {
		return fmt.Errorf("the file holds %q, the winner wrote %q", got, winner.Load())
	}
	after := e.row(p)
	if sum := sha256.Sum256([]byte(winner.Load().(string))); !bytes.Equal(after.ContentHash, sum[:]) {
		return fmt.Errorf("the row's hash is not the winner's")
	}
	if v := e.count(`SELECT count(*) FROM file_versions WHERE file_id = $1 AND version_id > $2 AND content_hash = $3`, before.ID, lastVersion, before.ContentHash); v != 1 {
		return fmt.Errorf("%d versions holding the replaced content were made in the round, not one", v)
	}
	if h := e.head() - head; h != 1 {
		return fmt.Errorf("%d numbers were taken, not one", h)
	}
	return nil
}

// TestA1: 50 writers, one If-Match, one file: exactly one wins; the
// content is the winner's; one version; one number. 200 rounds.
func TestA1(t *testing.T) {
	e := newRaceEnv(t)
	e.write(e.u, "/f.txt", "first")
	for round := 0; round < raceRounds(200); round++ {
		if err := a1Round(e, "/f.txt", round, 50); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

// a2Round: n writers create one new name with If-None-Match.
func a2Round(e *raceEnv, p string, n int) error {
	var wins, refused atomic.Int32
	var odd atomic.Value
	together(n, func(i int) {
		body := fmt.Sprintf("creator %d", i)
		_, _, err := e.svc.Write(e.ctx, e.u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{IfNoneMatch: "*"})
		switch {
		case err == nil:
			wins.Add(1)
		case errors.Is(err, files.ErrPrecondition):
			refused.Add(1)
		default:
			odd.Store(err)
		}
	})
	if err := odd.Load(); err != nil {
		return fmt.Errorf("a creator got %v", err)
	}
	if wins.Load() != 1 || int(refused.Load()) != n-1 {
		return fmt.Errorf("%d creators won and %d were refused, of %d", wins.Load(), refused.Load(), n)
	}
	if rows := e.count(`SELECT count(*) FROM fs_entries WHERE name = $1`, strings.TrimPrefix(p, "/")); rows != 1 {
		return fmt.Errorf("%d entries have the name", rows)
	}
	return nil
}

// TestA2: 50 creators of one new name: one file, one winner.
func TestA2(t *testing.T) {
	e := newRaceEnv(t)
	for round := 0; round < raceRounds(200); round++ {
		if err := a2Round(e, fmt.Sprintf("/new-%d.txt", round), 50); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

// TestA4: a write with If-Match racing a move, and racing a delete, of
// the same file. The write lands before (and the file moves or goes with
// the new content) or is refused. Never a file at the old path after the
// move, never content written into the trash, never two files.
func TestA4(t *testing.T) {
	e := newRaceEnv(t)
	if _, err := e.svc.Mkdir(e.ctx, e.u, "/away"); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < raceRounds(200); round++ {
		p := fmt.Sprintf("/w-%d.txt", round)
		old := e.write(e.u, p, "old")
		moving := round%2 == 0
		to := fmt.Sprintf("/away/w-%d.txt", round)
		var wrote, went error
		together(2, func(i int) {
			if i == 0 {
				_, _, wrote = e.svc.Write(e.ctx, e.u, p, strings.NewReader("new!"), 4, files.WriteOptions{IfMatch: old.ETag})
			} else if moving {
				_, _, went = e.svc.Move(e.ctx, e.u, p, to, false, nil)
			} else {
				went = e.svc.Delete(e.ctx, e.u, p, nil)
			}
		})
		if went != nil {
			t.Fatalf("round %d: the unconditional move or delete failed: %v", round, went)
		}
		if wrote != nil && !errors.Is(wrote, files.ErrPrecondition) && !errors.Is(wrote, files.ErrNotFound) {
			t.Fatalf("round %d: the write got %v", round, wrote)
		}
		want := "old"
		if wrote == nil {
			want = "new!"
		}
		// Nothing at the old path, whoever came first.
		if _, err := e.svc.Stat(e.ctx, e.u, p); !errors.Is(err, files.ErrNotFound) {
			t.Fatalf("round %d: a file is at the old path after the move or delete (%v)", round, err)
		}
		if moving {
			if got := e.read(e.u, to); got != want {
				t.Fatalf("round %d: the moved file holds %q, want %q (write: %v)", round, got, want, wrote)
			}
		} else {
			// In the trash, with the content the write left if it won.
			items, err := e.svc.Trash(e.ctx, e.u)
			if err != nil || len(items) == 0 {
				t.Fatalf("round %d: trash %v %v", round, items, err)
			}
			raw, err := e.svc.Primary().Read(e.ctx, "trash/"+strconv.FormatInt(items[0].ID, 10), 0, -1)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(raw)
			raw.Close()
			if string(got) != want {
				t.Fatalf("round %d: the trashed file holds %q, want %q (write: %v)", round, got, want, wrote)
			}
			if err := e.svc.DeleteTrash(e.ctx, e.u, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// a6Round reads the file by id in a loop while the writers of a1Round
// run, and gives what a read returned that it must not: bytes that are
// no content ever sent, or a row whose hash is not the hash of the bytes
// it came with (S11).
func a6Round(e *raceEnv, p string, round, n int, sent *sync.Map) error {
	id := e.row(p).ID
	stop := make(chan struct{})
	var bad atomic.Value
	var reads atomic.Int64
	var wg sync.WaitGroup
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				rc, d, err := e.svc.ReadEntry(e.ctx, e.u, id, "", 0, -1)
				if err != nil {
					bad.Store(fmt.Sprintf("a read failed: %v", err))
					return
				}
				body, err := io.ReadAll(rc)
				rc.Close()
				reads.Add(1)
				sum := sha256.Sum256(body)
				switch _, known := sent.Load(string(body)); {
				case err != nil:
					bad.Store(fmt.Sprintf("a read broke off: %v", err))
				case !known:
					bad.Store(fmt.Sprintf("a read returned %q, which nobody wrote", body))
				case !bytes.Equal(d.Row.ContentHash, sum[:]) || d.Row.Size != int64(len(body)):
					bad.Store(fmt.Sprintf("a read returned %q with the row of other bytes (etag %s)", body, d.Row.Etag))
				}
			}
		}()
	}
	for i := 0; i < n; i++ {
		sent.Store(fmt.Sprintf("round %d writer %d", round, i), true)
	}
	err := a1Round(e, p, round, n)
	close(stop)
	wg.Wait()
	if b := bad.Load(); b != nil {
		return errors.New(b.(string))
	}
	if reads.Load() == 0 {
		return errors.New("no read happened during the round")
	}
	return err
}

// TestA6: readers in a loop during A1 always receive one whole version,
// one of the contents sent, with the row that names it.
func TestA6(t *testing.T) {
	e := newRaceEnv(t)
	e.write(e.u, "/f.txt", "first")
	var sent sync.Map
	sent.Store("first", true)
	for round := 0; round < raceRounds(100); round++ {
		if err := a6Round(e, "/f.txt", round, 20, &sent); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

// replaceRound moves /src-<round> over /name, replacing it, conditional
// on the occupant's etag, n movers at once each with its own source. It
// gives the fault, if any: not exactly one winner, more than one trash
// item, a name that holds neither.
func replaceRound(e *raceEnv, round, n int) error {
	occupant := e.row("/name.txt")
	trash := e.count(`SELECT count(*) FROM trash_items`)
	srcs := make([]files.Node, n)
	for i := range srcs {
		srcs[i] = e.write(e.u, fmt.Sprintf("/src-%d-%d.txt", round, i), fmt.Sprintf("round %d mover %d", round, i))
	}
	head := e.head()
	var wins, refused atomic.Int32
	var winner atomic.Int32
	var odd atomic.Value
	together(n, func(i int) {
		_, err := e.svc.MoveEntry(e.ctx, e.u, srcs[i].Path, "/name.txt", files.MoveOptions{
			Replace: &files.Replace{ID: occupant.ID, Cond: files.Cond{IfMatch: occupant.Etag}}})
		switch {
		case err == nil:
			wins.Add(1)
			winner.Store(int32(i))
		case errors.Is(err, files.ErrPrecondition):
			refused.Add(1)
		default:
			odd.Store(err)
		}
	})
	if err := odd.Load(); err != nil {
		return fmt.Errorf("a mover got %v", err)
	}
	if wins.Load() != 1 || int(refused.Load()) != n-1 {
		return fmt.Errorf("%d movers won and %d were refused, of %d conditional on one occupant", wins.Load(), refused.Load(), n)
	}
	if got, want := e.read(e.u, "/name.txt"), fmt.Sprintf("round %d mover %d", round, winner.Load()); got != want {
		return fmt.Errorf("the name holds %q, the winner moved %q", got, want)
	}
	if t := e.count(`SELECT count(*) FROM trash_items`) - trash; t != 1 {
		return fmt.Errorf("%d trash items were made, not one", t)
	}
	// D4: the occupant's marker and the moved entry carry consecutive
	// numbers, the marker first.
	now := e.row("/name.txt")
	gone := e.count(`SELECT seq FROM fs_gone WHERE entry_id = $1 AND reason = 'trashed'`, occupant.ID)
	if gone != head+1 || now.ChangeSeq != head+2 || e.head() != head+2 {
		return fmt.Errorf("the feed has the occupant gone at %d and the move at %d, after %d", gone, now.ChangeSeq, head)
	}
	// The losers are where they were.
	for i, s := range srcs {
		if int32(i) == winner.Load() {
			continue
		}
		if got := e.read(e.u, s.Path); got != fmt.Sprintf("round %d mover %d", round, i) {
			return fmt.Errorf("a refused mover's file changed: %q", got)
		}
		if err := e.svc.Delete(e.ctx, e.u, s.Path, nil); err != nil {
			return err
		}
	}
	return nil
}

// TestD3 (and D4's numbers): replacing moves onto one name at once, each
// conditional on the occupant's etag: one wins, the others are refused,
// one trash item, the marker and the move numbered one after the other.
func TestD3(t *testing.T) {
	e := newRaceEnv(t)
	e.write(e.u, "/name.txt", "the first occupant")
	for round := 0; round < raceRounds(100); round++ {
		if err := replaceRound(e, round, 8); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

// TestD1: a reader that stats and reads the name in a loop during 1000
// replacing moves never finds nothing there, and always reads a whole
// content that was moved there.
func TestD1(t *testing.T) {
	e := newRaceEnv(t)
	e.write(e.u, "/name.txt", "content 0")
	rounds := raceRounds(1000)
	stop := make(chan struct{})
	var bad atomic.Value
	var looks atomic.Int64
	var wg sync.WaitGroup
	for r := 0; r < 3; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := e.svc.Stat(e.ctx, e.u, "/name.txt"); err != nil {
					bad.Store(fmt.Sprintf("stat of the name: %v", err))
					return
				}
				rc, _, err := e.svc.Read(e.ctx, e.u, "/name.txt", 0, -1)
				if err != nil {
					bad.Store(fmt.Sprintf("read of the name: %v", err))
					return
				}
				body, _ := io.ReadAll(rc)
				rc.Close()
				if !strings.HasPrefix(string(body), "content ") {
					bad.Store(fmt.Sprintf("the name held %q", body))
					return
				}
				looks.Add(1)
			}
		}()
	}
	for i := 1; i <= rounds && bad.Load() == nil; i++ {
		src := e.write(e.u, "/next.txt", fmt.Sprintf("content %d", i))
		if _, _, err := e.svc.Move(e.ctx, e.u, src.Path, "/name.txt", true, nil); err != nil {
			t.Fatalf("move %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	if b := bad.Load(); b != nil {
		t.Fatal(b)
	}
	if looks.Load() < int64(rounds)/10 {
		t.Fatalf("only %d looks during %d moves: the reader did not race", looks.Load(), rounds)
	}
}

// failing is a local store whose rename-over fails when told to: the
// fault of D2, between the occupant being set aside and the rename.
type failing struct {
	*local.Backend
	fail atomic.Bool
}

func (f *failing) RenameOver(ctx context.Context, from, to string) error {
	if f.fail.Load() {
		return errors.New("injected: the rename failed")
	}
	return f.Backend.RenameOver(ctx, from, to)
}

// TestD2: a fault after the occupant is set aside and before the rename
// leaves both entries exactly as they were, by id, etag, hash and number;
// the trash has nothing new; no number was taken; no intent is left.
func TestD2(t *testing.T) {
	plain := newEnv(t, nil) // for its database and accounts; its own store is not used
	kv := testenv.Valkey(t)
	base, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := &failing{Backend: base}
	svc := files.New(files.Deps{Pool: plain.pool, Primary: st, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv)})
	e := &raceEnv{env: &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us}}
	e.u = e.user("dan")
	e.write(e.u, "/name.txt", "the occupant")
	e.write(e.u, "/src.txt", "the mover")
	occupant, src, head := e.row("/name.txt"), e.row("/src.txt"), e.head()

	st.fail.Store(true)
	_, _, err = e.svc.Move(e.ctx, e.u, "/src.txt", "/name.txt", true, nil)
	if err == nil {
		t.Fatal("the move succeeded although its rename failed")
	}
	st.fail.Store(false)
	for _, was := range []store.FsEntry{occupant, src} {
		now := e.row("/" + was.Path)
		if now.ID != was.ID || now.Etag != was.Etag || !bytes.Equal(now.ContentHash, was.ContentHash) || now.ChangeSeq != was.ChangeSeq {
			t.Errorf("%s changed: %+v, was %+v", was.Path, now, was)
		}
	}
	if e.read(e.u, "/name.txt") != "the occupant" || e.read(e.u, "/src.txt") != "the mover" {
		t.Error("the bytes changed")
	}
	if n := e.count(`SELECT count(*) FROM trash_items`); n != 0 {
		t.Errorf("%d trash items left", n)
	}
	if list, err := st.List(e.ctx, "trash"); err == nil && len(list) != 0 {
		t.Errorf("the occupant's second name was left in the trash: %v", list)
	}
	if e.head() != head {
		t.Errorf("a number was taken: %d, was %d", e.head(), head)
	}
	if n := e.count(`SELECT count(*) FROM fs_intents`); n != 0 {
		t.Errorf("%d intents left", n)
	}
	// And the same move, when nothing fails, still works.
	if _, _, err := e.svc.Move(e.ctx, e.u, "/src.txt", "/name.txt", true, nil); err != nil {
		t.Fatal(err)
	}
	if e.read(e.u, "/name.txt") != "the mover" {
		t.Error("the move after the fault did not move")
	}
}

// TestRacesFailWithoutHolds runs the race bodies on a service whose
// holds hold nothing: each must show the fault its test checks for, or
// that test proves nothing. (Faults are expected here; errors a writer
// meets on the way are part of them and are not reported.)
func TestRacesFailWithoutHolds(t *testing.T) {
	seen := func(name string, rounds int, body func(e *raceEnv, round int) error) {
		t.Run(name, func(t *testing.T) {
			e := newRaceEnv(t)
			e.svc.WithoutHolds()
			for round := 0; round < rounds; round++ {
				if err := body(e, round); err != nil {
					t.Logf("without holds, round %d: %v", round, err)
					return
				}
			}
			t.Fatalf("%d rounds without holds showed no fault: the race does not race", rounds)
		})
	}
	seen("A1", 50, func(e *raceEnv, round int) error {
		if round == 0 {
			e.write(e.u, "/f.txt", "first")
		}
		return a1Round(e, "/f.txt", round, 50)
	})
	seen("A2", 50, func(e *raceEnv, round int) error { return a2Round(e, fmt.Sprintf("/new-%d.txt", round), 50) })
	// A6: without holds a reader is told one row and given other bytes.
	var sent sync.Map
	sent.Store("first", true)
	seen("A6", 50, func(e *raceEnv, round int) error {
		if round == 0 {
			e.write(e.u, "/f.txt", "first")
		}
		return a6Round(e, "/f.txt", round, 20, &sent)
	})
	seen("D3", 50, func(e *raceEnv, round int) error {
		if round == 0 {
			e.write(e.u, "/name.txt", "the first occupant")
		}
		return replaceRound(e, round, 8)
	})
}
