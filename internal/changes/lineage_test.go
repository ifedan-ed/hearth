package changes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/storage/local"
)

// The restore guard's tests (docs/sync-api.md 18.7, ruling R29, and R22's
// G-ids). A restore of the database is played by putting back what a dump
// taken earlier held: the lineage row, the storages' heads and the id
// sequences, as pg_restore would. Each was seen failing on the restore
// mark it replaces (the mark of every 1000 numbers in the primary store):
// G-small and G-ids because a restore of a few numbers passes the mark,
// G-store because the mark comes back with the files, G-live because the
// mark was read only at start, G-missing because there was no outside
// value, G-crash because the mark had no renewal to cut.

// dbDump is what a dump of the database held that the guard's tests put
// back: the lineage value ("" when there was no row), each storage's head,
// and each id sequence's position.
type dbDump struct {
	lineage string
	heads   map[string]int64
	seqs    map[string][2]int64 // last_value, is_called (0 or 1)
}

// idSequences are the sequences R22 moves on, by table.
var idSequences = []string{"fs_entries", "shares", "space_libraries", "external_mounts", "remote_shares", "sync_devices"}

func (w *world) dump() dbDump {
	w.t.Helper()
	d := dbDump{heads: map[string]int64{}, seqs: map[string][2]int64{}}
	err := w.pool.QueryRow(w.ctx, "SELECT value FROM sync_lineage").Scan(&d.lineage)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		w.t.Fatal(err)
	}
	heads, err := store.New(w.pool).AllHeads(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, h := range heads {
		d.heads[h.StorageKey] = h.Seq
	}
	for _, tb := range idSequences {
		var last int64
		var called bool
		if err := w.pool.QueryRow(w.ctx, "SELECT last_value, is_called FROM "+w.seqOf(tb)).Scan(&last, &called); err != nil {
			w.t.Fatal(err)
		}
		c := int64(0)
		if called {
			c = 1
		}
		d.seqs[tb] = [2]int64{last, c}
	}
	return d
}

func (w *world) seqOf(table string) string {
	w.t.Helper()
	var s string
	if err := w.pool.QueryRow(w.ctx, "SELECT pg_get_serial_sequence($1, 'id')", table).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

// putBack restores what d held, as a restore of that dump would.
func (w *world) putBack(d dbDump) {
	w.t.Helper()
	exec := func(sql string, args ...any) {
		w.t.Helper()
		if _, err := w.pool.Exec(w.ctx, sql, args...); err != nil {
			w.t.Fatal(err)
		}
	}
	exec("DELETE FROM sync_lineage")
	if d.lineage != "" {
		exec("INSERT INTO sync_lineage (value) VALUES ($1)", d.lineage)
	}
	for k, seq := range d.heads {
		exec("UPDATE fs_feed_heads SET seq = $2 WHERE storage_key = $1", k, seq)
	}
	for tb, v := range d.seqs {
		exec("SELECT setval($1, $2, $3)", w.seqOf(tb), v[0], v[1] == 1)
	}
}

// epochs is each storage's epoch now.
func (w *world) epochs() map[string]string {
	w.t.Helper()
	heads, err := store.New(w.pool).AllHeads(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[string]string{}
	for _, h := range heads {
		out[h.StorageKey] = h.Epoch
	}
	return out
}

// settle runs the guard once and has the client follow whatever it did,
// so a test starts from a server that has renewed its lineage.
func (w *world) settle(c *client) {
	w.t.Helper()
	if _, err := w.feed.CheckLineage(w.ctx); err != nil {
		w.t.Fatal(err)
	}
	c.catchUp(0)
}

func writeN(w *world, u files.User, prefix string, n int) {
	for i := range n {
		w.write(u, "/"+prefix+strconv.Itoa(i)+".txt", prefix)
	}
}

// TestGSmall (R29): twenty files, a device at the head; the database put
// back to before the last ten numbers, lineage row with it; at start new
// epochs exist before the first answer, and the device's cursor is
// answered 410 `epoch`, never 200.
func TestGSmall(t *testing.T) { eachPlace(t, testGSmall) }

func testGSmall(t *testing.T, place string) {
	w := newWorldIn(t, place)
	ada := w.user("ada")
	c := w.client(ada, "home")
	writeN(w, ada, "a", 10)
	w.settle(c)
	backup := w.dump()
	writeN(w, ada, "b", 10)
	w.settle(c)

	w.putBack(backup)
	w.restart()
	renewed, err := w.feed.CheckLineage(w.ctx)
	if err != nil || !renewed {
		t.Fatalf("a database put back ten numbers: renewed %v, %v", renewed, err)
	}
	if _, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 0); !isExpired(err, ReasonEpoch) {
		t.Fatalf("the device's cursor after the restore: %v", err)
	}
}

// TestGStore (R29): the same with the primary store put back as well, so
// that whatever the store held (the old restore mark did) comes back too.
func TestGStore(t *testing.T) { eachPlace(t, testGStore) }

func testGStore(t *testing.T, place string) {
	dir := t.TempDir()
	disk, err := local.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := newWorldOn(t, disk, nil)
	w.placeIn(place)
	ada := w.user("ada")
	c := w.client(ada, "home")
	key := "home:" + strconv.FormatInt(ada.ID, 10)
	// More than a thousand numbers, so the old mark had something to hold.
	if _, err := w.pool.Exec(w.ctx, "UPDATE fs_feed_heads SET seq = seq + 1000 WHERE storage_key = $1", key); err != nil {
		t.Fatal(err)
	}
	writeN(w, ada, "a", 3)
	w.settle(c)
	backup := w.dump()
	stored := filepath.Join(t.TempDir(), "store")
	if err := os.CopyFS(stored, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(w.ctx, "UPDATE fs_feed_heads SET seq = seq + 1000 WHERE storage_key = $1", key); err != nil {
		t.Fatal(err)
	}
	writeN(w, ada, "b", 3)
	w.settle(c)

	w.putBack(backup)
	// Emptied and filled again in place: the store keeps its folder open.
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(dir, os.DirFS(stored)); err != nil {
		t.Fatal(err)
	}
	w.restart()
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || !renewed {
		t.Fatalf("database and store put back: renewed %v, %v", renewed, err)
	}
	if _, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 0); !isExpired(err, ReasonEpoch) {
		t.Fatalf("the device's cursor after the restore: %v", err)
	}
}

// TestGLive (R29): the lineage row replaced under a running server: new
// epochs within 60 seconds of the clock (the test's clock ticks twice,
// 30 seconds each, as the server's own ticker does).
func TestGLive(t *testing.T) { eachPlace(t, testGLive) }

func testGLive(t *testing.T, place string) {
	w := newWorldIn(t, place)
	ada := w.user("ada")
	c := w.client(ada, "home")
	writeN(w, ada, "a", 3)
	w.settle(c)
	before := w.epochs()

	tick := make(chan time.Time)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(w.ctx)
	go func() { w.feed.RunLineage(ctx, tick); close(done) }()
	defer func() { cancel(); <-done }()
	// The clock's first tick finds the lineage as it was: nothing happens.
	clock := time.Now()
	send := func(at time.Time) {
		t.Helper()
		select {
		case tick <- at:
		case <-time.After(10 * time.Second):
			t.Fatal("the guard does not follow its clock")
		}
	}
	send(clock.Add(30 * time.Second))
	if _, err := w.pool.Exec(w.ctx, "UPDATE sync_lineage SET value = 'put back'"); err != nil {
		t.Fatal(err)
	}
	send(clock.Add(60 * time.Second))
	send(clock.Add(90 * time.Second)) // received only once the second's check is done
	after := w.epochs()
	for k, e := range before {
		if after[k] == e {
			t.Fatalf("storage %s kept its epoch after its lineage row was replaced", k)
		}
	}
}

// TestGCrash (R29): the server killed between each two writes of a
// renewal (outside "next", the database, outside "current"): the next
// start makes no new epochs.
func TestGCrash(t *testing.T) { eachPlace(t, testGCrash) }

func testGCrash(t *testing.T, place string) {
	for _, point := range []string{"next", "database"} {
		t.Run(point, func(t *testing.T) {
			w := newWorldIn(t, place)
			ada := w.user("ada")
			c := w.client(ada, "home")
			writeN(w, ada, "a", 3)
			w.settle(c)
			before := w.epochs()
			asked := false
			w.feed.lineageStop = func(p string) bool {
				asked = asked || p == point
				return p == point
			}
			if _, err := w.feed.CheckLineage(w.ctx); !errors.Is(err, errStopped) {
				t.Fatalf("the renewal cut at %s: %v", point, err)
			}
			if !asked {
				t.Fatalf("the renewal never reached %s", point)
			}
			w.restart()
			if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || renewed {
				t.Fatalf("after a renewal cut at %s: renewed %v, %v", point, renewed, err)
			}
			after := w.epochs()
			for k, e := range before {
				if after[k] != e {
					t.Fatalf("storage %s got a new epoch after a renewal cut at %s", k, point)
				}
			}
		})
	}
}

// TestGMissing (R29): the outside value removed: new epochs. A first start
// on a database with no feed rows yet is not a restore and makes none.
func TestGMissing(t *testing.T) { eachPlace(t, testGMissing) }

func testGMissing(t *testing.T, place string) {
	w := newWorldIn(t, place)
	had, err := store.New(w.pool).HasFeedRows(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	renewed, err := w.feed.CheckLineage(w.ctx)
	if err != nil || renewed != had {
		t.Fatalf("a first start (feed rows %v): renewed %v, %v", had, renewed, err)
	}
	ada := w.user("ada")
	c := w.client(ada, "home")
	writeN(w, ada, "a", 3)
	w.settle(c)
	w.loseOutside()
	w.restart()
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || !renewed {
		t.Fatalf("the outside value missing: renewed %v, %v", renewed, err)
	}
	if _, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 0); !isExpired(err, ReasonEpoch) {
		t.Fatalf("the device's cursor: %v", err)
	}
}

// TestGIDs (R22): entries, a share and a device made; a dump; more made;
// the dump restored; after new epochs every id given next is above every
// id given before the restore. `hearth sync new-epoch` moves them on too.
func TestGIDs(t *testing.T) { eachPlace(t, testGIDs) }

func testGIDs(t *testing.T, place string) {
	w := newWorldIn(t, place)
	ada, bob := w.user("ada"), w.user("bob")
	c := w.client(ada, "home")
	w.mkdir(ada, "/s1")
	w.share(ada, "/s1", bob)
	device := func(name string) int64 {
		t.Helper()
		var id int64
		if err := w.pool.QueryRow(w.ctx, `INSERT INTO sync_devices (user_id, name, platform, client, auth) VALUES ($1, $2, 'linux', 'x', 'token') RETURNING id`,
			ada.ID, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	device("first")
	w.settle(c)
	backup := w.dump()

	// The lineage the restore will lose.
	lostFile := w.write(ada, "/lost.txt", "lost").ID
	w.mkdir(ada, "/s2")
	lostShare := w.share(ada, "/s2", bob)
	lostDevice := device("lost")
	// The other mount kinds' ids, given out in the lost lineage as well
	// (a team folder, a library, an external storage, a remote share).
	next := func(table string) int64 {
		t.Helper()
		var id int64
		if err := w.pool.QueryRow(w.ctx, "SELECT nextval($1)", w.seqOf(table)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	lostOther := map[string]int64{}
	for _, table := range []string{"space_libraries", "external_mounts", "remote_shares"} {
		lostOther[table] = next(table)
	}
	w.settle(c)

	// The restore: those rows are gone, the sequences back where the dump
	// had them.
	for _, del := range []struct {
		sql string
		id  int64
	}{{"DELETE FROM sync_devices WHERE id >= $1", lostDevice}, {"DELETE FROM shares WHERE id >= $1", lostShare}} {
		if _, err := w.pool.Exec(w.ctx, del.sql, del.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.pool.Exec(w.ctx, "DELETE FROM fs_entries WHERE id >= $1 AND NOT is_dir", lostFile); err != nil {
		t.Fatal(err)
	}
	w.putBack(backup)
	w.restart()
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || !renewed {
		t.Fatalf("a restored database: renewed %v, %v", renewed, err)
	}
	if id := w.write(ada, "/after.txt", "after").ID; id <= lostFile {
		t.Fatalf("entry id %d given again after a restore (the lost lineage reached %d)", id, lostFile)
	}
	w.mkdir(ada, "/s3")
	if id := w.share(ada, "/s3", bob); id <= lostShare {
		t.Fatalf("share id %d given again after a restore (lost: %d)", id, lostShare)
	}
	if id := device("after"); id <= lostDevice {
		t.Fatalf("device id %d given again after a restore (lost: %d)", id, lostDevice)
	}
	for table, lost := range lostOther {
		if id := next(table); id <= lost {
			t.Fatalf("%s id %d given again after a restore (lost: %d)", table, id, lost)
		}
	}

	// The command does the same.
	last := device("before command")
	if err := w.feed.NewEpoch(w.ctx); err != nil {
		t.Fatal(err)
	}
	if id := device("after command"); id < last+1<<32 {
		t.Fatalf("device id %d after new-epoch: the sequence did not move on by 2^32 from %d", id, last)
	}
}

// settledWorld is a world whose lineage was renewed once, with a client
// caught up, and its epochs.
func settledWorld(t *testing.T, place string) (*world, map[string]string) {
	t.Helper()
	w := newWorldIn(t, place)
	ada := w.user("ada")
	c := w.client(ada, "home")
	writeN(w, ada, "a", 3)
	w.settle(c)
	return w, w.epochs()
}

func sameEpochs(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	for k, e := range before {
		if after[k] != e {
			t.Fatalf("%s: storage %s got a new epoch", what, k)
		}
	}
}

// TestGCrashTwice (R29, G3): two renewals cut in a row, the first after
// the database's write and the second after the outside "next": the next
// start makes no new epochs. Seen failing when a renewal wrote the
// outside file's old "current" back as "current" (the database then held
// a value the file no longer named).
func TestGCrashTwice(t *testing.T) { eachPlace(t, testGCrashTwice) }

func testGCrashTwice(t *testing.T, place string) {
	w, before := settledWorld(t, place)
	for _, point := range []string{"database", "next"} {
		w.feed.lineageStop = func(p string) bool { return p == point }
		if _, err := w.feed.CheckLineage(w.ctx); !errors.Is(err, errStopped) {
			t.Fatalf("the renewal cut at %s: %v", point, err)
		}
		w.restart()
	}
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || renewed {
		t.Fatalf("after two cut renewals: renewed %v, %v", renewed, err)
	}
	sameEpochs(t, "after two cut renewals", before, w.epochs())
}

// TestGRestoreWhileChecking (R29): a database put back between the
// comparison and the renewal's write is found, never written over. Seen
// failing when the renewal wrote its value whatever the database held.
func TestGRestoreWhileChecking(t *testing.T) { eachPlace(t, testGRestoreWhileChecking) }

func testGRestoreWhileChecking(t *testing.T, place string) {
	w, before := settledWorld(t, place)
	w.feed.lineageStop = func(p string) bool {
		if p == "compared" {
			if _, err := w.pool.Exec(w.ctx, "UPDATE sync_lineage SET value = 'put back'"); err != nil {
				t.Fatal(err)
			}
		}
		return false
	}
	renewed, err := w.feed.CheckLineage(w.ctx)
	if err != nil || !renewed {
		t.Fatalf("a restore during the check: renewed %v, %v", renewed, err)
	}
	after := w.epochs()
	for k, e := range before {
		if after[k] == e {
			t.Fatalf("storage %s kept its epoch", k)
		}
	}
	w.feed.lineageStop = nil
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || renewed {
		t.Fatalf("the check after: renewed %v, %v", renewed, err)
	}
}

// TestGAlarmOnce (R29): new epochs made, then the outside file cannot be
// written (a full disk): the checks that follow do not make new epochs
// again for the same restored value, and the renewal finishes once the
// file can be written. Seen failing when every tick made new epochs and
// moved the ids on again.
func TestGAlarmOnce(t *testing.T) { eachPlace(t, testGAlarmOnce) }

func testGAlarmOnce(t *testing.T, place string) {
	w, _ := settledWorld(t, place)
	if _, err := w.pool.Exec(w.ctx, "UPDATE sync_lineage SET value = 'put back'"); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		var n int
		if err := w.pool.QueryRow(w.ctx, "SELECT count(*) FROM sync_new_epochs").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	made := count()
	w.feed.lineageStop = func(p string) bool { return p == "write" }
	for i := range 3 {
		renewed, err := w.feed.CheckLineage(w.ctx)
		if !errors.Is(err, errStopped) || renewed != (i == 0) {
			t.Fatalf("check %d with the file unwritable: renewed %v, %v", i, renewed, err)
		}
	}
	if n := count() - made; n != 1 {
		t.Fatalf("new epochs made %d times for one restore", n)
	}
	alarmed := w.epochs()
	w.feed.lineageStop = nil
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || renewed {
		t.Fatalf("the check once the file is writable: renewed %v, %v", renewed, err)
	}
	sameEpochs(t, "the renewal finished", alarmed, w.epochs())
	if renewed, err := w.feed.CheckLineage(w.ctx); err != nil || renewed {
		t.Fatalf("the next check: renewed %v, %v", renewed, err)
	}
}
