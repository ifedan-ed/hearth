package personal_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/backup/personal"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/secretbox"
	"hearth/internal/storage"
	"hearth/internal/storage/external"
	"hearth/internal/storage/local"
)

// tally watches the runs at the stand-in targets: how many are open at
// once (Open to Close, one run's turn), the most ever, and the order the
// backups started and finished their turns in.
type tally struct {
	mu                sync.Mutex
	now, most         int
	started, finished []int
	writes            map[int]int
	// during runs inside the next write to a stand-in, once.
	during map[int]func()
	// down stand-ins refuse every write before reading it.
	down map[int]bool
}

func (t *tally) open(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.now++
	t.most = max(t.most, t.now)
	t.started = append(t.started, n)
}

func (t *tally) close(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.now--
	t.finished = append(t.finished, n)
}

func (t *tally) wrote(n int) (during func(), down bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writes[n]++
	during = t.during[n]
	delete(t.during, n)
	return during, t.down[n]
}

func (t *tally) snapshot() (most int, started, finished []int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.most, slices.Clone(t.started), slices.Clone(t.finished)
}

// target is a folder on disk standing in for a person's own storage
// (backup number n), each write taking at least slow.
type target struct {
	storage.Backend
	t    *tally
	n    int
	slow time.Duration
}

func (b *target) Write(ctx context.Context, p string, r io.Reader, size int64) (storage.Info, error) {
	time.Sleep(b.slow)
	during, down := b.t.wrote(b.n)
	if during != nil {
		during()
	}
	if down {
		return storage.Info{}, errors.New("the storage is down")
	}
	return b.Backend.Write(ctx, p, r, size)
}

func (b *target) Close() error { b.t.close(b.n); return nil }

// lane is personal backups on three instances sharing one database, as a
// server with several hearth processes runs them, each writing to
// stand-ins named by the backup's address (https://backup.example/<n>).
type lane struct {
	w      *world
	t      *tally
	svc    []*personal.Service
	cancel context.CancelFunc
	slow   map[int]time.Duration
}

func newLane(w *world, turn time.Duration, slow map[int]time.Duration) *lane {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		w.t.Fatal(err)
	}
	l := &lane{w: w, t: &tally{writes: map[int]int{}, during: map[int]func(){}, down: map[int]bool{}}, slow: slow}
	root := w.t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	w.t.Cleanup(cancel)
	for range 3 {
		r := jobs.New(w.a.Pool, slog.Default(), 4)
		svc := personal.New(personal.Deps{Pool: w.a.Pool, Box: box, Files: w.a.Files, Jobs: r, Log: slog.Default(), Turn: turn,
			Open: func(_ context.Context, cfg external.Config, _ func(string, string) error) (storage.Backend, error) {
				n, err := strconv.Atoi(strings.TrimPrefix(cfg.Params["url"], "https://backup.example/"))
				if err != nil {
					return nil, err
				}
				dir := filepath.Join(root, strconv.Itoa(n))
				if err := os.MkdirAll(dir, 0o700); err != nil {
					return nil, err
				}
				b, err := local.New(dir)
				if err != nil {
					return nil, err
				}
				l.t.open(n)
				return &target{Backend: b, t: l.t, n: n, slow: l.slow[n]}, nil
			}})
		svc.Register()
		l.svc = append(l.svc, svc)
		go func() { _ = r.Run(ctx) }()
	}
	return l
}

// person makes an account with files of the given size and a backup of
// all of them to stand-in n; it returns the account and the backup.
func (l *lane) person(n, count, size int) (files.User, int64) {
	w := l.w
	handle := make([]byte, 32)
	_, _ = rand.Read(handle)
	// Straight into the database: two hundred password hashes would be
	// most of the test's time and test nothing here.
	row, err := store.New(w.a.Pool).CreateUser(w.ctx, store.CreateUserParams{Username: "p" + strconv.Itoa(n), PasswordHash: "x",
		Kind: "user", WebauthnHandle: handle})
	if err != nil {
		w.t.Fatal(err)
	}
	u := files.User{ID: row.ID, Username: row.Username}
	for i := range count {
		b := make([]byte, size)
		_, _ = rand.Read(b)
		w.write(u, "/d/f"+strconv.Itoa(i)+".bin", b)
	}
	b, err := l.svc[n%len(l.svc)].Save(w.ctx, u, 0, personal.PersonalBackupInput{Name: "Mine", Kind: "webdav", Enabled: true,
		Params: map[string]string{"url": "https://backup.example/" + strconv.Itoa(n)}})
	if err != nil {
		w.t.Fatal(err)
	}
	return u, b.ID
}

// wait waits until ok, and says, on a timeout, where the lane's jobs and the
// runs stand.
func (l *lane) wait(what string, d time.Duration, ok func() bool) {
	l.w.t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			rows, _ := l.w.a.Pool.Query(l.w.ctx, `SELECT kind, state, priority, attempts, last_error FROM jobs WHERE kind LIKE 'personal-backup%' ORDER BY id LIMIT 20`)
			for rows != nil && rows.Next() {
				var kind, state, lastErr string
				var prio, attempts int32
				_ = rows.Scan(&kind, &state, &prio, &attempts, &lastErr)
				l.w.t.Logf("job %s %s priority %d attempts %d %q", kind, state, prio, attempts, lastErr)
			}
			if rows != nil {
				rows.Close()
			}
			rows, _ = l.w.a.Pool.Query(l.w.ctx, `SELECT id, enabled, last_started IS NOT NULL, last_error, last_report::text FROM personal_backups ORDER BY id LIMIT 5`)
			for rows != nil && rows.Next() {
				var id int64
				var enabled, started bool
				var lastErr, report string
				_ = rows.Scan(&id, &enabled, &started, &lastErr, &report)
				l.w.t.Logf("backup %d enabled %v started %v error %q report %s", id, enabled, started, lastErr, report)
			}
			if rows != nil {
				rows.Close()
			}
			most, started, finished := l.t.snapshot()
			l.w.t.Fatalf("timed out waiting for %s (most at once %d, started %d, finished %d)", what, most, len(started), len(finished))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (l *lane) ask(u files.User, id int64) {
	if err := l.svc[0].RunNow(l.w.ctx, u.ID, id); err != nil {
		l.w.t.Fatal(err)
	}
}

// TestTwoHundredAtOnce: two hundred people press Back up now at the same
// moment on a server of three instances. Never more than one backup runs
// at once (the lane's width, server-wide), every one finishes, and they
// start and finish in the order they were asked for.
func TestTwoHundredAtOnce(t *testing.T) {
	w := newWorld(t)
	const people = 200
	l := newLane(w, time.Hour, map[int]time.Duration{})
	// Each write takes a little while, so two runs at once would overlap.
	for n := range people {
		l.slow[n] = 2 * time.Millisecond
	}
	type asked struct {
		u  files.User
		id int64
	}
	var all []asked
	for n := range people {
		u, id := l.person(n, 2, 1<<10)
		all = append(all, asked{u, id})
	}
	for _, a := range all {
		l.ask(a.u, a.id)
	}
	l.wait("every backup to finish", 4*time.Minute, func() bool {
		_, _, fin := l.t.snapshot()
		return len(fin) == people
	})
	most, started, finished := l.t.snapshot()
	if most != 1 {
		t.Fatalf("%d backups ran at once; the cap is one", most)
	}
	want := make([]int, people)
	for i := range want {
		want[i] = i
	}
	if !slices.Equal(started, want) || !slices.Equal(finished, want) {
		t.Fatalf("not in the order asked:\nstarted  %v\nfinished %v", started, finished)
	}
	for n := range people {
		if l.t.writes[n] != 2 {
			t.Fatalf("backup %d wrote %d files, want 2", n, l.t.writes[n])
		}
	}
}

// TestLongRunTakesTurns: a person's large first copy is running when
// three others ask for theirs. At the end of its turn it gives its place
// to them, they finish before it, and it then goes on from where it
// stopped (each file written once) until it is done; one at a time
// throughout.
func TestLongRunTakesTurns(t *testing.T) {
	w := newWorld(t)
	l := newLane(w, 300*time.Millisecond, map[int]time.Duration{0: 100 * time.Millisecond})
	big, bigID := l.person(0, 20, 1<<10)
	type asked struct {
		u  files.User
		id int64
	}
	var small []asked
	for n := 1; n <= 3; n++ {
		u, id := l.person(n, 1, 1<<10)
		small = append(small, asked{u, id})
	}
	l.ask(big, bigID)
	l.wait("the large copy to start", time.Minute, func() bool {
		l.t.mu.Lock()
		defer l.t.mu.Unlock()
		return l.t.writes[0] > 0
	})
	for _, a := range small {
		l.ask(a.u, a.id)
	}
	l.wait("the large copy to finish", 2*time.Minute, func() bool {
		l.t.mu.Lock()
		defer l.t.mu.Unlock()
		return l.t.writes[0] == 20 && l.t.now == 0 && len(l.t.finished) >= 5
	})
	most, started, finished := l.t.snapshot()
	if most != 1 {
		t.Fatalf("%d backups ran at once; the cap is one", most)
	}
	last := map[int]int{}
	for i, n := range finished {
		last[n] = i
	}
	for n := 1; n <= 3; n++ {
		if last[n] > last[0] {
			t.Fatalf("backup %d finished after the large one (finished %v)", n, finished)
		}
	}
	if slices.Index(started, 1) > slices.Index(started, 2) || slices.Index(started, 2) > slices.Index(started, 3) {
		t.Fatalf("the waiting ones did not start in the order asked: %v", started)
	}
	if n := countOf(started, 0); n < 2 {
		t.Fatalf("the large copy ran in %d turn(s); it should have given its place", n)
	}
	l.t.mu.Lock()
	writes := l.t.writes[0]
	l.t.mu.Unlock()
	if writes != 20 {
		t.Fatalf("the large copy wrote %d files over its turns, want each of 20 once", writes)
	}
	// Its last turn left it done. The report is written after the last
	// file, so it is waited for as well.
	l.wait("the large backup's last turn to say it is done", time.Minute, func() bool {
		list, err := l.svc[0].List(w.ctx, big.ID)
		if err != nil || len(list) != 1 || list[0].LastError != "" {
			t.Fatalf("the large backup's state: %+v %v", list, err)
		}
		var rep personal.Report
		return json.Unmarshal(list[0].LastReport, &rep) == nil && rep.Done
	})
}

func countOf(list []int, v int) int {
	n := 0
	for _, x := range list {
		if x == v {
			n++
		}
	}
	return n
}
