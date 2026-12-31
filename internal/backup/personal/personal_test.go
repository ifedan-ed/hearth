package personal_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/backup/personal"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/shares"
	"hearth/internal/storage"
	"hearth/internal/storage/external"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

type world struct {
	t     *testing.T
	ctx   context.Context
	a     *app.App
	alice files.User
	bob   files.User
}

// newWorld opens Hearth for a test. Targets may be on this machine (the
// throwaway servers are) unless guarded.
func newWorld(t *testing.T, guarded ...bool) *world {
	t.Helper()
	testenv.Postgres(t)
	testenv.Valkey(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	u, _ := url.Parse("http://localhost:1")
	cfg := &config.Config{PublicURL: u, DatabaseURL: os.Getenv("TEST_DATABASE_URL"), DatabaseMaxConns: 10,
		ValkeyURL: os.Getenv("TEST_VALKEY_URL"), MasterKey: key, LogLevel: "error",
		Storage:  config.Storage{Kind: "local", Dir: t.TempDir()},
		Files:    config.Files{OwnStorageAllowPrivate: len(guarded) == 0, SyncGoneDays: 90, SyncHashRate: 16 << 20, SyncIdleDays: 180, MaxVersions: 50, TrashDays: 30, SyncRestoreGuard: config.RestoreGuardFolder, SyncLineageDir: t.TempDir()},
		Sessions: config.Sessions{Idle: time.Hour, Max: 24 * time.Hour, Confirm: 30 * time.Minute, AppIdle: time.Hour},
		Signin:   config.Signin{PerNetwork: 30, Window: 15 * time.Minute, HashesAtOnce: 4},
		Jobs:     config.Jobs{TimeZone: time.UTC}}
	a, err := app.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	w := &world{t: t, ctx: context.Background(), a: a}
	w.alice, w.bob = w.user("alice"), w.user("bob")
	return w
}

func (w *world) user(name string) files.User {
	u, err := w.a.Users.Create(w.ctx, audit.Actor{Name: "test"}, users.NewUser{Username: name, Password: "correct horse battery"})
	if err != nil {
		w.t.Fatal(err)
	}
	return files.User{ID: u.ID, Username: u.Username}
}

func (w *world) write(u files.User, p string, b []byte) {
	w.t.Helper()
	if dir := filepath.Dir(p); dir != "/" {
		_, _ = w.a.Files.Mkdir(w.ctx, u, dir)
	}
	if _, _, err := w.a.Files.Write(w.ctx, u, p, bytes.NewReader(b), int64(len(b)), files.WriteOptions{}); err != nil {
		w.t.Fatal(err)
	}
}

// targets are the throwaway servers there are: SFTP, WebDAV, S3 (Silo).
func targets(t *testing.T) map[string]personal.PersonalBackupInput {
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	out := map[string]personal.PersonalBackupInput{}
	if addr := os.Getenv("TEST_SFTP_ADDR"); addr != "" {
		host, port, _ := strings.Cut(addr, ":")
		out["sftp"] = personal.PersonalBackupInput{Kind: "sftp", Params: map[string]string{"host": host, "port": port,
			"root": os.Getenv("TEST_SFTP_ROOT"), "username": os.Getenv("TEST_SFTP_USER"), "host_key": os.Getenv("TEST_SFTP_HOSTKEY")},
			Secret: map[string]string{"password": os.Getenv("TEST_SFTP_PASSWORD")}}
	}
	if u := os.Getenv("TEST_WEBDAV_URL"); u != "" {
		out["webdav"] = personal.PersonalBackupInput{Kind: "webdav", Params: map[string]string{"url": u, "username": os.Getenv("TEST_WEBDAV_USER")},
			Secret: map[string]string{"password": os.Getenv("TEST_WEBDAV_PASSWORD")}}
	}
	if ep := os.Getenv("TEST_S3_ENDPOINT"); ep != "" {
		bucket := "personal-" + stamp
		c, err := minio.New(ep, &minio.Options{Creds: credentials.NewStaticV4(os.Getenv("TEST_S3_ACCESS_KEY"), os.Getenv("TEST_S3_SECRET_KEY"), "")})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.MakeBucket(context.Background(), bucket, minio.MakeBucketOptions{}); err != nil {
			t.Fatal(err)
		}
		out["s3"] = personal.PersonalBackupInput{Kind: "s3", Params: map[string]string{"endpoint": ep, "bucket": bucket,
			"access_key": os.Getenv("TEST_S3_ACCESS_KEY"), "use_ssl": "false"}, Secret: map[string]string{"secret_key": os.Getenv("TEST_S3_SECRET_KEY")}}
	}
	if len(out) == 0 {
		t.Skip("no SFTP, WebDAV or S3 test server (TEST_SFTP_ADDR, TEST_WEBDAV_URL, TEST_S3_ENDPOINT)")
	}
	return out
}

// within gives every target its own folder, so runs do not meet.
func within(in personal.PersonalBackupInput, folder string) personal.PersonalBackupInput {
	p := map[string]string{}
	for k, v := range in.Params {
		p[k] = v
	}
	switch in.Kind {
	case "sftp":
		p["root"] = strings.Trim(p["root"]+"/"+folder, "/")
	case "webdav":
		p["url"] = strings.TrimRight(p["url"], "/") + "/" + folder
	case "s3":
		p["prefix"] = folder
	}
	in.Params = p
	return in
}

// open opens a target as the person would, to look at what is there.
func open(t *testing.T, in personal.PersonalBackupInput) storage.Backend {
	t.Helper()
	b, err := external.Open(context.Background(), external.Config{Kind: in.Kind, Params: in.Params, Secret: in.Secret}, external.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readAt(t *testing.T, b storage.Backend, p string) []byte {
	t.Helper()
	rc, err := b.Read(context.Background(), p, 0, -1)
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	defer rc.Close()
	out, _ := io.ReadAll(rc)
	return out
}

func mkdirTarget(t *testing.T, in personal.PersonalBackupInput, folder string) {
	t.Helper()
	parent := in
	b := open(t, parent)
	if err := b.MakeDir(context.Background(), folder); err != nil {
		t.Fatal(err)
	}
}

// TestPlainAndEncrypted: to each target, the person's files land as plain
// readable copies, laid out as in Hearth; a second run writes nothing; a
// change writes one file; with an age key every file is a .age file the
// age tool opens.
func TestPlainAndEncrypted(t *testing.T) {
	w := newWorld(t)
	big := make([]byte, 600<<10)
	_, _ = rand.Read(big)
	w.write(w.alice, "/Docs/a.txt", []byte("alpha"))
	w.write(w.alice, "/Docs/sub/big.bin", big)
	w.write(w.alice, "/top.md", []byte("# top"))
	id, _ := age.GenerateX25519Identity()
	idFile := filepath.Join(t.TempDir(), "id.txt")
	_ = os.WriteFile(idFile, []byte(id.String()+"\n"), 0o600)
	for name, base := range targets(t) {
		t.Run(name, func(t *testing.T) {
			folder := "pb" + strconv.FormatInt(time.Now().UnixNano(), 36)
			mkdirTarget(t, base, folder)
			in := within(base, folder)
			in.Name, in.Enabled = "Mine", true
			b, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, in)
			if err != nil {
				t.Fatal(err)
			}
			if st, err := w.a.PersonalBackup.Check(w.ctx, w.alice.ID, b.ID); err != nil || st != "ok" {
				t.Fatalf("check: %q %v", st, err)
			}
			rep, err := w.a.PersonalBackup.Run(w.ctx, b.ID, true)
			if err != nil || !rep.Done || rep.Written != 3 {
				t.Fatalf("first run: %+v %v", rep, err)
			}
			tb := open(t, in)
			if string(readAt(t, tb, "Docs/a.txt")) != "alpha" || !bytes.Equal(readAt(t, tb, "Docs/sub/big.bin"), big) {
				t.Fatal("copies differ")
			}
			rep, _ = w.a.PersonalBackup.Run(w.ctx, b.ID, true)
			if rep.Written != 0 || rep.Unchanged != 3 {
				t.Fatalf("second run wrote again: %+v", rep)
			}
			w.write(w.alice, "/top.md", []byte("# top, changed"))
			rep, _ = w.a.PersonalBackup.Run(w.ctx, b.ID, true)
			if rep.Written != 1 || string(readAt(t, tb, "top.md")) != "# top, changed" {
				t.Fatalf("after a change: %+v", rep)
			}

			// Encrypted: the same backup with an age key starts again.
			in.AgeRecipient = id.Recipient().String()
			if _, err := w.a.PersonalBackup.Save(w.ctx, w.alice, b.ID, in); err != nil {
				t.Fatal(err)
			}
			rep, err = w.a.PersonalBackup.Run(w.ctx, b.ID, true)
			if err != nil || rep.Written != 3 {
				t.Fatalf("encrypted run: %+v %v", rep, err)
			}
			sealed := readAt(t, tb, "Docs/sub/big.bin.age")
			if bytes.Contains(sealed, big[:64]) {
				t.Fatal("the .age file holds plain bytes")
			}
			got := ageDecrypt(t, idFile, sealed)
			if !bytes.Equal(got, big) {
				t.Fatal("the age tool did not give the file back")
			}
		})
	}
}

// ageDecrypt opens bytes with the age program (the person's own tool),
// or with the library when the program is not installed.
func ageDecrypt(t *testing.T, idFile string, sealed []byte) []byte {
	t.Helper()
	if bin, err := exec.LookPath("age"); err == nil {
		cmd := exec.Command(bin, "-d", "-i", idFile)
		cmd.Stdin = bytes.NewReader(sealed)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("age -d: %v", err)
		}
		return out
	}
	t.Log("the age program is not installed: opened with the library")
	f, _ := os.Open(idFile)
	defer f.Close()
	ids, _ := age.ParseIdentities(f)
	r, err := age.Decrypt(bytes.NewReader(sealed), ids...)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(r)
	return out
}

// TestResumeMirrorAndHours: a run stopped half way goes on where it
// stopped; outside the hours a scheduled run stops at once; a mirror
// removes the copy of a deleted file and a renamed file's old copy.
func TestResumeMirrorAndHours(t *testing.T) {
	w := newWorld(t)
	tg := targets(t)
	var base personal.PersonalBackupInput
	for _, v := range tg {
		base = v
		break
	}
	for i := range 6 {
		b := make([]byte, 200<<10)
		_, _ = rand.Read(b)
		w.write(w.alice, "/F/f"+strconv.Itoa(i)+".bin", b)
	}
	folder := "pr" + strconv.FormatInt(time.Now().UnixNano(), 36)
	mkdirTarget(t, base, folder)
	in := within(base, folder)
	in.Name, in.Enabled, in.Mirror = "Resume", true, true
	b, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	// The admins' bandwidth at its least (64 KiB/s): 1.2 MB take ~18 s,
	// so a run stopped after 4 s has written only some.
	set, _ := w.a.Backup.Settings(w.ctx)
	set.PersonalKiB = 64
	set.PersonalHours = "00:00-23:59"
	if _, err := w.a.Backup.SetSchedule(w.ctx, set); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(w.ctx, 4*time.Second)
	rep, err := w.a.PersonalBackup.Run(ctx, b.ID, true)
	cancel()
	if err != nil || rep.Done || rep.Written == 0 || rep.Written >= 6 {
		t.Fatalf("the stopped run: %+v %v", rep, err)
	}
	first := rep.Written
	set.PersonalKiB = 1 << 20
	_, _ = w.a.Backup.SetSchedule(w.ctx, set)
	rep, err = w.a.PersonalBackup.Run(w.ctx, b.ID, true)
	if err != nil || !rep.Done || rep.Written != 6-first || rep.Unchanged != first {
		t.Fatalf("the resumed run: %+v %v (first wrote %d)", rep, err, first)
	}
	tb := open(t, in)
	// Mirror: a deleted file's copy goes; a renamed file is written at its
	// new name and its old copy goes.
	if err := w.a.Files.Delete(w.ctx, w.alice, "/F/f0.bin", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.a.Files.Move(w.ctx, w.alice, "/F/f1.bin", "/F/renamed.bin", false, nil); err != nil {
		t.Fatal(err)
	}
	rep, err = w.a.PersonalBackup.Run(w.ctx, b.ID, true)
	if err != nil || rep.Removed != 2 || rep.Written != 1 {
		t.Fatalf("mirror run: %+v %v", rep, err)
	}
	for _, gone := range []string{"F/f0.bin", "F/f1.bin"} {
		if _, err := tb.Stat(w.ctx, gone); err == nil {
			t.Fatalf("%s still at the target", gone)
		}
	}
	if _, err := tb.Stat(w.ctx, "F/renamed.bin"); err != nil {
		t.Fatal("the renamed file is not at the target")
	}
	// Outside the hours a scheduled run stops before the first file.
	w.write(w.alice, "/F/new.txt", []byte("new"))
	h := (time.Now().UTC().Hour() + 2) % 24
	set.PersonalHours = pad(h) + ":00-" + pad((h+1)%24) + ":00"
	_, _ = w.a.Backup.SetSchedule(w.ctx, set)
	rep, err = w.a.PersonalBackup.Run(w.ctx, b.ID, false)
	if err != nil || rep.Done || rep.Written != 0 {
		t.Fatalf("outside the hours: %+v %v", rep, err)
	}
}

// TestMirrorKeepsReplacedNames: a mirror's copy under a name another file
// has by now stays: a file deleted and saved anew, one moved to a name that
// another left; and a chosen folder that was renamed loses no copy.
func TestMirrorKeepsReplacedNames(t *testing.T) {
	w := newWorld(t)
	var base personal.PersonalBackupInput
	for _, v := range targets(t) {
		base = v
		break
	}
	folder := "pm" + strconv.FormatInt(time.Now().UnixNano(), 36)
	mkdirTarget(t, base, folder)
	in := within(base, folder)
	in.Name, in.Enabled, in.Mirror, in.Folders = "Mirror", true, true, []string{"/F"}
	for _, n := range []string{"anew", "x", "y"} {
		w.write(w.alice, "/F/"+n+".txt", []byte(n))
	}
	b, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	run := func() personal.Report {
		t.Helper()
		rep, err := w.a.PersonalBackup.Run(w.ctx, b.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	run()
	if err := w.a.Files.Delete(w.ctx, w.alice, "/F/anew.txt", nil); err != nil {
		t.Fatal(err)
	}
	w.write(w.alice, "/F/anew.txt", []byte("saved anew"))
	for _, m := range [][2]string{{"y", "z"}, {"x", "y"}} {
		if _, _, err := w.a.Files.Move(w.ctx, w.alice, "/F/"+m[0]+".txt", "/F/"+m[1]+".txt", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	run()
	tb := open(t, in)
	check := func(when string) {
		t.Helper()
		for n, want := range map[string]string{"anew": "saved anew", "y": "x", "z": "y"} {
			if _, err := tb.Stat(w.ctx, "F/"+n+".txt"); err != nil {
				t.Errorf("%s: %s.txt is not at the target: %v", when, n, err)
			} else if got := string(readAt(t, tb, "F/"+n+".txt")); got != want {
				t.Errorf("%s: %s.txt at the target is %q, want %q", when, n, got, want)
			}
		}
	}
	check("after names changed hands")
	if _, err := tb.Stat(w.ctx, "F/x.txt"); err == nil {
		t.Error("the moved file's old copy is still at the target")
	}
	if _, _, err := w.a.Files.Move(w.ctx, w.alice, "/F", "/G", false, nil); err != nil {
		t.Fatal(err)
	}
	if rep := run(); rep.Done || rep.Failed == 0 {
		t.Fatalf("a chosen folder that is gone was not said: %+v", rep)
	}
	check("after the folder was renamed")
}

func pad(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// TestPermissionsAndSecrets: a folder shared by someone else, or not
// there, is refused; another person's backup is never found; the
// target's password is sealed (not in the row) and bound to its row; a
// target that keeps failing tells the person at the third failure.
//
// A new share sits under Shared until its recipient adds it to their
// files (Add to My files); only then does it have a path in their tree
// to choose, and it is still refused there, since it is the sharer's.
func TestPermissionsAndSecrets(t *testing.T) {
	w := newWorld(t)
	w.write(w.bob, "/Shared/b.txt", []byte("bob's"))
	sh, err := w.a.Shares.Create(w.ctx, w.bob, shares.Request{Path: "/Shared", Type: "user", WithID: w.alice.ID})
	if err != nil {
		t.Fatal(err)
	}
	placed, err := w.a.Files.PlaceShare(w.ctx, w.alice, sh.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.write(w.alice, "/Mine/a.txt", []byte("a"))
	in := personal.PersonalBackupInput{Name: "x", Kind: "webdav", Enabled: true, Params: map[string]string{"url": "http://127.0.0.1:1/dav"},
		Secret: map[string]string{"password": "s3cret-pass-word"}, Folders: []string{placed.Path}}
	if _, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, in); err == nil || !strings.Contains(err.Error(), "own files") {
		t.Fatalf("a shared folder: %v", err)
	}
	in.Folders = []string{"/Nope"}
	if _, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, in); err == nil {
		t.Fatal("a missing folder was accepted")
	}
	in.Kind = "local"
	in.Folders = []string{"/Mine"}
	if _, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, in); err == nil {
		t.Fatal("a server folder was accepted as a person's target")
	}
	in.Kind = "webdav"
	b, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.a.PersonalBackup.Check(w.ctx, w.bob.ID, b.ID); err == nil {
		t.Fatal("bob reached alice's backup")
	}
	if err := w.a.PersonalBackup.Delete(w.ctx, w.bob.ID, b.ID); err == nil {
		t.Fatal("bob deleted alice's backup")
	}
	if list, _ := w.a.PersonalBackup.List(w.ctx, w.bob.ID); len(list) != 0 {
		t.Fatal("bob lists alice's backup")
	}
	row, err := store.New(w.a.Pool).PersonalBackup(w.ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(row.SecretSealed, []byte("s3cret-pass-word")) || bytes.Contains(row.Params, []byte("s3cret")) {
		t.Fatal("the password is stored in the clear")
	}
	// Sealed to its own row: copied onto another, it does not open.
	b2, _ := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, personal.PersonalBackupInput{Name: "y", Kind: "webdav", Enabled: true,
		Params: map[string]string{"url": "http://127.0.0.1:1/other"}})
	if _, err := w.a.Pool.Exec(w.ctx, `UPDATE personal_backups SET secret_sealed = $1 WHERE id = $2`, row.SecretSealed, b2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.a.PersonalBackup.List(w.ctx, w.alice.ID); err == nil {
		t.Fatal("a sealed secret opened on another row")
	}
	_, _ = w.a.Pool.Exec(w.ctx, `DELETE FROM personal_backups WHERE id = $1`, b2.ID)
	// The target (nothing listens there) fails three times: one
	// notification, at the third.
	for range 3 {
		if _, err := w.a.PersonalBackup.Run(w.ctx, b.ID, true); err == nil {
			t.Fatal("a run to nowhere succeeded")
		}
	}
	_, _ = w.a.PersonalBackup.Run(w.ctx, b.ID, true)
	var told int
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND subject LIKE 'Your backup x has failed%'`, w.alice.ID).Scan(&told)
	if told != 1 {
		t.Fatalf("told %d times", told)
	}
}

// TestTargetsReachOnlyTheInternet: a backup target naming an address
// inside the server's network (here: this machine) is never connected
// to, and its check says why.
func TestTargetsReachOnlyTheInternet(t *testing.T) {
	w := newWorld(t, true)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepted atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			c.Close()
		}
	}()
	w.write(w.alice, "/Mine/a.txt", []byte("a"))
	b, err := w.a.PersonalBackup.Save(w.ctx, w.alice, 0, personal.PersonalBackupInput{Name: "inside", Kind: "webdav", Enabled: true,
		Params: map[string]string{"url": "http://" + ln.Addr().String() + "/dav"}, Folders: []string{"/Mine"}})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := w.a.PersonalBackup.Check(w.ctx, w.alice.ID, b.ID); err != nil || st != external.NotOnInternet {
		t.Fatalf("check: %q %v", st, err)
	}
	if n := accepted.Load(); n != 0 {
		t.Fatalf("%d connections reached this machine", n)
	}
}
