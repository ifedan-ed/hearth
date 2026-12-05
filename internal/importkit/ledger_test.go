package importkit

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/db"
	"hearth/internal/testenv"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// Ledger rows written before migration 48 renamed their table are every
// importer's afterwards: read under the importer name migration 48 gave
// them, with nothing lost; and another importer's rows beside them never
// mix with them. The migration stays (it is applied everywhere), so this
// test holds it.
//
// storedFirstImporter is the importer name migration 48 wrote into the
// rows already there: a stored value, the first importer's, since removed.
const storedFirstImporter = "nextcloud"

func TestLedgerMigration(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	p, version := provider(t, pool)
	// Back to the schema the coordinator's live copy wrote into.
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("migrating up again: %v", err)
		}
	})
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, webauthn_handle) VALUES ('nora', 'nora@example.org', 'x', decode(repeat('ab', 32), 'hex')) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	const src = "https://cloud.example.org nora"
	if _, err := pool.Exec(ctx, `INSERT INTO ncimport_items (user_id, source, kind, source_id, source_tag, target, target_tag)
		VALUES ($1, $2, 'file', '/Docs/a.txt', 'e1|5|1', '/Docs/a.txt', 'h1'), ($1, $2, 'event', 'personal/ev-1.ics', 'c1', 'x', '')`, uid, src); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	nc := NewLedger(pool, storedFirstImporter, uid, src)
	files, err := nc.All(ctx, "file")
	if err != nil {
		t.Fatal(err)
	}
	if r := files["/Docs/a.txt"]; len(files) != 1 || r.SourceTag != "e1|5|1" || r.Target != "/Docs/a.txt" || r.TargetTag != "h1" {
		t.Errorf("file rows %+v", files)
	}
	if evs, _ := nc.All(ctx, "event"); !evs["personal/ev-1.ics"].Pending() {
		t.Errorf("an unfinished copy is no longer unfinished: %+v", evs)
	}
	// The same names under another importer are its own.
	im := NewLedger(pool, "immich", uid, src)
	if err := im.Put(ctx, "file", Record{SourceID: "/Docs/a.txt", SourceTag: "other", Target: "9", TargetTag: "h9"}); err != nil {
		t.Fatal(err)
	}
	if again, _ := nc.All(ctx, "file"); again["/Docs/a.txt"].SourceTag != "e1|5|1" {
		t.Errorf("another importer's row changed the first importer's: %+v", again)
	}
	if err := im.Put(ctx, "asset", Record{SourceID: "a1", SourceTag: "s", Target: "1", TargetTag: "e"}); err != nil {
		t.Errorf("an asset row: %v", err)
	}
	// And down again keeps the first importer's rows (a rollback of the deploy).
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ncimport_items`).Scan(&n); err != nil || n != 2 {
		t.Errorf("after the down migration: %d rows (%v)", n, err)
	}
}

// provider is goose on the test database, and the photo import
// migration's version (its number moves when migrations land before it).
func provider(t *testing.T, pool *pgxpool.Pool) (*goose.Provider, int64) {
	t.Helper()
	files, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	conn := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { conn.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, conn, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range p.ListSources() {
		if strings.HasSuffix(src.Path, "_photo_import.sql") {
			return p, src.Version
		}
	}
	t.Fatal("no photo_import migration")
	return nil, 0
}
