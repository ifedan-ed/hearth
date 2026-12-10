package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"log/slog"
	"os"
	"path/filepath"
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

// loadTarget is a folder on disk standing in for a person's own storage;
// it counts the backups writing at once.
type loadTarget struct {
	storage.Backend
	done func()
}

func (b *loadTarget) Close() error { b.done(); return nil }

// TestPersonalBackupLoad measures what personal backups cost the people
// using the server: a folder listing's time, signed in, while nothing
// runs and while two hundred people's backups run (all asked for at
// once), at the admins' default bandwidth (4 MiB/s) and at the most they
// may set (1 GiB/s). Web and jobs share one process here (live runs them
// in two containers), so this is the harder case. The figures are
// logged (docs/performance.md, "Personal backups"); the check is that
// never more than one backup runs at once.
func TestPersonalBackupLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("-short leaves the load measurement out")
	}
	e := newEnv(t)
	ctx := context.Background()
	t.Logf("race detector on: %v (figures count only without it)", raceOn)
	e.user("reader", false, "")
	rc := e.client()
	must(t, rc.signin("reader", pw), 200)
	reader, _ := e.app.Users.ByUsername(ctx, "reader")
	ru := files.User{ID: reader.ID, Username: reader.Username}
	for i := range 60 {
		if _, _, err := e.app.Files.Write(ctx, ru, "/doc"+strconv.Itoa(i)+".txt", strings.NewReader("hello"), 5, files.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	// Two hundred people, each with ten files of 64 KiB (128 MB in all)
	// and a backup of all of them.
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	running, most, finished := 0, 0, 0
	root := t.TempDir()
	runner := jobs.New(e.app.Pool, slog.Default(), 4)
	svc := personal.New(personal.Deps{Pool: e.app.Pool, Box: box, Files: e.app.Files, Jobs: runner, Log: slog.Default(),
		Open: func(_ context.Context, cfg external.Config, _ func(string, string) error) (storage.Backend, error) {
			dir := filepath.Join(root, strings.TrimPrefix(cfg.Params["url"], "https://backup.example/"))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
			b, err := local.New(dir)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			running++
			most = max(most, running)
			mu.Unlock()
			return &loadTarget{Backend: b, done: func() { mu.Lock(); running--; finished++; mu.Unlock() }}, nil
		}})
	svc.Register()
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = runner.Run(rctx) }()
	const people = 200
	type person struct {
		u  files.User
		id int64
	}
	var all []person
	body := make([]byte, 64<<10)
	for n := range people {
		handle := make([]byte, 32)
		_, _ = rand.Read(handle)
		row, err := store.New(e.app.Pool).CreateUser(ctx, store.CreateUserParams{Username: "p" + strconv.Itoa(n), PasswordHash: "x",
			Kind: "user", WebauthnHandle: handle})
		if err != nil {
			t.Fatal(err)
		}
		u := files.User{ID: row.ID, Username: row.Username}
		for i := range 10 {
			_, _ = rand.Read(body)
			if _, _, err := e.app.Files.Write(ctx, u, "/f"+strconv.Itoa(i)+".bin", bytes.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		b, err := svc.Save(ctx, u, 0, personal.PersonalBackupInput{Name: "Mine", Kind: "webdav", Enabled: true,
			Params: map[string]string{"url": "https://backup.example/a" + strconv.Itoa(n)}})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, person{u, b.ID})
	}

	list := func() int {
		r := rc.do("GET", "/api/v1/files/list?path=/", nil)
		if r.status != 200 {
			t.Fatalf("listing: %d", r.status)
		}
		return len(r.raw)
	}
	const n = 400
	report := func(name string, ds []time.Duration) {
		t.Logf("%-44s p50 %6.2f  p95 %6.2f  p99 %6.2f ms", name, ms(ds[len(ds)/2]), ms(ds[len(ds)*95/100]), ms(ds[len(ds)*99/100]))
	}
	// A warm-up, then the server idle.
	timeIt(50, list)
	idle, _ := timeIt(n, list)
	report("folder listing, idle", idle)

	// phase asks for every backup and measures while they run.
	phase := func(name string, kib int) {
		set, err := e.app.Backup.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		set.PersonalKiB = kib
		if _, err := e.app.Backup.SetSchedule(ctx, set); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		finished = 0
		mu.Unlock()
		began := time.Now()
		for _, p := range all {
			if err := svc.RunNow(ctx, p.u.ID, p.id); err != nil {
				t.Fatal(err)
			}
		}
		eventually(t, "the first backup", time.Minute, func() bool { mu.Lock(); defer mu.Unlock(); return running > 0 || finished > 0 })
		ds, _ := timeIt(n, list)
		mu.Lock()
		during := running > 0 || finished < people
		mu.Unlock()
		report(name, ds)
		if !during {
			t.Logf("%s: every backup finished before the measurement did", name)
		}
		eventually(t, "every backup", 10*time.Minute, func() bool { mu.Lock(); defer mu.Unlock(); return finished >= people })
		t.Logf("%-44s %d backups, 128 MB, in %.1f s", name, people, time.Since(began).Seconds())
	}
	phase("folder listing, 200 backups at 4 MiB/s", 4096)
	// The same people again from nothing (a new place each: every file
	// is copied again), at the most the admins may set.
	for i, p := range all {
		if _, err := svc.Save(ctx, p.u, p.id, personal.PersonalBackupInput{Name: "Mine", Kind: "webdav", Enabled: true,
			Params: map[string]string{"url": "https://backup.example/b" + strconv.Itoa(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	phase("folder listing, 200 backups at 1 GiB/s", 1<<20)
	if most != 1 {
		t.Fatalf("%d backups ran at once; the cap is one", most)
	}
}
