package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/atrest"
	"hearth/internal/backup/dbcopy"
	"hearth/internal/backup/restic"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/storage/local"
)

// The weekly restore test: the newest run at one place is really restored,
// into a throwaway copy, and compared with what it says it holds. It goes
// round the places that hold a backup, one each time.
//
//   - The repository's structure is checked, and a twelfth of its data
//     read (a different twelfth each time, so with one place all of it
//     every quarter).
//   - The database is loaded into a throwaway database (its own on the
//     same server, or BACKUP_TEST_DATABASE_URL): every table's rows and
//     checksum must match the backup's, and Postgres checks every foreign
//     key as they go back on. The at-rest keys in the copy must open with
//     the master key.
//   - Files: up to sampleFiles files known to the restored database are
//     restored from the file store's snapshot and their contents hashed
//     (opened with the copy's keys when encrypted at rest): each must
//     match the hash the database holds.
//   - Every other part is read through (Valkey's stream counted, the
//     Vaultwarden copy unpacked and its database's header checked).
//   - The mail's newest backup is read through: complete, every table with
//     the checksum and the rows it was written with (mail.go).
//
// Nothing of it touches the live database, file store or Valkey.

// Test sizes.
const (
	sampleFiles = 200
	sampleBytes = 512 << 20
	// checkParts is into how many the repository's data is divided, one of
	// them read by each test.
	checkParts = 12
)

// TestReport is what a test found.
type TestReport struct {
	// Place is the name of the place it read.
	Place        string        `json:"place"`
	Run          string        `json:"run"`
	Parts        []PartOutcome `json:"parts"`
	Tables       int           `json:"tables"`
	Rows         int64         `json:"rows"`
	FilesChecked int           `json:"filesChecked"`
	FilesMatched int           `json:"filesMatched"`
	// Mail is what reading the mail's newest backup through found.
	Mail     *MailTest `json:"mail,omitempty"`
	Problems []string  `json:"problems,omitempty"`
	Seconds  float64   `json:"seconds"`
}

func (s *Service) testJob(ctx context.Context, raw json.RawMessage) error {
	var p struct {
		By *int64 `json:"by"`
	}
	_ = json.Unmarshal(raw, &p)
	_, err := s.Test(ctx, p.By)
	if errors.Is(err, errStopped) {
		// Handed to the next instance, where it runs again.
		return err
	}
	// A failed test is recorded and reported, not retried.
	if err != nil {
		s.d.Log.WarnContext(ctx, "backup: the restore test failed", "err", err)
	}
	return nil
}

// Test runs the restore test now, on the newest run at the place whose turn
// it is.
func (s *Service) Test(ctx context.Context, by *int64) (TestReport, error) {
	started := s.d.Now()
	var rep TestReport
	row, err := store.New(s.d.Pool).StartBackupRun(ctx, store.StartBackupRunParams{Kind: "test", ByUser: by})
	if err != nil {
		return rep, err
	}
	runErr := s.testNext(ctx, &rep)
	rep.Seconds = s.d.Now().Sub(started).Seconds()
	runErr = stopped(ctx, runErr)
	s.finish(ctx, row.ID, rep.Run, rep, runErr)
	if runErr != nil && !errors.Is(runErr, errStopped) {
		s.tellFailure(ctx, "test", "The backup's restore test failed: "+short(runErr))
	}
	return rep, runErr
}

// testNext tests the place whose turn it is, and ends its turn.
func (s *Service) testNext(ctx context.Context, rep *TestReport) error {
	q := store.New(s.d.Pool)
	id, err := q.BackupPlaceToTest(ctx)
	if db.NotFound(err) {
		if _, err := s.usable(ctx); err != nil {
			return err
		}
		return ErrNoRun
	}
	if err != nil {
		return err
	}
	list, err := s.usable(ctx)
	if err != nil {
		return err
	}
	p := list[max(0, slices.IndexFunc(list, func(p place) bool { return p.row.ID == id }))]
	rep.Place = p.row.Name
	// The next twelfth each time the round comes back to a place.
	week := s.d.Now().Unix() / int64(7*24*time.Hour/time.Second)
	err = s.test(ctx, p, fmt.Sprintf("%d/%d", week/int64(len(list))%checkParts+1, checkParts), rep)
	if err == nil && len(rep.Problems) > 0 {
		err = fmt.Errorf("%d problems: %s", len(rep.Problems), strings.Join(rep.Problems[:min(3, len(rep.Problems))], "; "))
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	if terr := q.BackupPlaceTested(context.WithoutCancel(ctx), id); terr != nil {
		return terr
	}
	if err != nil {
		return fmt.Errorf("%s: %w", rep.Place, err)
	}
	return nil
}

// test tests the newest run at p. subset is which twelfth of the data it
// reads ("3/12").
func (s *Service) test(ctx context.Context, p place, subset string, rep *TestReport) error {
	data, err := s.open(p.target, repoData, p.sealed.DataPassword)
	if err != nil {
		return err
	}
	defer data.close()
	m, err := findRun(ctx, data.repo, "")
	mail, mailErr := findTagged(ctx, data.repo, "part="+mailManifest, "")
	if errors.Is(err, ErrNoRun) && mailErr == nil {
		// Only the mail is backed up here.
		err = nil
	}
	if err != nil {
		return err
	}
	if mailErr != nil && !errors.Is(mailErr, ErrNoRun) {
		return mailErr
	}
	rep.Run = m.Run
	if err := data.repo.Check(ctx, subset); err != nil {
		rep.Problems = append(rep.Problems, "repository check: "+err.Error())
	}
	if mailErr == nil {
		s.testMail(ctx, data.repo, mail, rep)
	}
	scratch, err := s.stageDir("test")
	if err != nil {
		return err
	}
	defer removeAll(scratch)
	known := map[string]Part{}
	for _, p := range s.parts {
		known[p.Name] = p
	}
	var restored *pgxpool.Pool
	for _, rec := range m.Parts {
		res := PartOutcome{Name: rec.Name, Title: rec.Title}
		switch {
		case rec.Name == partDatabase:
			pool, cleanup, err := s.throwawayDatabase(ctx)
			if err != nil {
				return fmt.Errorf("a throwaway database: %w", err)
			}
			defer cleanup()
			v, err := s.streamPart(ctx, data.repo, rec, func(r io.Reader) (any, error) { return dbcopy.Load(ctx, pool, r) })
			if err != nil {
				res.Detail = err.Error()
				break
			}
			sum := v.(dbcopy.Summary)
			if m.Database != nil {
				// The rows as loaded: later migrations have run since, and
				// may have dropped a table or removed rows.
				if diff := dbcopy.CompareRows(m.Database.Rows(), sum.Rows()); len(diff) > 0 {
					res.Detail = strings.Join(diff, "; ")
					break
				}
			}
			for _, t := range sum.Tables {
				rep.Rows += t.Rows
			}
			rep.Tables = len(sum.Tables)
			restored = pool
			res.OK = true
			res.Detail = fmt.Sprintf("%d tables, %d rows", rep.Tables, rep.Rows)
		case rec.Dir != "":
			// Sampled below, once the database is there to say what each
			// file must hold.
			continue
		default:
			p, ok := known[rec.Name]
			verify := func(r io.Reader) (any, error) {
				n, err := io.Copy(io.Discard, r)
				return map[string]int64{"bytes": n}, err
			}
			if ok && p.Verify != nil {
				verify = func(r io.Reader) (any, error) { return p.Verify(ctx, r, scratch) }
			}
			v, err := s.streamPart(ctx, data.repo, rec, verify)
			res.Summary = v
			if err != nil {
				res.Detail = err.Error()
				break
			}
			res.OK = true
		}
		if !res.OK {
			rep.Problems = append(rep.Problems, rec.Title+": "+res.Detail)
		}
		rep.Parts = append(rep.Parts, res)
	}
	if rec, ok := m.Part("files"); ok {
		res := PartOutcome{Name: rec.Name, Title: rec.Title}
		if restored == nil {
			res.Detail = "not sampled: the database did not restore"
		} else if err := s.sampleFiles(ctx, data.repo, rec, restored, scratch, rep); err != nil {
			res.Detail = err.Error()
		} else {
			res.OK = rep.FilesChecked == rep.FilesMatched
			res.Detail = fmt.Sprintf("%d of %d files sampled match", rep.FilesMatched, rep.FilesChecked)
		}
		if !res.OK {
			rep.Problems = append(rep.Problems, rec.Title+": "+res.Detail)
		}
		rep.Parts = append(rep.Parts, res)
	}
	return nil
}

// sampleFiles restores a random sample of the files the restored
// database knows (with their content hash) and compares each.
func (s *Service) sampleFiles(ctx context.Context, repo restic.Repo, rec RunPart, pool *pgxpool.Pool, scratch string, rep *TestReport) error {
	rows, err := pool.Query(ctx, `
		SELECT id, storage_key, path, content_hash, size FROM fs_entries
		WHERE NOT is_dir AND content_hash IS NOT NULL
		  AND (storage_key LIKE 'home:%' OR storage_key LIKE 'tf:%' OR storage_key LIKE 'lib:%')
		ORDER BY random() LIMIT $1`, sampleFiles)
	if err != nil {
		return err
	}
	type sample struct {
		ID          int64
		Key, Path   string
		ContentHash []byte
		Size        int64
	}
	sampled, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sample])
	if err != nil {
		return err
	}
	type want struct {
		rel  string
		hash []byte
	}
	var list []want
	var includes []string
	var total int64
	for _, f := range sampled {
		prefix, ok := files.StoragePrefix(f.Key)
		if !ok || total+f.Size > sampleBytes {
			continue
		}
		// The files are read after the database, so one changed, moved or
		// deleted in between is not in the store as the database has it.
		var same bool
		if err := s.d.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fs_entries WHERE id = $1 AND storage_key = $2 AND path = $3 AND content_hash = $4)`,
			f.ID, f.Key, f.Path, f.ContentHash).Scan(&same); err != nil {
			return err
		}
		if !same {
			continue
		}
		total += f.Size
		rel := path.Join(prefix, f.Path)
		list = append(list, want{rel: rel, hash: f.ContentHash})
		includes = append(includes, path.Join(rec.Dir, rel))
	}
	if len(list) == 0 {
		return nil
	}
	target := filepath.Join(scratch, "files")
	if err := repo.Restore(ctx, rec.Snapshot, target, includes); err != nil {
		return err
	}
	// The copy's keys, opened with this server's master key: proves the
	// two belong together as well as the files' bytes.
	ring, err := atrest.NewKeyring(pool, s.d.MasterKey)
	if err != nil {
		return err
	}
	base, err := local.New(filepath.Join(target, filepath.FromSlash(rec.Dir)))
	if err != nil {
		return err
	}
	reader := atrest.Wrap(base, ring, neverSeal{})
	for _, w := range list {
		rep.FilesChecked++
		rc, err := reader.Read(ctx, w.rel, 0, -1)
		if err != nil {
			rep.Problems = append(rep.Problems, w.rel+": "+err.Error())
			continue
		}
		h := sha256.New()
		_, err = io.Copy(h, rc)
		rc.Close()
		if err != nil {
			rep.Problems = append(rep.Problems, w.rel+": "+err.Error())
			continue
		}
		if !bytes.Equal(h.Sum(nil), w.hash) {
			rep.Problems = append(rep.Problems, w.rel+": contents differ from the database's hash "+hex.EncodeToString(w.hash)[:12])
			continue
		}
		rep.FilesMatched++
	}
	return nil
}

// testMark is the comment on the schema of BACKUP_TEST_DATABASE_URL's
// database while a copy is in it: it tells what a killed test left there
// from tables that are somebody's.
const testMark = "Hearth restore test"

// emptyTestDatabase makes pool's database ready for a copy. One that holds
// tables of its own is refused and left as it is.
func emptyTestDatabase(ctx context.Context, pool *pgxpool.Pool) error {
	var used, ours bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class WHERE relnamespace = n.oid AND relkind IN ('r', 'p', 'm', 'f')),
			coalesce(obj_description(n.oid, 'pg_namespace'), '') = $1
		FROM pg_namespace n WHERE n.nspname = 'public'`, testMark).Scan(&used, &ours); err != nil {
		return err
	}
	if used && !ours {
		return errors.New("the database of BACKUP_TEST_DATABASE_URL is not empty")
	}
	if used {
		if err := dropTestTables(ctx, pool); err != nil {
			return err
		}
	}
	_, err := pool.Exec(ctx, "COMMENT ON SCHEMA public IS '"+testMark+"'")
	return err
}

func dropTestTables(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	return err
}

// dropOldCopies drops the copies that killed tests and restores left beside
// the server's own database. One that is in use (another Hearth's on the
// same Postgres) stays.
func (s *Service) dropOldCopies(ctx context.Context, admin *pgx.Conn) error {
	rows, err := admin.Query(ctx, `SELECT datname::text FROM pg_database WHERE datname LIKE 'hearth\_restore\_test\_%'`)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, n := range names {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{n}.Sanitize()); err != nil {
			s.d.Log.WarnContext(ctx, "backup: an old test database stays", "database", n, "err", err)
		}
	}
	return err
}

// throwawayDatabase gives an empty database for the test and what removes
// it after: BACKUP_TEST_DATABASE_URL's (its tables dropped after), or one
// made beside the server's own.
func (s *Service) throwawayDatabase(ctx context.Context) (*pgxpool.Pool, func(), error) {
	if u := s.d.Config.TestDatabaseURL; u != "" {
		pool, err := db.Open(ctx, u, 4)
		if err != nil {
			return nil, nil, err
		}
		if err := emptyTestDatabase(ctx, pool); err != nil {
			pool.Close()
			return nil, nil, err
		}
		return pool, func() {
			c := context.WithoutCancel(ctx)
			if err := dropTestTables(c, pool); err != nil {
				s.d.Log.ErrorContext(c, "backup: emptying the test database failed", "err", err)
			}
			pool.Close()
		}, nil
	}
	admin, err := pgx.Connect(ctx, s.d.DatabaseURL)
	if err != nil {
		return nil, nil, err
	}
	if err := s.dropOldCopies(ctx, admin); err != nil {
		admin.Close(ctx)
		return nil, nil, err
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "hearth_restore_test_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		admin.Close(ctx)
		return nil, nil, err
	}
	drop := func() {
		c := context.WithoutCancel(ctx)
		if _, err := admin.Exec(c, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			s.d.Log.ErrorContext(c, "backup: dropping the test database failed", "database", name, "err", err)
		}
		admin.Close(c)
	}
	u, err := url.Parse(s.d.DatabaseURL)
	if err != nil {
		drop()
		return nil, nil, err
	}
	u.Path = "/" + name
	pool, err := db.Open(ctx, u.String(), 4)
	if err != nil {
		drop()
		return nil, nil, err
	}
	return pool, func() { pool.Close(); drop() }, nil
}

// removeAll removes a stage folder; what stays of one, the next stageDir
// removes.
func removeAll(dir string) {
	if dir != "" && dir != "/" {
		_ = os.RemoveAll(dir)
	}
}
