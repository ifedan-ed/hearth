package files_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// The tests of the one lock order (feed.go's invariant) and of "disk and
// rows agree" across a move, a delete into the trash and a restore (the
// intents of hold.go; these began as the folder-move hotfix's tests of
// its record of renames, which the intents replaced). TestRenamedWhileFilesAreMade, TestHeadsAreTakenLast and
// TestFolderMovedWhileFilesAreMade fail on the code before the fix (a
// deadlock; the head taken first; the folder's share, version and tag
// rows dropped by a listing).

// lockRounds is how often the folder is renamed, moved and trashed.
// FILES_LOCK_ROUNDS changes it.
func lockRounds(def int) int {
	if n, err := strconv.Atoi(os.Getenv("FILES_LOCK_ROUNDS")); err == nil && n > 0 {
		return n
	}
	return def
}

// strayRows counts rows whose path is not their folder's path and their
// name: what a writer recorded under a folder that had moved away.
func (e *env) strayRows() int64 {
	return e.one(`SELECT count(*) FROM fs_entries c JOIN fs_entries p ON p.id = c.parent_id
		WHERE c.storage_key = p.storage_key AND c.path <> CASE WHEN p.path = '' THEN c.name ELSE p.path || '/' || c.name END`)
}

func (e *env) one(sql string, args ...any) int64 {
	e.t.Helper()
	var n int64
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// TestFolderMovedWhileFilesAreMade: writers make new files in a folder
// (and in a folder inside it) while the folder is renamed, moved to
// another folder and back, and trashed and restored, over and over. No
// rename, move, delete or restore may fail; a writer may only be told the
// folder is not there (it was just moved), and the folders above are
// listed all the while. Afterwards the folder, the file in it, that
// file's kept version and tag and the folder's share are the same rows as
// before, also after the folder above is listed.
func TestFolderMovedWhileFilesAreMade(t *testing.T) {
	e := newEnv(t, nil)
	dan, ada := e.user("dan"), e.user("ada")
	for _, p := range []string{"/dir-0", "/dir-0/sub", "/other"} {
		if _, err := e.svc.Mkdir(e.ctx, dan, p); err != nil {
			t.Fatal(err)
		}
	}
	e.write(dan, "/dir-0/kept.txt", "first")
	kept := e.write(dan, "/dir-0/kept.txt", "second, so the first is a version")
	dir, err := e.svc.Stat(e.ctx, dan, "/dir-0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO shares (owner_id, file_id, share_type, with_user_id, permissions, auto_place) VALUES ($1, $2, 'user', $3, 1, true)`,
		dan.ID, dir.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	tag := e.one(`INSERT INTO tags (name) VALUES ('kept') RETURNING id`)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO file_tags (file_id, tag_id) VALUES ($1, $2)`, kept.ID, tag); err != nil {
		t.Fatal(err)
	}
	counts := func() string {
		return fmt.Sprintf("folder %d, file %d, versions %d, shares %d, tags %d",
			e.one(`SELECT count(*) FROM fs_entries WHERE id = $1`, dir.ID),
			e.one(`SELECT count(*) FROM fs_entries WHERE id = $1`, kept.ID),
			e.one(`SELECT count(*) FROM file_versions WHERE file_id = $1`, kept.ID),
			e.one(`SELECT count(*) FROM shares WHERE file_id = $1`, dir.ID),
			e.one(`SELECT count(*) FROM file_tags WHERE file_id = $1`, kept.ID))
	}
	const whole = "folder 1, file 1, versions 1, shares 1, tags 1"
	if got := counts(); got != whole {
		t.Fatalf("before: %s", got)
	}

	var where atomic.Value // the folder's path right now, as the writers know it
	where.Store("/dir-0")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var made atomic.Int64
	var odd atomic.Value
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				p := where.Load().(string)
				if w%2 == 1 {
					p += "/sub"
				}
				_, _, err := e.svc.Write(e.ctx, dan, fmt.Sprintf("%s/w%d-%d.txt", p, w, i), strings.NewReader("x"), 1, files.WriteOptions{})
				switch {
				case err == nil:
					made.Add(1)
				case errors.Is(err, files.ErrNotFound), errors.Is(err, files.ErrNotDir):
					// The folder was moved under the writer.
				default:
					odd.Store(fmt.Sprintf("a writer got: %v", err))
					return
				}
			}
		}()
	}
	// And the folders above are listed all the while, as an open web app
	// or a syncing client does: a listing that looks while a move is
	// between its steps must not take the old name for a deletion.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, above := range []string{"/", "/other"} {
				if _, _, err := e.svc.List(e.ctx, dan, above); err != nil {
					odd.Store(fmt.Sprintf("a listing got: %v", err))
					return
				}
			}
		}
	}()
	fail := func(round int, what string, err error) {
		close(stop)
		wg.Wait()
		t.Fatalf("round %d: %s failed: %v\nafter it: %s", round, what, err, counts())
	}
	// No move, delete or restore may fail. (Before the rename was made
	// inside the rows' transaction, a writer or a listing that got between
	// its two steps recorded the new place first, and the move was refused.)
	try := func(round int, what string, fn func() error) {
		if err := fn(); err != nil {
			fail(round, what, err)
		}
	}
	cur := "/dir-0"
	for round := 1; round <= lockRounds(400) && odd.Load() == nil; round++ {
		switch round % 8 {
		case 3: // into another folder and back
			away := "/other/away"
			try(round, "move away", func() error { _, _, err := e.svc.Move(e.ctx, dan, cur, away, false, nil); return err })
			where.Store(away)
			try(round, "move back", func() error { _, _, err := e.svc.Move(e.ctx, dan, away, cur, false, nil); return err })
			where.Store(cur)
		case 6: // to the trash and back
			if err := e.svc.Delete(e.ctx, dan, cur, nil); err != nil {
				fail(round, "the delete", err)
			}
			items, err := e.svc.Trash(e.ctx, dan)
			if err != nil || len(items) != 1 {
				fail(round, "the trash's listing", fmt.Errorf("%v, %d items", err, len(items)))
			}
			try(round, "restore", func() error {
				n, err := e.svc.RestoreTrash(e.ctx, dan, items[0].ID)
				if err == nil {
					cur = n.Path
				}
				return err
			})
			where.Store(cur)
		default: // renamed
			next := fmt.Sprintf("/dir-%d", round)
			try(round, "rename", func() error { _, _, err := e.svc.Move(e.ctx, dan, cur, next, false, nil); return err })
			cur = next
			where.Store(cur)
		}
	}
	close(stop)
	wg.Wait()
	if o := odd.Load(); o != nil {
		t.Fatal(o)
	}
	if made.Load() == 0 {
		t.Fatal("no file was made while the folder moved: nothing raced")
	}
	// What a listing of the folder above makes of it.
	if _, _, err := e.svc.List(e.ctx, dan, "/"); err != nil {
		t.Fatal(err)
	}
	if got := counts(); got != whole {
		t.Fatalf("after %d files made under a moving folder: %s", made.Load(), got)
	}
	if n := e.strayRows(); n != 0 {
		t.Fatalf("%d rows are not at their folder's path", n)
	}
	if n := e.svc.DeadlocksMet(); n != 0 {
		t.Fatalf("%d deadlocks were met (and run again)", n)
	}
	if now, err := e.svc.Stat(e.ctx, dan, cur); err != nil || now.ID != dir.ID {
		t.Fatalf("the folder is not the entry it was: %+v %v", now, err)
	}
	if now, err := e.svc.Stat(e.ctx, dan, cur+"/kept.txt"); err != nil || now.ID != kept.ID {
		t.Fatalf("the file is not the entry it was: %+v %v", now, err)
	}
	t.Logf("%d files made during the moves", made.Load())
}

// TestHeadsAreTakenLast holds every statement that takes a storage's
// head to feed.go's order: with the row it must lock held by somebody
// else, the statement must wait without having taken the head. (PlaceEntry
// is left out: it only ever runs on a row its own transaction already
// holds, after MoveEntryTree.)
func TestHeadsAreTakenLast(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	key := "home:" + strconv.FormatInt(dan.ID, 10)
	if _, err := e.svc.Mkdir(e.ctx, dan, "/dir"); err != nil {
		t.Fatal(err)
	}
	f := e.write(dan, "/dir/f.txt", "content")
	dir, _ := e.svc.Stat(e.ctx, dan, "/dir")
	row, err := e.q.GetEntryByID(e.ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE fs_entries SET content_hash = NULL WHERE id = $1`, f.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, c := range []struct {
		name string
		// held is the row somebody else holds; run is the statement.
		held int64
		run  func(q *store.Queries) error
	}{
		{"SetFoundHash", f.ID, func(q *store.Queries) error {
			// First, while the row is still as it was read (its hash
			// unknown), so the statement has a row to wait for.
			_, err := q.SetFoundHash(e.ctx, store.SetFoundHashParams{ID: f.ID, Etag: row.Etag, Size: row.Size, Mtime: row.Mtime, ContentHash: make([]byte, 32)})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}},
		{"UpsertEntry, a new entry: its folder", dir.ID, func(q *store.Queries) error {
			_, err := q.UpsertEntry(e.ctx, store.UpsertEntryParams{StorageKey: key, Path: "dir/new.txt", ParentID: &dir.ID, ParentPath: "dir", Name: "new.txt", Size: 1, Mtime: now, Etag: "e1", Mime: "text/plain"})
			return err
		}},
		{"UpsertEntry, a changed entry: the entry", f.ID, func(q *store.Queries) error {
			_, err := q.UpsertEntry(e.ctx, store.UpsertEntryParams{StorageKey: key, Path: "dir/f.txt", ParentID: &dir.ID, ParentPath: "dir", Name: "f.txt", Size: 99, Mtime: now, Etag: "e2", Mime: "text/plain"})
			return err
		}},
		{"PutFile, a file written: the entry", f.ID, func(q *store.Queries) error {
			_, err := q.PutFile(e.ctx, store.PutFileParams{StorageKey: key, Path: "dir/f.txt", ParentID: &dir.ID, Name: "f.txt", Size: 7, Mtime: now, Etag: "e4", Mime: "text/plain"})
			return err
		}},
		{"SetFileMeta", f.ID, func(q *store.Queries) error {
			_, err := q.SetFileMeta(e.ctx, store.SetFileMetaParams{ID: f.ID, Mtime: now, Exec: false, Etag: "e5"})
			return err
		}},
		{"SetEntryExec", f.ID, func(q *store.Queries) error {
			_, err := q.SetEntryExec(e.ctx, store.SetEntryExecParams{ID: f.ID, Exec: true, Etag: "e3"})
			return err
		}},
		{"NumberEntry", dir.ID, func(q *store.Queries) error {
			_, err := q.NumberEntry(e.ctx, dir.ID)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			holder, err := e.pool.Begin(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(e.ctx)
			if _, err := holder.Exec(e.ctx, `SELECT 1 FROM fs_entries WHERE id = $1 FOR UPDATE`, c.held); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- c.run(e.q) }()
			select {
			case err := <-done:
				t.Fatalf("the statement did not wait for the held row: %v", err)
			case <-time.After(400 * time.Millisecond):
			}
			// It waits. The head must be free meanwhile.
			probe, err := e.pool.Begin(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, herr := probe.Exec(e.ctx, `SELECT 1 FROM fs_feed_heads WHERE storage_key = $1 FOR UPDATE NOWAIT`, key)
			_ = probe.Rollback(e.ctx)
			if err := holder.Rollback(e.ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("the statement, once the row was free: %v", err)
			}
			if herr != nil {
				t.Fatalf("the statement took the storage's head before the row it had to wait for: %v", herr)
			}
		})
	}
}

// TestRowsFailAfterTheBackend: when the record of a move, a delete or a
// restore fails after the change was made on the backend (before its
// transaction, or at its commit), the caller is told it may have happened
// (503 `unavailable`), the operation's intent stays, and the next hold of
// its places (here the folder above's listing) finishes it: everything is
// then where the operation put it, with its ids, the kept version and the
// trash as the operation leaves them, and no intent is left.
func TestRowsFailAfterTheBackend(t *testing.T) {
	boom := errors.New("injected: the rows failed")
	for _, point := range []string{"rows", "commit"} {
		for _, op := range []string{"move", "delete", "restore"} {
			t.Run(point+"/"+op, func(t *testing.T) {
				p := newTwoPlaces(t, op)
				e := p.e
				reached := false
				e.svc.FailRowsAt(func(at string) error {
					if at != point {
						return nil
					}
					reached = true
					return boom
				})
				err := p.run(op)
				e.svc.FailRowsAt(nil)
				if !errors.Is(err, files.ErrUnavailable) || !reached {
					t.Fatalf("got %v (reached %v), want 503 unavailable", err, reached)
				}
				if n := e.one(`SELECT count(*) FROM fs_intents`); n != 1 {
					t.Fatalf("%d intents, want the operation's one", n)
				}
				// The next one to hold its places finishes it.
				if _, _, err := e.svc.List(e.ctx, p.dan, "/"); err != nil {
					t.Fatal(err)
				}
				if n := e.one(`SELECT count(*) FROM fs_intents`); n != 0 {
					t.Fatalf("%d intents left after the listing", n)
				}
				p.after(t, op)
			})
		}
	}
}

// TestListingDoesNotRemoveWhatMoved: a listing reads the backend, then
// the rows. One that read the backend before a move committed and the
// rows after it sees the old name on the backend and the moved entry's
// row nowhere under it: the entry must stay, with its id, at its new
// place, and nothing be recorded under the old name; a file really gone
// goes. (Its differences are looked at again under a hold of the names,
// cache.go reconcile.)
func TestListingDoesNotRemoveWhatMoved(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	key := "home:" + strconv.FormatInt(dan.ID, 10)
	d, err := e.svc.Mkdir(e.ctx, dan, "/d")
	if err != nil {
		t.Fatal(err)
	}
	f := e.write(dan, "/gone.txt", "x")
	rootRow, err := e.q.GetEntry(e.ctx, store.GetEntryParams{StorageKey: key, Path: ""})
	if err != nil {
		t.Fatal(err)
	}
	home := "users/" + strconv.FormatInt(dan.ID, 10) + "/files"
	// What the backend showed before the move: "d" and "gone.txt".
	before, err := e.svc.Primary().List(e.ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	for i := range before {
		before[i].Path = strings.TrimPrefix(before[i].Path, home+"/")
	}
	if _, _, err := e.svc.Move(e.ctx, dan, "/d", "/e", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ReconcileWith(e.ctx, key, rootRow, before); err != nil {
		t.Fatal(err)
	}
	if now, err := e.svc.Stat(e.ctx, dan, "/e"); err != nil || now.ID != d.ID {
		t.Fatalf("the moved folder: %+v %v", now, err)
	}
	if n := e.one(`SELECT count(*) FROM fs_entries WHERE storage_key = $1 AND path = 'd'`, key); n != 0 {
		t.Fatal("the old name was recorded anew")
	}
	if now, err := e.svc.Stat(e.ctx, dan, "/gone.txt"); err != nil || now.ID != f.ID {
		t.Fatalf("a file still on the disk was removed: %+v %v", now, err)
	}
	// Really gone from the disk: the next listing removes it.
	if err := e.svc.Primary().Remove(e.ctx, home+"/gone.txt"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.List(e.ctx, dan, "/"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/gone.txt"); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("the file gone from the disk is still there: %v", err)
	}
	if now, err := e.svc.Stat(e.ctx, dan, "/e"); err != nil || now.ID != d.ID {
		t.Fatalf("the moved folder after the listing: %+v %v", now, err)
	}
}

// TestRenamedWhileFilesAreMade is the fault as the review reported it
// (finding 1, its TestReviewMoveDeadlock): four writers make new files in
// a folder that is renamed over and over (and, beyond the review, writers
// that change a file that exists). No rename may fail, and no deadlock
// may even be met; a writer may only be told the folder is not there;
// every row is at its folder's path; afterwards a listing of the
// folder above keeps the folder's share and its file's version and tag.
// Before the fix a rename ended as a deadlock's victim (40P01) within the
// first rounds, and the listing dropped all of them.
func TestRenamedWhileFilesAreMade(t *testing.T) {
	e := newEnv(t, nil)
	dan, ada := e.user("dan"), e.user("ada")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/dir-0"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/dir-0/kept.txt", "first")
	kept := e.write(dan, "/dir-0/kept.txt", "second")
	dir, _ := e.svc.Stat(e.ctx, dan, "/dir-0")
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO shares (owner_id, file_id, share_type, with_user_id, permissions, auto_place) VALUES ($1, $2, 'user', $3, 1, true)`, dan.ID, dir.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `WITH t AS (INSERT INTO tags (name) VALUES ('kept') RETURNING id) INSERT INTO file_tags (file_id, tag_id) SELECT $1, id FROM t`, kept.ID); err != nil {
		t.Fatal(err)
	}
	var where atomic.Value
	where.Store("/dir-0")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var made atomic.Int64
	var odd atomic.Value
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				// Even writers make new files, odd ones keep changing one
				// file that exists (an upsert of a row it must lock).
				name := fmt.Sprintf("%s/w%d-%d.txt", where.Load(), w, i)
				body := "x"
				if w%2 == 1 {
					name, body = fmt.Sprintf("%s/w%d.txt", where.Load(), w), strings.Repeat("y", 1+i%7)
				}
				_, _, err := e.svc.Write(e.ctx, dan, name, strings.NewReader(body), int64(len(body)), files.WriteOptions{})
				switch {
				case err == nil:
					made.Add(1)
				case errors.Is(err, files.ErrNotFound), errors.Is(err, files.ErrNotDir):
				default:
					odd.Store(fmt.Sprintf("a writer got: %v", err))
					return
				}
			}
		}()
	}
	var failed error
	round := 0
	for round = 1; round <= lockRounds(400) && odd.Load() == nil; round++ {
		next := fmt.Sprintf("/dir-%d", round)
		if _, _, err := e.svc.Move(e.ctx, dan, where.Load().(string), next, false, nil); err != nil {
			failed = err
			break
		}
		where.Store(next)
	}
	close(stop)
	wg.Wait()
	if failed != nil {
		t.Fatalf("rename %d failed: %v", round, failed)
	}
	if o := odd.Load(); o != nil {
		t.Fatal(o)
	}
	if now, err := e.svc.Stat(e.ctx, dan, where.Load().(string)); err != nil || now.ID != dir.ID {
		t.Fatalf("the folder is not the entry it was: %+v %v", now, err)
	}
	if made.Load() == 0 {
		t.Fatal("no file was made during the renames: nothing raced")
	}
	// What the review saw go after the failed rename: one listing of the
	// folder above dropped all of it.
	if _, _, err := e.svc.List(e.ctx, dan, "/"); err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("folder %d, file %d, versions %d, shares %d, tags %d",
		e.one(`SELECT count(*) FROM fs_entries WHERE id = $1`, dir.ID), e.one(`SELECT count(*) FROM fs_entries WHERE id = $1`, kept.ID),
		e.one(`SELECT count(*) FROM file_versions WHERE file_id = $1`, kept.ID), e.one(`SELECT count(*) FROM shares WHERE file_id = $1`, dir.ID),
		e.one(`SELECT count(*) FROM file_tags WHERE file_id = $1`, kept.ID))
	if got != "folder 1, file 1, versions 1, shares 1, tags 1" {
		t.Fatalf("after the renames and a listing: %s", got)
	}
	if n := e.strayRows(); n != 0 {
		t.Fatalf("%d rows are not at their folder's path", n)
	}
	// One lock order: not even a deadlock that was survived.
	if n := e.svc.DeadlocksMet(); n != 0 {
		t.Fatalf("%d deadlocks were met (and run again)", n)
	}
	t.Logf("%d renames, %d files written during them", round-1, made.Load())
}

// died is what the "process" of TestXBetween
// dies of.

// TestXBetween (docs/sync-api.md 18.7, X-between; docs/sync.md R41): the
// process stops after the backend step of a move, a delete into the
// trash and a restore, at the commit of the rows (the crash tests,
// crash_test.go, kill a real process at every step; this one keeps the
// shares, versions and tags that hang on the ids in view):
//
//   - before any recovery, a person's next click (a listing of the folder
//     above) finishes the operation first and records it whole;
//   - the entries keep their ids, and with them their share, kept
//     version and tag;
//   - recovery then has nothing left to do.
func TestXBetween(t *testing.T) {
	for _, op := range []string{"move", "delete", "restore"} {
		t.Run(op, func(t *testing.T) {
			p := newTwoPlaces(t, op)
			e := p.e
			e.svc.FailRowsAt(func(point string) error {
				if point == "commit" {
					panic(died{})
				}
				return nil
			})
			func() {
				defer func() {
					if r := recover(); r != (died{}) {
						t.Fatalf("the operation did not die at the commit: %v", r)
					}
				}()
				_ = p.run(op)
			}()
			e.svc.FailRowsAt(nil)
			if n := e.one(`SELECT count(*) FROM fs_intents`); n != 1 {
				t.Fatalf("%d intents left, want the one", n)
			}
			// Before any recovery: what a person's next click does.
			if _, _, err := e.svc.List(e.ctx, p.dan, "/"); err != nil {
				t.Fatal(err)
			}
			p.after(t, op)
			if n, err := e.svc.Recover(e.ctx); err != nil || n != 0 {
				t.Fatalf("recovery finished %d (%v) after the listing had", n, err)
			}
		})
	}
}

// died is what a test panics with to stop an operation where it is, as a
// dead process would (its hold and connection given back, its intent
// left).
type died struct{}

// twoPlaces is the setting of the tests below: /dir with f.txt (one kept
// version) shared with ada, and a trash item for "restore".
type twoPlaces struct {
	e         *env
	dan       files.User
	dir, f    files.Node
	item      int64
	trashRows int64
}

func newTwoPlaces(t *testing.T, op string) *twoPlaces {
	e := newEnv(t, nil)
	dan, ada := e.user("dan"), e.user("ada")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/dir"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/dir/f.txt", "first")
	f := e.write(dan, "/dir/f.txt", "second")
	dir, _ := e.svc.Stat(e.ctx, dan, "/dir")
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO shares (owner_id, file_id, share_type, with_user_id, permissions, auto_place) VALUES ($1, $2, 'user', $3, 1, true)`,
		dan.ID, dir.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `WITH t AS (INSERT INTO tags (name) VALUES ('kept') RETURNING id) INSERT INTO file_tags (file_id, tag_id) SELECT $1, id FROM t`, f.ID); err != nil {
		t.Fatal(err)
	}
	p := &twoPlaces{e: e, dan: dan, dir: dir, f: f}
	if op == "restore" {
		if err := e.svc.Delete(e.ctx, dan, "/dir", nil); err != nil {
			t.Fatal(err)
		}
		items, _ := e.svc.Trash(e.ctx, dan)
		p.item = items[0].ID
	}
	p.trashRows = e.one(`SELECT count(*) FROM trash_items`)
	return p
}

// run does op: a move of /dir to /moved, a delete of /dir, or a restore.
func (p *twoPlaces) run(op string) error {
	e := p.e
	switch op {
	case "move":
		_, _, err := e.svc.Move(e.ctx, p.dan, "/dir", "/moved", false, nil)
		return err
	case "delete":
		return e.svc.Delete(e.ctx, p.dan, "/dir", nil)
	default:
		_, err := e.svc.RestoreTrash(e.ctx, p.dan, p.item)
		return err
	}
}

// at checks the folder and the file are the same rows, readable at path
// (in the tree), with the version and the share, after a listing.
func (p *twoPlaces) at(t *testing.T, path string) {
	t.Helper()
	e := p.e
	if _, _, err := e.svc.List(e.ctx, p.dan, "/"); err != nil {
		t.Fatal(err)
	}
	if now, err := e.svc.Stat(e.ctx, p.dan, path); err != nil || now.ID != p.dir.ID {
		t.Fatalf("the folder at %s: %+v %v", path, now, err)
	}
	if now, err := e.svc.Stat(e.ctx, p.dan, path+"/f.txt"); err != nil || now.ID != p.f.ID || e.read(p.dan, path+"/f.txt") != "second" {
		t.Fatalf("the file at %s: %+v %v", path, now, err)
	}
	v, sh, tg := e.one(`SELECT count(*) FROM file_versions WHERE file_id = $1`, p.f.ID), e.one(`SELECT count(*) FROM shares WHERE file_id = $1`, p.dir.ID),
		e.one(`SELECT count(*) FROM file_tags WHERE file_id = $1`, p.f.ID)
	if v != 1 || sh != 1 || tg != 1 {
		t.Fatalf("versions %d, shares %d, tags %d", v, sh, tg)
	}
}

// after checks the state op leaves when it is carried out: the folder
// and the file are the same rows, with their share, version and tag, at
// /moved after a move, in the trash after a delete, at /dir after a
// restore.
func (p *twoPlaces) after(t *testing.T, op string) {
	t.Helper()
	e := p.e
	switch op {
	case "move":
		p.at(t, "/moved")
		if _, err := e.svc.Stat(e.ctx, p.dan, "/dir"); !errors.Is(err, files.ErrNotFound) {
			t.Fatalf("something is still at the old place: %v", err)
		}
	case "restore":
		p.at(t, "/dir")
		if n := e.one(`SELECT count(*) FROM trash_items`); n != p.trashRows-1 {
			t.Fatalf("%d trash items, want %d", n, p.trashRows-1)
		}
	case "delete":
		if _, err := e.svc.Stat(e.ctx, p.dan, "/dir"); !errors.Is(err, files.ErrNotFound) {
			t.Fatalf("the deleted folder is in the tree: %v", err)
		}
		if n := e.one(`SELECT count(*) FROM trash_items`); n != p.trashRows+1 {
			t.Fatalf("%d trash items, want %d", n, p.trashRows+1)
		}
		v, sh, tg := e.one(`SELECT count(*) FROM file_versions WHERE file_id = $1`, p.f.ID), e.one(`SELECT count(*) FROM shares WHERE file_id = $1`, p.dir.ID),
			e.one(`SELECT count(*) FROM file_tags WHERE file_id = $1`, p.f.ID)
		if v != 1 || sh != 1 || tg != 1 {
			t.Fatalf("in the trash: versions %d, shares %d, tags %d", v, sh, tg)
		}
	}
}

// TestCommitAnswerLost: the rows' transaction commits but its answer is
// an error (the connection lost after the commit). The operation is done:
// the caller is told so (the intent, which the commit deleted, says it
// committed), and nothing is left to finish.
func TestCommitAnswerLost(t *testing.T) {
	for _, op := range []string{"move", "delete", "restore"} {
		t.Run(op, func(t *testing.T) {
			p := newTwoPlaces(t, op)
			e := p.e
			reached := false
			e.svc.FailRowsAt(func(point string) error {
				if point == "answer" {
					reached = true
					return errors.New("injected: the commit's answer was lost")
				}
				return nil
			})
			err := p.run(op)
			e.svc.FailRowsAt(nil)
			if err != nil || !reached {
				t.Fatalf("got %v (answer lost: %v), want the move done", err, reached)
			}
			if n := e.one(`SELECT count(*) FROM fs_intents`); n != 0 {
				t.Fatalf("%d intents left", n)
			}
			switch op {
			case "move":
				p.at(t, "/moved")
			case "restore":
				p.at(t, "/dir")
			case "delete":
				if _, err := e.svc.Stat(e.ctx, p.dan, "/dir"); !errors.Is(err, files.ErrNotFound) {
					t.Fatalf("the deleted folder is in the tree: %v", err)
				}
				items, _ := e.svc.Trash(e.ctx, p.dan)
				if len(items) != 1 {
					t.Fatalf("%d trash items", len(items))
				}
				if _, err := e.svc.RestoreTrash(e.ctx, p.dan, items[0].ID); err != nil {
					t.Fatal(err)
				}
				p.at(t, "/dir")
			}
		})
	}
}

// TestRecoveryLeavesALiveMove: recovery runs (another instance's minute
// job) while an operation is between its backend step and its record. It
// must leave the operation's intent alone (its places are held), and the
// operation must work.
func TestRecoveryLeavesALiveMove(t *testing.T) {
	for _, op := range []string{"move", "delete", "restore"} {
		t.Run(op, func(t *testing.T) {
			p := newTwoPlaces(t, op)
			e := p.e
			ran, settled := false, 0
			e.svc.FailRowsAt(func(point string) error {
				if point == "rows" && !ran {
					ran = true
					n, err := e.svc.Recover(e.ctx)
					settled = n
					return err
				}
				return nil
			})
			err := p.run(op)
			e.svc.FailRowsAt(nil)
			if err != nil || !ran || settled != 0 {
				t.Fatalf("got %v; recovery ran %v and settled %d: want it to leave the live move alone", err, ran, settled)
			}
			if n := e.one(`SELECT count(*) FROM fs_intents`); n != 0 {
				t.Fatalf("%d intents left", n)
			}
			switch op {
			case "move":
				p.at(t, "/moved")
			case "restore":
				p.at(t, "/dir")
			}
		})
	}
}

// failAtCommit makes the next record fail at its commit, after the rename.
func failAtCommit(e *env, err error) {
	e.svc.FailRowsAt(func(point string) error {
		if point == "commit" {
			return err
		}
		return nil
	})
}

// TestListingAfterAFailedCommit: a move's commit fails after its
// rename; a listing of the folder above then finds the old name missing
// and the new one there. It finishes the move (it holds the names that
// differ, which the intent touches) and removes nothing.
func TestListingAfterAFailedCommit(t *testing.T) {
	p := newTwoPlaces(t, "move")
	e := p.e
	failAtCommit(e, errors.New("injected: the commit failed"))
	if err := p.run("move"); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("got %v, want 503", err)
	}
	e.svc.FailRowsAt(nil)
	p.after(t, "move")
}

// TestMoveOutlivesItsRequest: the client goes away after the rename. The
// move is finished all the same, not left half done or undone.
func TestMoveOutlivesItsRequest(t *testing.T) {
	p := newTwoPlaces(t, "move")
	e := p.e
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.svc.FailRowsAt(func(point string) error {
		if point == "commit" {
			cancel()
		}
		return nil
	})
	_, _, err := e.svc.Move(ctx, p.dan, "/dir", "/moved", false, nil)
	e.svc.FailRowsAt(nil)
	if err != nil {
		t.Fatalf("the move: %v", err)
	}
	p.at(t, "/moved")
}

// TestNewPlaceNeverANewEntry: after a death between the rename and the
// commit, the new place is never recorded as a new entry: a listing finds
// the intent on the names it would record and finishes the move first,
// so the new place has the moved folder's id.
func TestNewPlaceNeverANewEntry(t *testing.T) {
	p := newTwoPlaces(t, "move")
	e := p.e
	e.svc.FailRowsAt(func(point string) error {
		if point == "commit" {
			panic(died{})
		}
		return nil
	})
	func() {
		defer func() { _ = recover() }()
		_ = p.run("move")
	}()
	e.svc.FailRowsAt(nil)
	_, kids, err := e.svc.List(e.ctx, p.dan, "/")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kids {
		if k.Name == "moved" && k.ID != p.dir.ID {
			t.Fatalf("the listing recorded the new place as entry %d, not the moved folder %d", k.ID, p.dir.ID)
		}
	}
	p.after(t, "move")
}

// TestRecoveryKeepsWhatItCannotJudge: after a death between a folder's
// rename and its record, something is made by hand at the old place.
// Recovery cannot carry the move out without overwriting one of them: it
// refuses, says so, and keeps the intent; the rows stay, and the places
// answer "unavailable" rather than be recorded wrongly.
func TestRecoveryKeepsWhatItCannotJudge(t *testing.T) {
	p := newTwoPlaces(t, "move")
	e := p.e
	e.svc.FailRowsAt(func(point string) error {
		if point == "commit" {
			panic(died{})
		}
		return nil
	})
	func() {
		defer func() { _ = recover() }()
		_ = p.run("move")
	}()
	e.svc.FailRowsAt(nil)
	home := "users/" + strconv.FormatInt(p.dan.ID, 10) + "/files"
	if err := e.svc.Primary().MakeDir(e.ctx, home+"/dir"); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.Recover(e.ctx); err == nil || n != 0 {
		t.Fatalf("recovery finished %d (%v): want it to refuse", n, err)
	}
	if n := e.one(`SELECT count(*) FROM fs_intents`); n != 1 {
		t.Fatalf("%d intents left, want the one", n)
	}
	if _, _, err := e.svc.List(e.ctx, p.dan, "/"); err != nil && !errors.Is(err, files.ErrUnavailable) {
		t.Fatal(err)
	}
	if n := e.one(`SELECT count(*) FROM fs_entries WHERE id IN ($1, $2)`, p.dir.ID, p.f.ID); n != 2 {
		t.Fatalf("%d of the folder's and the file's rows left", n)
	}
}

// TestFolderLockedBeforeEntry: UpsertEntry of an entry that exists waits
// for its folder without holding the entry's row (feed.go's order: a
// folder before what is in it).
func TestFolderLockedBeforeEntry(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	key := "home:" + strconv.FormatInt(dan.ID, 10)
	if _, err := e.svc.Mkdir(e.ctx, dan, "/dir"); err != nil {
		t.Fatal(err)
	}
	f := e.write(dan, "/dir/f.txt", "content")
	dir, _ := e.svc.Stat(e.ctx, dan, "/dir")
	holder, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(e.ctx)
	if _, err := holder.Exec(e.ctx, `SELECT 1 FROM fs_entries WHERE id = $1 FOR UPDATE`, dir.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	done := make(chan error, 1)
	go func() {
		_, err := e.q.UpsertEntry(e.ctx, store.UpsertEntryParams{StorageKey: key, Path: "dir/f.txt", ParentID: &dir.ID, ParentPath: "dir",
			Name: "f.txt", Size: 99, Mtime: now, Etag: "e2", Mime: "text/plain"})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the upsert did not wait for its folder: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	probe, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, perr := probe.Exec(e.ctx, `SELECT 1 FROM fs_entries WHERE id = $1 FOR UPDATE NOWAIT`, f.ID)
	_ = probe.Rollback(e.ctx)
	_ = holder.Rollback(e.ctx)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if perr != nil {
		t.Fatalf("the upsert holds the entry's row while it waits for its folder: %v", perr)
	}
}

// TestManyMovesAtOnce: more moves at once than the pool has connections.
// A move uses one connection, its hold's, from its intent to its record;
// if it took a second while holding the first, this many would wait for
// each other forever and the whole space with them (section's ceiling).
func TestManyMovesAtOnce(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	n := int(e.pool.Config().MaxConns) * 3
	for i := 0; i < n; i++ {
		e.write(dan, fmt.Sprintf("/f%d.txt", i), "x")
	}
	done := make(chan error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			_, _, err := e.svc.Move(e.ctx, dan, fmt.Sprintf("/f%d.txt", i), fmt.Sprintf("/g%d.txt", i), false, nil)
			done <- err
		}()
	}
	close(start)
	timeout := time.After(60 * time.Second)
	for i := 0; i < n; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("a move: %v", err)
			}
		case <-timeout:
			st := e.pool.Stat()
			t.Fatalf("%d of %d moves still waiting after 60 s; %d of %d connections taken", n-i, n, st.AcquiredConns(), st.MaxConns())
		}
	}
}

// TestLockOrderWithoutHolds keeps the database's own lock order proved
// now that holds keep a folder's move and the writers below it apart
// (and with them, the deadlock TestRenamedWhileFilesAreMade was written
// for): the same renames and writers with holds that hold nothing, so
// every statement meets every other in the database. Errors of the
// operations are expected there (they race freely); a deadlock, met and
// run again or answered, is not. The writers outside holds (the hash
// job, encryption's feed, the folders above a change in a sibling) rely
// on that order alone.
func TestLockOrderWithoutHolds(t *testing.T) {
	e := newEnv(t, nil)
	e.svc.WithoutHolds()
	dan := e.user("dan")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/dir-0"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/dir-0/kept.txt", "first")
	e.write(dan, "/dir-0/kept.txt", "second")
	var where atomic.Value
	where.Store("/dir-0")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var answered atomic.Int64
	deadlock := func(err error) {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && (pe.Code == "40P01" || pe.Code == "40001") {
			answered.Add(1)
		}
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				p := where.Load().(string)
				_, _, err := e.svc.Write(e.ctx, dan, fmt.Sprintf("%s/w%d-%d.txt", p, w, i), strings.NewReader("x"), 1, files.WriteOptions{})
				deadlock(err)
				_, _, err = e.svc.Write(e.ctx, dan, p+"/kept.txt", strings.NewReader(fmt.Sprint(w, i)), -1, files.WriteOptions{})
				deadlock(err)
			}
		}()
	}
	for round := 1; round <= lockRounds(100); round++ {
		cur, next := where.Load().(string), fmt.Sprintf("/dir-%d", round)
		_, _, err := e.svc.Move(e.ctx, dan, cur, next, false, nil)
		deadlock(err)
		if err == nil {
			where.Store(next)
		}
	}
	close(stop)
	wg.Wait()
	if n := e.svc.DeadlocksMet() + answered.Load(); n != 0 {
		t.Fatalf("%d deadlocks without holds: some statements lock in another order", n)
	}
}

// TestSettleByHand: the operation TestRecoveryKeepsWhatItCannotJudge
// leaves is listed with its reason, its places answer a 503 that names
// the command, finishing it again still refuses, and once a person has put
// the folder back where the rows say it is, giving it up lets the places
// answer with everything in them.
func TestSettleByHand(t *testing.T) {
	p := newTwoPlaces(t, "move")
	e := p.e
	e.svc.FailRowsAt(func(point string) error {
		if point == "commit" {
			panic(died{})
		}
		return nil
	})
	func() {
		defer func() { _ = recover() }()
		_ = p.run("move")
	}()
	e.svc.FailRowsAt(nil)
	home := "users/" + strconv.FormatInt(p.dan.ID, 10) + "/files"
	st := e.svc.Primary()
	if err := st.MakeDir(e.ctx, home+"/dir"); err != nil {
		t.Fatal(err)
	}
	stuck, err := e.svc.StuckIntents(e.ctx)
	if err != nil || len(stuck) != 1 || stuck[0].Kind != "move" || stuck[0].Reason == "" {
		t.Fatalf("stuck: %+v %v", stuck, err)
	}
	if _, _, err := e.svc.List(e.ctx, p.dan, "/"); err == nil || !strings.Contains(err.Error(), files.SettleCommand) {
		t.Fatalf("the place's answer does not name the command: %v", err)
	}
	if err := e.svc.SettleIntent(e.ctx, stuck[0].ID, false); err == nil {
		t.Fatal("finished over the hand-made folder")
	}
	// The person: the hand-made folder away, the moved one back.
	if err := st.Remove(e.ctx, home+"/dir"); err != nil {
		t.Fatal(err)
	}
	if err := st.Rename(e.ctx, home+"/moved", home+"/dir"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SettleIntent(e.ctx, stuck[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SettleIntent(e.ctx, stuck[0].ID, true); !errors.Is(err, files.ErrNoIntent) {
		t.Fatalf("settled twice: %v", err)
	}
	if n := e.one(`SELECT count(*) FROM fs_intents`); n != 0 {
		t.Fatalf("%d intents left", n)
	}
	_, kids, err := e.svc.List(e.ctx, p.dan, "/dir")
	if err != nil || len(kids) != 1 || kids[0].ID != p.f.ID {
		t.Fatalf("after settling: %v %v", kids, err)
	}
	if stuck, err := e.svc.StuckIntents(e.ctx); err != nil || len(stuck) != 0 {
		t.Fatalf("still stuck: %+v %v", stuck, err)
	}
}
