package backup_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"hearth/internal/app"
	"hearth/internal/backup"
	"hearth/internal/backup/restic"
	"hearth/internal/config"
	"hearth/internal/db"
	"hearth/internal/files"
	"hearth/internal/testenv"
)

// broken is a place no backup can reach: its folder is inside a file.
func (w *world) broken(name string) (backup.PlaceChange, string) {
	file := filepath.Join(filepath.Dir(w.repo), name)
	mustWrite(w.t, file, []byte("in the way"))
	return folder(name, filepath.Join(file, "hearth")), file
}

func (w *world) told() []string {
	w.t.Helper()
	rows, err := w.a.Pool.Query(w.ctx, `SELECT subject FROM notifications WHERE user_id = $1 ORDER BY id`, w.alice.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

// TestPlacesOneBroken: of three places the one in the middle cannot be
// reached. The others get the whole backup, dumped once for all; the failed
// one is named in the result, the notice and the status, tried once more by
// itself, and whole again when it is back.
func TestPlacesOneBroken(t *testing.T) {
	wait := restic.OpenWait
	restic.OpenWait = 5 * time.Second
	defer func() { restic.OpenWait = wait }()
	w := newWorld(t)
	w.fill()
	dumps := 0
	w.a.Backup.Add(backup.Part{Name: "counted", Title: "Counted",
		Dump: func(_ context.Context, out io.Writer) (any, error) {
			dumps++
			_, err := out.Write(bytes.Repeat([]byte("once "), 1<<20))
			return map[string]int{"times": dumps}, err
		}})
	bad, inTheWay := w.broken("Attic")
	attic := w.place(bad)
	last := w.place(folder("Office", filepath.Join(filepath.Dir(w.repo), "office")))
	if st, err := w.a.Backup.Check(w.ctx, attic); err != nil || st == "ok" {
		t.Fatalf("check of the broken place: %q %v", st, err)
	} else if !strings.Contains(st, "not a directory") {
		t.Errorf("check does not say why: %q", st)
	}

	rep, err := w.a.Backup.Run(w.ctx, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "Attic: ") {
		t.Fatalf("the failed place is not named: %v", err)
	}
	if dumps != 1 {
		t.Fatalf("dumped %d times", dumps)
	}
	if len(rep.Places) != 3 || rep.Places[1].Error == "" || rep.Places[0].Error+rep.Places[2].Error != "" ||
		len(rep.Places[0].Parts) != 5 || len(rep.Places[2].Parts) != 5 {
		t.Fatalf("places: %+v", rep.Places)
	}
	for i, p := range rep.Places[0].Parts {
		if q := rep.Places[2].Parts[i]; q.Name != p.Name || q.Bytes != p.Bytes || p.Bytes == 0 {
			t.Errorf("%s: %d bytes at the first, %d at the last", p.Name, p.Bytes, q.Bytes)
		}
	}
	for _, id := range []int64{0, last} {
		if info, err := w.a.Backup.RunInfo(w.ctx, id, ""); err != nil || info.Run != rep.Run || len(info.Parts) != 5 {
			t.Fatalf("the run at %d: %+v %v", id, info, err)
		}
	}
	if left, err := os.ReadDir(filepath.Join(w.cfg.Backup.WorkDir, "stage")); err != nil || len(left) != 0 {
		t.Fatalf("left in the work folder: %v %v", left, err)
	}
	st, err := w.a.Backup.Status(w.ctx)
	if err != nil || st.History[0].State != "failed" || !strings.Contains(st.History[0].Error, "Attic") {
		t.Fatalf("status: %+v %v", st.History, err)
	}
	for i, p := range st.Places {
		if p.Last == nil || (p.Last.Error != "") != (i == 1) || i != 1 && p.Last.Bytes == 0 {
			t.Errorf("%s: last %+v", p.Name, p.Last)
		}
	}
	if told := w.told(); len(told) != 1 || !strings.HasPrefix(told[0], "The backup to Attic failed: ") {
		t.Fatalf("told: %q", told)
	}

	// Asked for on the page: the job tries the failed place once more, and
	// it alone. Nobody is told again of the same place.
	set, _ := w.a.Backup.Settings(w.ctx)
	set.Test = false
	if _, err := w.a.Backup.SetSchedule(w.ctx, set); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(w.ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = w.a.Jobs.Run(ctx) }()
	defer func() { stop(); <-done }()
	runs := func() (n int) {
		_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM backup_runs WHERE kind = 'backup' AND state <> 'running'`).Scan(&n)
		return n
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(90 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("not in time: " + what)
			}
		}
	}
	if err := w.a.Backup.BackUpNow(w.ctx, w.alice.ID); err != nil {
		t.Fatal(err)
	}
	until("the backup", func() bool { return runs() == 2 })
	// Back before the second try.
	if err := os.Remove(inTheWay); err != nil {
		t.Fatal(err)
	}
	until("the second try", func() bool {
		_, _ = w.a.Jobs.RunNow(w.ctx, "backup.run", "again")
		return runs() == 3
	})
	if st, err = w.a.Backup.Status(w.ctx); err != nil || st.History[0].State != "done" || st.Places[1].Last.Error != "" {
		t.Fatalf("after the second try: %+v %+v %v", st.History[0], st.Places[1].Last, err)
	}
	var again backup.RunReport
	if err := json.Unmarshal(st.History[0].Report, &again); err != nil || len(again.Places) != 1 || again.Places[0].Place != attic || len(again.Places[0].Parts) != 5 {
		t.Fatalf("the second try saved to: %+v %v", again.Places, err)
	}
	if told := w.told(); len(told) != 1 {
		t.Fatalf("told: %q", told)
	}
}

// TestPlaceMoved: a place given another address while a backup goes to it,
// or after, does not show that backup as its own.
func TestPlaceMoved(t *testing.T) {
	w := newWorld(t)
	id := w.places()[0].ID
	move := func(name string) {
		t.Helper()
		if err := w.a.Backup.SavePlace(w.ctx, id, folder("Main", filepath.Join(filepath.Dir(w.repo), name))); err != nil {
			t.Fatal(err)
		}
	}
	during := func() { move("second") }
	w.a.Backup.Add(backup.Part{Name: "moves", Title: "Moves", Dump: func(_ context.Context, out io.Writer) (any, error) {
		during()
		_, err := out.Write([]byte("x"))
		return nil, err
	}})
	run := func() {
		t.Helper()
		if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if last := w.places()[0].Last; last != nil {
		t.Errorf("moved during the backup: last %+v", last)
	}
	during = func() {}
	run()
	if w.places()[0].Last == nil {
		t.Error("the backup at the new address is not shown")
	}
	move("third")
	if last := w.places()[0].Last; last != nil {
		t.Errorf("moved after the backup: last %+v", last)
	}
}

// TestTestDatabaseInUse: BACKUP_TEST_DATABASE_URL's database is refused and
// left alone when it holds somebody's tables, and used when it is empty or
// holds what a killed test left.
func TestTestDatabaseInUse(t *testing.T) {
	pool, addr := testenv.FreshDatabase(t)
	w := newWorld(t, func(c *config.Config) { c.Backup.TestDatabaseURL = addr })
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(w.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE precious AS SELECT 1 AS n`)
	if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.a.Backup.Test(w.ctx, nil); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("a database in use: %v", err)
	}
	exec(`SELECT n FROM precious`)
	exec(`DROP TABLE precious`)
	if _, err := w.a.Backup.Test(w.ctx, nil); err != nil {
		t.Fatal(err)
	}
	exec(`CREATE TABLE half_restored (n int)`)
	exec(`COMMENT ON SCHEMA public IS 'Hearth restore test'`)
	if _, err := w.a.Backup.Test(w.ctx, nil); err != nil {
		t.Fatalf("after a killed test: %v", err)
	}
}

// TestToldBeforeTheMail: the admins' notifications are written before the
// mail server is asked anything: it may never answer.
func TestToldBeforeTheMail(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	w := newWorld(t, func(c *config.Config) {
		c.Mail = config.Mail{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, TLS: "none", From: "hearth@example.org"}
	})
	if _, err := w.a.Pool.Exec(w.ctx, `UPDATE users SET email = 'alice@example.org' WHERE id = $1`, w.alice.ID); err != nil {
		t.Fatal(err)
	}
	told := make(chan int, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		var n int
		_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM notifications WHERE user_id = $1`, w.alice.ID).Scan(&n)
		told <- n
		c.Close()
	}()
	if _, err := w.a.Backup.Test(w.ctx, nil); err == nil {
		t.Fatal("tested without a backup")
	}
	select {
	case n := <-told:
		if n != 1 {
			t.Errorf("%d notifications when the mail went out, want 1", n)
		}
	default:
		t.Error("no mail was tried")
	}
}

// TestRestoreFromTheSecondAlone: with the first place gone, a server, one
// person's files and the master key come back from the second.
func TestRestoreFromTheSecondAlone(t *testing.T) {
	w := newWorld(t)
	w.fill()
	second := w.place(folder("Attic", filepath.Join(filepath.Dir(w.repo), "attic")))
	rep, err := w.a.Backup.Run(w.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(w.repo); err != nil {
		t.Fatal(err)
	}
	pieces, err := w.a.Backup.RestorePieces(w.ctx, nil, backup.RestoreAsk{Place: second, Storage: homeKey(w.bob), Into: w.bob.ID})
	if err != nil || string(read(t, w.a, w.bob, pieces.Folder+"/notes.txt")) != "bob's notes" {
		t.Fatalf("one person's files: %+v %v", pieces, err)
	}

	kit, err := w.a.Backup.Kit(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var file bytes.Buffer
	_ = jsonEncode(&file, kit)
	if kit, err = backup.ReadKit(&file); err != nil {
		t.Fatal(err)
	}
	if _, err := kit.Place(""); err == nil || !strings.Contains(err.Error(), `"Main", "Attic"`) {
		t.Fatalf("no place named: %v", err)
	}
	if _, err := kit.Place("Cellar"); err == nil {
		t.Fatal("a place that is not in the kit")
	}
	attic, err := kit.Place("Attic")
	if err != nil {
		t.Fatal(err)
	}
	if attic.DataPassword == kit.Places[0].DataPassword {
		t.Error("two places share a password")
	}
	restorer := backup.New(backup.Deps{Config: w.cfg.Backup})
	app.DeclareBackupParts(restorer, w.cfg, nil, nil)
	key, err := restorer.RestoreKey(w.ctx, attic, "", strings.NewReader(w.identity.String()))
	if err != nil || strings.TrimSpace(string(key)) != hex.EncodeToString(w.cfg.MasterKey) {
		t.Fatalf("the master key: %v", err)
	}
	pool, _ := testenv.FreshDatabase(t)
	root := t.TempDir()
	dirs := map[string]string{"files": filepath.Join(root, "store"), "vaultwarden": filepath.Join(root, "vaultwarden")}
	want := tree(t, w.cfg.Storage.Dir, files.BackupExclude)
	// A folder that cannot take its part is said before the database is in.
	mustWrite(t, filepath.Join(dirs["vaultwarden"], "old"), []byte("x"))
	if _, err := restorer.RestoreServer(w.ctx, attic, "", backup.Destination{Pool: pool, Dirs: dirs}, nil, func(string) {}); err == nil {
		t.Fatal("restored over a folder in use")
	}
	if err := os.RemoveAll(dirs["vaultwarden"]); err != nil {
		t.Fatal(err)
	}
	back, err := restorer.RestoreServer(w.ctx, attic, "", backup.Destination{Pool: pool, Dirs: dirs}, nil, func(string) {})
	if err != nil || back.Run != rep.Run {
		t.Fatalf("restored %q: %v", back.Run, err)
	}
	have := tree(t, dirs["files"], nil)
	for p, h := range have {
		if want[p] != h {
			t.Errorf("%s differs", p)
		}
	}
	// What bob got back above came after the backup.
	if len(have) < 6 || len(have) != len(want)-int(pieces.Files) {
		t.Errorf("%d files restored, %d in the source, %d of them later", len(have), len(want), pieces.Files)
	}
	var people int
	if err := pool.QueryRow(w.ctx, `SELECT count(*) FROM users`).Scan(&people); err != nil || people != 2 {
		t.Errorf("%d people, %v", people, err)
	}
}

// TestTestGoesRound: each restore test reads the next place that holds a
// backup; one added since the last backup waits for its first.
func TestTestGoesRound(t *testing.T) {
	w := newWorld(t)
	w.place(folder("Attic", filepath.Join(filepath.Dir(w.repo), "attic")))
	if _, err := w.a.Backup.Test(w.ctx, nil); err == nil {
		t.Fatal("tested without a backup")
	}
	if _, err := w.a.Backup.Run(w.ctx, nil); err != nil {
		t.Fatal(err)
	}
	third := w.place(folder("New", filepath.Join(filepath.Dir(w.repo), "new")))
	for _, want := range []string{"Main", "Attic", "Main"} {
		rep, err := w.a.Backup.Test(w.ctx, nil)
		if err != nil || rep.Place != want || rep.Tables == 0 {
			t.Fatalf("tested %q, want %q: %v", rep.Place, want, err)
		}
	}
	// Removed: what is there stays, and the round goes on without it.
	if err := w.a.Backup.RemovePlace(w.ctx, third); err != nil {
		t.Fatal(err)
	}
	if err := w.a.Backup.RemovePlace(w.ctx, w.places()[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.repo, "data", "config")); err != nil {
		t.Fatalf("removing a place touched its backups: %v", err)
	}
	if list := w.places(); len(list) != 1 || list[0].Name != "Attic" {
		t.Fatalf("places left: %+v", list)
	}
	if err := w.a.Backup.SavePlace(w.ctx, 0, folder("Attic", w.repo)); err == nil {
		t.Fatal("two places with one name")
	}
}

// TestOldTargetGoesOn: the one target of the release before becomes the
// first place: the same repository with the backups in it, the same
// password, its last backup shown, and a kit of that time still opens it.
func TestOldTargetGoesOn(t *testing.T) {
	w := newWorld(t)
	w.fill()
	first, err := w.a.Backup.Run(w.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	kit, err := w.a.Backup.Kit(w.ctx)
	if err != nil {
		t.Fatal(err)
	}

	// As the release before had it: the target in backup_settings, sealed
	// the same way, and the run's report without places.
	exec := func(sql string) {
		t.Helper()
		if _, err := w.a.Pool.Exec(w.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE backup_settings SET kind = p.kind, params = p.params, secret_sealed = p.secret_sealed FROM backup_places p`)
	exec(`UPDATE backup_runs SET report = (report #> '{places,0}') - 'place' - 'name' || jsonb_build_object('run', report->'run')`)
	list, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	conn := stdlib.OpenDBFromPool(w.a.Pool)
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, conn, list)
	if err != nil {
		t.Fatal(err)
	}
	var version int64
	for _, src := range p.ListSources() {
		if strings.HasSuffix(src.Path, "_backup_places.sql") {
			version = src.Version
		}
	}
	defer func() { _, _ = p.Up(w.ctx) }()
	if _, err := p.DownTo(w.ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(w.ctx); err != nil {
		t.Fatal(err)
	}

	places := w.places()
	if len(places) != 1 || places[0].Name != "This server" || places[0].Params["path"] != w.repo || places[0].Last == nil || places[0].Last.Bytes == 0 {
		t.Fatalf("after the migration: %+v", places)
	}
	if rep, err := w.a.Backup.Test(w.ctx, nil); err != nil || rep.Run != first.Run {
		t.Fatalf("the test of the old backup: %+v %v", rep, err)
	}
	time.Sleep(1100 * time.Millisecond) // a run is named to the second
	second, err := w.a.Backup.Run(w.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range second.Places[0].Parts {
		// Nothing of the files is uploaded again.
		if part.Name == "files" && (part.Files == 0 || part.Added > 64<<10) {
			t.Errorf("files: %+v", part)
		}
	}
	runs, err := w.a.Backup.Runs(w.ctx, 0)
	if err != nil || len(runs) == 0 || runs[0].Tag("run") != second.Run {
		t.Fatalf("runs: %+v %v", runs, err)
	}

	// A kit downloaded before.
	old := map[string]any{"format": "hearth-backup-kit/1", "target": kit.Places[0].Target, "dataPassword": kit.Places[0].DataPassword,
		"keysPassword": kit.Places[0].KeysPassword, "made": kit.Made}
	var file bytes.Buffer
	_ = jsonEncode(&file, old)
	was, err := backup.ReadKit(&file)
	if err != nil {
		t.Fatal(err)
	}
	from, err := was.Place("")
	if err != nil {
		t.Fatal(err)
	}
	if key, err := w.a.Backup.RestoreKey(w.ctx, from, "", strings.NewReader(w.identity.String())); err != nil || strings.TrimSpace(string(key)) != hex.EncodeToString(w.cfg.MasterKey) {
		t.Fatalf("the old kit: %v", err)
	}
}
