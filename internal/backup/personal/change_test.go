package personal_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"hearth/internal/backup/personal"
	"hearth/internal/files"
	"hearth/internal/secretbox"
	"hearth/internal/storage"
	"hearth/internal/storage/external"
	"hearth/internal/storage/local"
)

// Backups changed while they run.

// done waits until a backup's last turn says every file is copied, and
// gives its report.
func (l *lane) done(u files.User) personal.Report {
	l.w.t.Helper()
	var rep personal.Report
	l.wait("the backup to say it is done", time.Minute, func() bool {
		list, err := l.svc[0].List(l.w.ctx, u.ID)
		if err != nil || len(list) != 1 {
			l.w.t.Fatalf("%+v %v", list, err)
		}
		rep = personal.Report{}
		return json.Unmarshal(list[0].LastReport, &rep) == nil && rep.Done
	})
	return rep
}

func (l *lane) written(n int) int {
	l.t.mu.Lock()
	defer l.t.mu.Unlock()
	return l.t.writes[n]
}

// at is a backup to stand-in n under a name.
func at(name string, n int) personal.PersonalBackupInput {
	return personal.PersonalBackupInput{Name: name, Kind: "webdav", Enabled: true,
		Params: map[string]string{"url": "https://backup.example/" + strconv.Itoa(n)}}
}

// TestTargetChangedWhileRunning: the owner gives a backup another storage
// during its first copy. All of the files go to the new one; a new name
// alone neither stops the run nor copies anything twice; a backup removed
// while it runs sends nothing more.
func TestTargetChangedWhileRunning(t *testing.T) {
	w := newWorld(t)
	l := newLane(w, time.Hour, map[int]time.Duration{})

	moved, id := l.person(0, 10, 1<<10)
	l.t.during[0] = func() {
		if _, err := l.svc[1].Save(w.ctx, moved, id, at("Mine", 100)); err != nil {
			t.Error(err)
		}
	}
	l.ask(moved, id)
	l.done(moved)
	if a, b := l.written(0), l.written(100); a != 1 || b != 10 {
		t.Errorf("%d files to the old storage and %d to the new, want 1 and 10", a, b)
	}

	named, id := l.person(1, 10, 1<<10)
	l.t.during[1] = func() {
		if _, err := l.svc[1].Save(w.ctx, named, id, at("Another name", 1)); err != nil {
			t.Error(err)
		}
	}
	l.ask(named, id)
	l.done(named)
	if n := l.written(1); n != 10 {
		t.Errorf("a new name: %d files written, want each of 10 once", n)
	}

	gone, id := l.person(2, 10, 1<<10)
	l.t.during[2] = func() {
		if err := l.svc[1].Delete(w.ctx, gone.ID, id); err != nil {
			t.Error(err)
		}
	}
	l.ask(gone, id)
	l.wait("the removed backup to end", time.Minute, func() bool {
		_, _, fin := l.t.snapshot()
		return countOf(fin, 2) == 1
	})
	if n := l.written(2); n != 1 {
		t.Errorf("a removed backup sent %d files, want the one it was at", n)
	}
}

// TestReconnected: a backup connected again at its provider, perhaps to
// another account, starts from nothing, and so does a run going on.
func TestReconnected(t *testing.T) {
	w := newWorld(t)
	l := newLane(w, time.Hour, map[int]time.Duration{})
	u, id := l.person(0, 10, 1<<10)
	l.t.during[0] = func() {
		if _, err := l.svc[1].SaveRefreshToken(w.ctx, u.ID, id, "another account"); err != nil {
			t.Error(err)
		}
	}
	l.ask(u, id)
	l.done(u)
	if n := l.written(0); n != 11 {
		t.Errorf("%d files written, want the one under way and then all 10", n)
	}
	if _, err := l.svc[1].SaveRefreshToken(w.ctx, u.ID, id, "a third"); err != nil {
		t.Fatal(err)
	}
	if rep, err := l.svc[0].Run(w.ctx, id, true); err != nil || rep.Written != 10 {
		t.Errorf("after reconnecting: %+v %v", rep, err)
	}
}

// capitals is a target to which names that differ only in capitals are one,
// as they are to OneDrive.
type capitals struct{ storage.Backend }

func (c capitals) Write(ctx context.Context, p string, r io.Reader, size int64) (storage.Info, error) {
	return c.Backend.Write(ctx, strings.ToLower(p), r, size)
}

func (c capitals) MakeDir(ctx context.Context, p string) error {
	return c.Backend.MakeDir(ctx, strings.ToLower(p))
}

func (c capitals) Remove(ctx context.Context, p string) error {
	return c.Backend.Remove(ctx, strings.ToLower(p))
}

// TestMirrorKeepsNewCapitals: a mirror to such a target keeps the copy of a
// file whose name changed only its capitals, and of one saved under a
// deleted one's name in other capitals.
func TestMirrorKeepsNewCapitals(t *testing.T) {
	w := newWorld(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := personal.New(personal.Deps{Pool: w.a.Pool, Box: box, Files: w.a.Files, Log: slog.Default(),
		Open: func(context.Context, external.Config, func(string, string) error) (storage.Backend, error) {
			return capitals{kept}, nil
		}})
	for _, p := range []string{"/docs/report.txt", "/docs/gone.txt", "/docs/old.txt"} {
		w.write(w.alice, p, []byte(p))
	}
	in := at("Mine", 0)
	in.Mirror = true
	b, err := svc.Save(w.ctx, w.alice, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if rep, err := svc.Run(w.ctx, b.ID, true); err != nil || !rep.Done {
			t.Fatalf("%+v %v", rep, err)
		}
	}
	run()
	if _, _, err := w.a.Files.Move(w.ctx, w.alice, "/docs/report.txt", "/docs/Report.txt", false, nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/docs/gone.txt", "/docs/old.txt"} {
		if err := w.a.Files.Delete(w.ctx, w.alice, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	w.write(w.alice, "/docs/Gone.txt", []byte("saved anew"))
	run()
	for _, p := range []string{"docs/report.txt", "docs/gone.txt"} {
		if _, err := kept.Stat(w.ctx, p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := kept.Stat(w.ctx, "docs/old.txt"); err == nil {
		t.Error("a deleted file's copy stays")
	}
}

// TestRenewedToken: a token the provider replaces while a target is open
// is stored beside the secrets as they are, and dropped when the
// connection was changed since.
func TestRenewedToken(t *testing.T) {
	w := newWorld(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var got map[string]string
	var renew func(name, value string) error
	atOnce := ""
	svc := personal.New(personal.Deps{Pool: w.a.Pool, Box: box, Files: w.a.Files, Log: slog.Default(),
		Open: func(_ context.Context, cfg external.Config, save func(string, string) error) (storage.Backend, error) {
			got, renew = maps.Clone(cfg.Secret), save
			if atOnce != "" {
				if err := save("refresh_token", atOnce); err != nil {
					return nil, err
				}
			}
			return local.New(dir)
		}})
	in := personal.PersonalBackupInput{Name: "Mine", Kind: "onedrive", Enabled: true, Params: map[string]string{"client_id": "hearth"}}
	in.Secret = map[string]string{"client_secret": "first"}
	b, err := svc.Save(w.ctx, w.alice, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	stored := func() map[string]string {
		t.Helper()
		if st, err := svc.Check(w.ctx, w.alice.ID, b.ID); err != nil || st != "ok" {
			t.Fatalf("check: %q %v", st, err)
		}
		return got
	}
	stored()
	for _, token := range []string{"one", "two"} {
		if err := renew("refresh_token", token); err != nil {
			t.Fatal(err)
		}
	}
	if s := stored(); !maps.Equal(s, map[string]string{"client_secret": "first", "refresh_token": "two"}) {
		t.Fatalf("after two renewals: %v", s)
	}
	late := renew
	in.Secret = map[string]string{"client_secret": "second", "refresh_token": "new"}
	if _, err := svc.Save(w.ctx, w.alice, b.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := late("refresh_token", "late"); err != nil {
		t.Fatal(err)
	}
	if s := stored(); !maps.Equal(s, map[string]string{"client_secret": "second", "refresh_token": "new"}) {
		t.Fatalf("a token of the connection before was stored: %v", s)
	}
	// A run whose own token is replaced goes on.
	w.write(w.alice, "/a.txt", []byte("a"))
	atOnce = "three"
	if rep, err := svc.Run(w.ctx, b.ID, true); err != nil || !rep.Done || rep.Written != 1 {
		t.Fatalf("a run with a renewed token: %+v %v", rep, err)
	}
}

// TestFileGrowsWhileItWaits: a file written again after the run listed it
// is copied with the size it has by then.
func TestFileGrowsWhileItWaits(t *testing.T) {
	w := newWorld(t)
	l := newLane(w, time.Hour, map[int]time.Duration{})
	u, id := l.person(0, 2, 1<<10)
	l.t.during[0] = func() { w.write(u, "/d/f1.bin", make([]byte, 5000)) }
	rep, err := l.svc[0].Run(w.ctx, id, true)
	if err != nil || rep.Failed != 0 || rep.Written != 2 || rep.Bytes != 1<<10+5000 {
		t.Fatalf("%+v %v", rep, err)
	}
}

// TestEncryptionEndsWithARefusedFile: a target that refuses files before
// reading them leaves no encryption waiting to be read.
func TestEncryptionEndsWithARefusedFile(t *testing.T) {
	w := newWorld(t)
	l := newLane(w, time.Hour, map[int]time.Duration{})
	u, id := l.person(0, 20, 1<<10)
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	in := at("Mine", 0)
	in.AgeRecipient = key.Recipient().String()
	if _, err := l.svc[0].Save(w.ctx, u, id, in); err != nil {
		t.Fatal(err)
	}
	l.t.down[0] = true
	rep, err := l.svc[0].Run(w.ctx, id, true)
	if err != nil || rep.Failed != 20 {
		t.Fatalf("%+v %v", rep, err)
	}
	waiting := func() int {
		buf := make([]byte, 8<<20)
		return strings.Count(string(buf[:runtime.Stack(buf, true)]), "filippo.io/age.Encrypt(")
	}
	for end := time.Now().Add(5 * time.Second); waiting() > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d encryptions still wait", waiting())
		}
	}
}

// TestDisabledAccount: a run that was queued before its owner's account
// was disabled sends nothing.
func TestDisabledAccount(t *testing.T) {
	w := newWorld(t)
	l := newLane(w, time.Hour, map[int]time.Duration{})
	u, id := l.person(0, 2, 1<<10)
	if _, err := w.a.Pool.Exec(w.ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if rep, err := l.svc[0].Run(w.ctx, id, true); err == nil || rep.Written != 0 || l.written(0) != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
}
