package backup_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/backup"
	"hearth/internal/backup/dbcopy"
	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/kv"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// world is a whole Hearth (internal/app's wiring) on the throwaway
// services, with a backup set up to a folder.
type world struct {
	t        *testing.T
	ctx      context.Context
	a        *app.App
	cfg      *config.Config
	repo     string
	identity *age.X25519Identity
	alice    files.User
	bob      files.User
	// written is every file the test wrote, by person and path, with its
	// contents.
	written map[string][]byte
}

func needRestic(t *testing.T) string {
	t.Helper()
	b := os.Getenv("TEST_RESTIC")
	if b == "" {
		t.Skip("TEST_RESTIC not set (scripts/fetch-restic.sh; scripts/test.sh sets it)")
	}
	return b
}

func newWorld(t *testing.T, change ...func(*config.Config)) *world {
	t.Helper()
	bin := needRestic(t)
	testenv.Postgres(t)
	testenv.Valkey(t)
	ctx := context.Background()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	root := t.TempDir()
	vw := filepath.Join(root, "vaultwarden")
	mustWrite(t, filepath.Join(vw, "db.sqlite3"), append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{7}, 4096)...))
	mustWrite(t, filepath.Join(vw, "rsa_key.pem"), []byte("-----BEGIN PRIVATE KEY-----"))
	mustWrite(t, filepath.Join(vw, "attachments", "abc", "file"), []byte("an attachment"))
	cfg := &config.Config{
		PublicURL: mustURL("http://localhost:1"), DatabaseURL: os.Getenv("TEST_DATABASE_URL"), DatabaseMaxConns: 10,
		ValkeyURL: os.Getenv("TEST_VALKEY_URL"), MasterKey: key, LogLevel: "error",
		Storage:  config.Storage{Kind: "local", Dir: filepath.Join(root, "store")},
		Files:    config.Files{SyncGoneDays: 90, SyncHashRate: 16 << 20, SyncIdleDays: 180, MaxVersions: 50, TrashDays: 30, SyncRestoreGuard: config.RestoreGuardFolder, SyncLineageDir: t.TempDir()},
		Sessions: config.Sessions{Idle: time.Hour, Max: 24 * time.Hour, Confirm: 30 * time.Minute, AppIdle: time.Hour},
		Signin:   config.Signin{PerNetwork: 30, Window: 15 * time.Minute, HashesAtOnce: 4},
		Jobs:     config.Jobs{TimeZone: time.UTC},
		Backup: config.Backup{Restic: bin, WorkDir: filepath.Join(root, "work"), LocalRoots: []string{filepath.Join(root, "targets")},
			VaultwardenDir: vw, Threads: 2},
	}
	for _, c := range change {
		c(cfg)
	}
	a, err := app.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, ctx: ctx, a: a, cfg: cfg, repo: filepath.Join(root, "targets", "hearth"), identity: id, written: map[string][]byte{}}
	w.alice = w.user("alice", true)
	w.bob = w.user("bob", false)
	w.place(folder("Main", w.repo))
	set, err := a.Backup.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.KeyRecipient = id.Recipient().String()
	if _, err := a.Backup.SetSchedule(ctx, set); err != nil {
		t.Fatal(err)
	}
	return w
}

// folder is a place in a folder.
func folder(name, path string) backup.PlaceChange {
	return backup.PlaceChange{Name: name, Kind: "local", Params: map[string]string{"path": path}}
}

// place adds a place and gives its id.
func (w *world) place(in backup.PlaceChange) int64 {
	w.t.Helper()
	if err := w.a.Backup.SavePlace(w.ctx, 0, in); err != nil {
		w.t.Fatal(err)
	}
	list := w.places()
	return list[len(list)-1].ID
}

func (w *world) places() []backup.BackupPlace {
	w.t.Helper()
	st, err := w.a.Backup.Status(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	return st.Places
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

func mustWrite(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w *world) user(name string, admin bool) files.User {
	w.t.Helper()
	u, err := w.a.Users.Create(w.ctx, audit.Actor{Name: "test"}, users.NewUser{Username: name, Password: "correct horse battery", IsAdmin: admin})
	if err != nil {
		w.t.Fatal(err)
	}
	return files.User{ID: u.ID, Username: u.Username}
}

func (w *world) mkdir(u files.User, p string) {
	w.t.Helper()
	if _, err := w.a.Files.Mkdir(w.ctx, u, p); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) write(u files.User, p string, b []byte) {
	w.t.Helper()
	if _, _, err := w.a.Files.Write(w.ctx, u, p, bytes.NewReader(b), int64(len(b)), files.WriteOptions{}); err != nil {
		w.t.Fatal(err)
	}
	w.written[u.Username+":"+p] = b
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// fill writes plain, nested, large, versioned and encrypted-at-rest files.
func (w *world) fill() {
	w.mkdir(w.alice, "/Docs")
	w.mkdir(w.alice, "/Docs/sub")
	w.write(w.alice, "/Docs/a.txt", []byte("alice's first"))
	w.write(w.alice, "/Docs/a.txt", []byte("alice's second, a version over the first"))
	w.write(w.alice, "/Docs/sub/b.bin", random(3<<20))
	w.write(w.alice, "/Docs/sub/ünïcode name.md", []byte("# ẹ́ علي"))
	w.mkdir(w.alice, "/Private")
	if _, err := w.a.Files.SetEncryption(w.ctx, w.alice, "/Private", "rest", nil); err != nil {
		w.t.Fatal(err)
	}
	w.write(w.alice, "/Private/secret.txt", []byte("sealed at rest"))
	w.mkdir(w.bob, "/Photos")
	w.write(w.bob, "/Photos/p1.jpg", random(200<<10))
	w.write(w.bob, "/notes.txt", []byte("bob's notes"))
}

// read gives a file's contents through Hearth.
func read(t *testing.T, a *app.App, u files.User, p string) []byte {
	t.Helper()
	rc, _, err := a.Files.Read(context.Background(), u, p, 0, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", u.Username, p, err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return b
}

// tree hashes every file under dir (paths relative), leaving out the
// backup's excluded folders.
func tree(t *testing.T, dir string, skip []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		for _, s := range skip {
			if rel == s || strings.HasPrefix(rel, s+"/") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if strings.HasPrefix(d.Name(), ".hearth-tmp-") || d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		h := sha256.Sum256(b)
		out[rel] = hex.EncodeToString(h[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestWholeServer: a backup restored whole into a new database, file
// store, Valkey and Vaultwarden folder has every table's rows and every
// file's bytes, the master key comes back from its copy with the admin's
// age identity, and a Hearth started on it reads every file, those
// encrypted at rest included.
func TestWholeServer(t *testing.T) {
	w := newWorld(t)
	w.fill()
	// A session in Valkey, which the restore must keep.
	kvc := w.a.KV
	if err := kvc.Do(w.ctx, kvc.B().Set().Key("hearth:test-session").Value("s").Ex(time.Hour).Build()).Error(); err != nil {
		t.Fatal(err)
	}
	// A day anchor of the audit log's chain, which the run copies into
	// the keys repository.
	if _, err := w.a.Pool.Exec(w.ctx, `INSERT INTO audit_anchors (day, seq, hash) VALUES (current_date - 1, 7, sha256('x'))`); err != nil {
		t.Fatal(err)
	}
	rep, err := w.a.Backup.Run(w.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	at := rep.Places[0]
	for _, p := range at.Parts {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "database,valkey,vaultwarden,files" || !at.KeyCopy || at.Anchors != 1 {
		t.Fatalf("parts %v, key copy %v, anchors %d", names, at.KeyCopy, at.Anchors)
	}
	srcRows, err := dbcopy.Count(w.ctx, w.a.Pool)
	if err != nil {
		t.Fatal(err)
	}
	kit, err := w.a.Backup.Kit(w.ctx)
	if err != nil {
		t.Fatal(err)
	}

	// The new server: nothing but the kit and the admin's identity.
	var kitJSON bytes.Buffer
	_ = jsonEncode(&kitJSON, kit)
	fromKit, err := backup.ReadKit(&kitJSON)
	if err != nil {
		t.Fatal(err)
	}
	kit2, err := fromKit.Place("")
	if err != nil {
		t.Fatal(err)
	}
	restorer := backup.New(backup.Deps{Config: w.cfg.Backup})
	anchors, err := restorer.RestoreAnchors(w.ctx, kit2, "latest")
	if err != nil || len(anchors) != 1 || anchors[0].Seq != 7 || len(anchors[0].Hash) != 64 {
		t.Fatalf("the anchors' copy: %+v %v", anchors, err)
	}
	keyHex, err := restorer.RestoreKey(w.ctx, kit2, "latest", strings.NewReader(w.identity.String()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(keyHex)) != hex.EncodeToString(w.cfg.MasterKey) {
		t.Fatal("the master key's copy is not the master key")
	}
	other, _ := age.GenerateX25519Identity()
	if _, err := restorer.RestoreKey(w.ctx, kit2, "latest", strings.NewReader(other.String())); err == nil {
		t.Fatal("the key copy opened with another identity")
	}
	pool2, url2 := testenv.FreshDatabase(t)
	kvURL := strings.TrimSuffix(w.cfg.ValkeyURL, "/0") + "/1"
	kv2, err := kv.Open(w.ctx, kvURL)
	if err != nil {
		t.Fatal(err)
	}
	defer kv2.Close()
	_ = kv2.Do(w.ctx, kv2.B().Flushdb().Build()).Error()
	root2 := t.TempDir()
	dirs := map[string]string{"files": filepath.Join(root2, "store"), "vaultwarden": filepath.Join(root2, "vaultwarden")}
	app.DeclareBackupParts(restorer, w.cfg, nil, nil)
	srep, err := restorer.RestoreServer(w.ctx, kit2, "", backup.Destination{Pool: pool2, Valkey: kv2, Dirs: dirs}, nil, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if srep.Run != rep.Run || len(srep.Parts) != 4 {
		t.Fatalf("restored %s with %d parts", srep.Run, len(srep.Parts))
	}

	// Rows: every table as the backup's manifest counted it (the source
	// has gained the run's own record since).
	got, err := dbcopy.Count(w.ctx, pool2)
	if err != nil {
		t.Fatal(err)
	}
	for table, n := range srcRows {
		if table == "public.backup_runs" || table == "public.jobs" {
			continue
		}
		if got[table] != n {
			t.Errorf("%s: %d rows, %d in the source", table, got[table], n)
		}
	}
	// Files: every byte, with the excluded folders left out.
	want := tree(t, w.cfg.Storage.Dir, files.BackupExclude)
	have := tree(t, dirs["files"], nil)
	if len(want) == 0 || len(want) != len(have) {
		t.Fatalf("files: %d restored, %d in the source", len(have), len(want))
	}
	for p, h := range want {
		if have[p] != h {
			t.Errorf("%s differs after the restore", p)
		}
	}
	if vwHave := tree(t, dirs["vaultwarden"], nil); len(vwHave) != 3 {
		t.Fatalf("vaultwarden: %v", vwHave)
	}
	if v, _ := kv2.Do(w.ctx, kv2.B().Get().Key("hearth:test-session").Build()).ToString(); v != "s" {
		t.Fatalf("the session did not come back: %q", v)
	}

	// A Hearth on what was restored, with the restored master key.
	key2, _ := hex.DecodeString(strings.TrimSpace(string(keyHex)))
	cfg2 := *w.cfg
	cfg2.DatabaseURL, cfg2.MasterKey = url2, key2
	cfg2.Storage = config.Storage{Kind: "local", Dir: dirs["files"]}
	cfg2.ValkeyURL = kvURL
	a2, err := app.Open(w.ctx, &cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	for k, b := range w.written {
		name, p, _ := strings.Cut(k, ":")
		u := w.alice
		if name == "bob" {
			u = w.bob
		}
		if !bytes.Equal(read(t, a2, u, p), b) {
			t.Errorf("%s %s reads differently on the restored server", name, p)
		}
	}
	if err := a2.Feed.NewEpoch(w.ctx); err != nil {
		t.Fatal(err)
	}
}

func jsonEncode(w io.Writer, v any) error { return json.NewEncoder(w).Encode(v) }

// TestRestorePersonAndFolder: one person's files, and one folder, come
// back into a new "Restored" folder beside what is there now, never over
// it; files encrypted at rest come back readable; a folder encrypted end
// to end is left out.
func TestRestorePersonAndFolder(t *testing.T) {
	w := newWorld(t)
	w.fill()
	if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
		t.Fatal(err)
	}
	// After the backup: bob loses his photos and changes his notes.
	if err := w.a.Files.Delete(w.ctx, w.bob, "/Photos", nil); err != nil {
		t.Fatal(err)
	}
	w.write(w.bob, "/notes.txt", []byte("bob's newer notes"))

	rep, err := w.a.Backup.RestorePieces(w.ctx, &w.alice.ID, backup.RestoreAsk{Storage: homeKey(w.bob), Into: w.bob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files != 2 || !strings.HasPrefix(rep.Folder, "/Restored ") {
		t.Fatalf("restored %d files into %q: %+v", rep.Files, rep.Folder, rep)
	}
	// Bob is told, with a link that opens the folder in Files.
	var link string
	if err := w.a.Pool.QueryRow(w.ctx, `SELECT link FROM notifications WHERE user_id = $1 AND subject LIKE 'Files restored into %'`, w.bob.ID).Scan(&link); err != nil || link != files.WebLink(rep.Folder) || !strings.HasPrefix(link, "/files/all/Restored%20") {
		t.Fatalf("the link to the restored folder: %q, %v", link, err)
	}
	if got := read(t, w.a, w.bob, rep.Folder+"/notes.txt"); string(got) != "bob's notes" {
		t.Fatalf("restored notes: %q", got)
	}
	if !bytes.Equal(read(t, w.a, w.bob, rep.Folder+"/Photos/p1.jpg"), w.written["bob:/Photos/p1.jpg"]) {
		t.Fatal("the restored photo differs")
	}
	if got := read(t, w.a, w.bob, "/notes.txt"); string(got) != "bob's newer notes" {
		t.Fatalf("the restore wrote over the current notes: %q", got)
	}

	// One folder of alice's, encrypted at rest, into her own files.
	rep, err = w.a.Backup.RestorePieces(w.ctx, nil, backup.RestoreAsk{Storage: homeKey(w.alice), Path: "Private", Into: w.alice.ID})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files != 1 || string(read(t, w.a, w.alice, rep.Folder+"/secret.txt")) != "sealed at rest" {
		t.Fatalf("the encrypted folder: %+v", rep)
	}
	// The same again gets a name of its own.
	rep2, err := w.a.Backup.RestorePieces(w.ctx, nil, backup.RestoreAsk{Storage: homeKey(w.alice), Path: "Private", Into: w.alice.ID})
	if err != nil || rep2.Folder == rep.Folder {
		t.Fatalf("a second restore: %q after %q, %v", rep2.Folder, rep.Folder, err)
	}
	// Browsing the run shows the folder's contents, folders first.
	list, err := w.a.Backup.Browse(w.ctx, 0, "", homeKey(w.alice), "Docs")
	if err != nil || len(list) != 2 || list[0].Name != "sub" || !list[0].IsDir || list[1].Name != "a.txt" {
		t.Fatalf("browse: %+v %v", list, err)
	}
	// A folder that is not there fails, and leaves an empty folder only.
	if _, err := w.a.Backup.RestorePieces(w.ctx, nil, backup.RestoreAsk{Storage: homeKey(w.alice), Path: "Nope", Into: w.alice.ID}); err == nil {
		t.Fatal("a missing folder restored")
	}
}

func homeKey(u files.User) string { return "home:" + itoa(u.ID) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// TestRestoreTest: the weekly test passes on a good backup with every part
// checked and files sampled, and fails (telling the admins) once the
// repository's data is damaged.
func TestRestoreTest(t *testing.T) {
	w := newWorld(t)
	w.fill()
	// A file changed once the database has been read, before the store is:
	// with two places the streams are read first.
	w.place(folder("Attic", filepath.Join(filepath.Dir(w.repo), "attic")))
	w.a.Backup.Add(backup.Part{Name: "late", Title: "Late", Dump: func(_ context.Context, out io.Writer) (any, error) {
		w.write(w.bob, "/notes.txt", []byte("bob's notes, changed during the backup"))
		_, err := out.Write([]byte("late"))
		return nil, err
	}})
	if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
		t.Fatal(err)
	}
	// What a test that was killed left behind.
	if _, err := w.a.Pool.Exec(w.ctx, `CREATE DATABASE hearth_restore_test_killed`); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(w.cfg.Backup.WorkDir, "stage", "test-killed")
	mustWrite(t, filepath.Join(old, "file"), []byte("x"))
	rep, err := w.a.Backup.Test(w.ctx, nil)
	if err != nil {
		t.Fatalf("%v: %+v", err, rep)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the killed test's folder stays")
	}
	if rep.FilesChecked < 5 || rep.FilesMatched != rep.FilesChecked || rep.Tables < 50 || len(rep.Parts) != 5 {
		t.Fatalf("test report: %+v", rep)
	}
	for _, p := range rep.Parts {
		if !p.OK {
			t.Fatalf("%s: %s", p.Title, p.Detail)
		}
	}
	// No throwaway database is left behind.
	var n int
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM pg_database WHERE datname LIKE 'hearth_restore_test_%'`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d test databases left", n)
	}
	// The next test reads the first place again.
	if _, err := w.a.Backup.Test(w.ctx, nil); err != nil {
		t.Fatal(err)
	}
	// Damage every data pack: the test must fail and say so. restic
	// leaves its packs read-only, which only root writes over: made
	// writable first, and every step checked, so the damage is never
	// silently skipped (it was on GitHub's runners, which are not root).
	damaged := 0
	if err := filepath.WalkDir(filepath.Join(w.repo, "data", "data"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		b[len(b)/2] ^= 0xff
		if err := os.Chmod(p, 0o644); err != nil {
			return err
		}
		damaged++
		return os.WriteFile(p, b, 0o644)
	}); err != nil || damaged == 0 {
		t.Fatalf("damaging the repository: %d packs, %v", damaged, err)
	}
	if _, err := w.a.Backup.Test(w.ctx, nil); err == nil {
		t.Fatal("the test passed on a damaged repository")
	}
	var told int
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND subject LIKE 'The backup''s restore test failed%'`, w.alice.ID).Scan(&told)
	if told != 1 {
		t.Fatalf("admins told %d times", told)
	}
}

// TestRetentionAndSchedule: runs past the policy are forgotten from the
// repository; a run never takes another's parts with it.
func TestRetention(t *testing.T) {
	w := newWorld(t)
	w.write(w.alice, "/a.txt", []byte("a"))
	set, _ := w.a.Backup.Settings(w.ctx)
	set.KeepDaily, set.KeepWeekly, set.KeepMonthly, set.KeepYearly = 1, 0, 0, 0
	if _, err := w.a.Backup.SetSchedule(w.ctx, set); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond) // run ids are per second
	}
	runs, err := w.a.Backup.Runs(w.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("%d runs kept, want 1", len(runs))
	}
	info, err := w.a.Backup.RunInfo(w.ctx, 0, "")
	if err != nil || len(info.Parts) != 4 {
		t.Fatalf("the kept run: %+v %v", info, err)
	}
}

// TestTargets: a backup to SFTP (through the REST bridge) and to S3
// (Silo) runs, lists its runs and restores a folder, as to a folder.
// Bad settings are refused with every mistake named.
func TestTargets(t *testing.T) {
	w := newWorld(t)
	w.write(w.alice, "/t.txt", []byte("to every target"))
	cases := map[string]backup.PlaceChange{}
	if addr := os.Getenv("TEST_SFTP_ADDR"); addr != "" {
		host, port, _ := strings.Cut(addr, ":")
		cases["sftp"] = backup.PlaceChange{Name: "SFTP", Kind: "sftp", Params: map[string]string{"host": host, "port": port,
			"root": os.Getenv("TEST_SFTP_ROOT") + "/b" + itoa(time.Now().UnixNano()), "username": os.Getenv("TEST_SFTP_USER"),
			"host_key": os.Getenv("TEST_SFTP_HOSTKEY")}, Secret: map[string]string{"password": os.Getenv("TEST_SFTP_PASSWORD")}}
	}
	if ep := os.Getenv("TEST_S3_ENDPOINT"); ep != "" {
		bucket := "backup-" + itoa(time.Now().UnixNano())
		makeBucket(t, ep, bucket)
		cases["s3"] = backup.PlaceChange{Name: "S3", Kind: "s3", Params: map[string]string{"endpoint": ep, "bucket": bucket, "prefix": "hearth",
			"access_key": os.Getenv("TEST_S3_ACCESS_KEY"), "use_ssl": "false"}, Secret: map[string]string{"secret_key": os.Getenv("TEST_S3_SECRET_KEY")}}
	}
	if len(cases) == 0 {
		t.Skip("no SFTP or S3 test server (TEST_SFTP_ADDR, TEST_S3_ENDPOINT)")
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			id := w.place(in)
			if st, err := w.a.Backup.Check(w.ctx, id); err != nil || st != "ok" {
				t.Fatalf("check: %q %v", st, err)
			}
			if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
				t.Fatal(err)
			}
			rep, err := w.a.Backup.RestorePieces(w.ctx, nil, backup.RestoreAsk{Place: id, Storage: homeKey(w.alice), Into: w.alice.ID})
			if err != nil {
				t.Fatal(err)
			}
			if string(read(t, w.a, w.alice, rep.Folder+"/t.txt")) != "to every target" {
				t.Fatal("restored file differs")
			}
		})
	}
	err := w.a.Backup.SavePlace(w.ctx, 0, backup.PlaceChange{Name: "Bad", Kind: "sftp", Params: map[string]string{"host": "h", "port": "99999"}})
	if err == nil || !strings.Contains(err.Error(), "Username is required") || !strings.Contains(err.Error(), "port number") ||
		!strings.Contains(err.Error(), "password or a private key") {
		t.Fatalf("bad sftp settings: %v", err)
	}
	if err := w.a.Backup.SavePlace(w.ctx, 0, folder("Bad", "/etc")); err == nil {
		t.Fatal("a folder outside BACKUP_LOCAL_ROOTS was accepted")
	}
	if err := w.a.Backup.SavePlace(w.ctx, 0, backup.PlaceChange{Name: "Bad", Kind: "r2"}); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
}

func makeBucket(t *testing.T, endpoint, bucket string) {
	t.Helper()
	c, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(os.Getenv("TEST_S3_ACCESS_KEY"), os.Getenv("TEST_S3_SECRET_KEY"), "")})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.MakeBucket(context.Background(), bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
}
