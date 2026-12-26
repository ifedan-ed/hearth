// Package dbcopy copies Hearth's whole database into one stream and back:
// the database part of a backup (internal/backup).
//
// Why not pg_dump: Hearth's image is distroless and static (no C library,
// no libpq), the same binary runs on Kubernetes against a Postgres it does
// not own, and pg_dump must match the server's major version. Hearth's
// schema is its migrations, carried in the binary, so the stream needs
// only the data and the migration it belongs to:
//
//   - Dump opens one REPEATABLE READ, READ ONLY transaction (one snapshot:
//     every table as of the same instant, as pg_dump does) and copies every
//     table of the public schema with COPY ... TO STDOUT (FORMAT binary),
//     with the sequences' positions and the schema's migration version.
//   - Load takes an empty database to that version with the migrations,
//     then in one transaction turns off the tables' own triggers and
//     foreign keys, empties what migrations seeded, copies every table
//     back, puts the foreign keys back (Postgres checks every row there)
//     and sets the sequences; then it migrates on to the binary's latest.
//
// A new table is in the stream by itself: nothing here names a table.
//
// DumpData and LoadData do the same for a PostgreSQL database that is not
// Hearth's (Hearth Mail's): no migrations, the tables are the ones its own
// program made.
//
// The stream is framed (frame.go) and every table carries its row count and
// the SHA-256 of its COPY bytes, which Load checks before committing: a
// damaged or cut stream fails the restore instead of loading half a table.
package dbcopy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
)

// Format names this stream's layout; Load refuses any other.
const Format = "hearth-db/1"

// Header opens the stream.
type Header struct {
	Format string `json:"format"`
	// Migration is the schema's goose version when the snapshot was taken.
	Migration int64 `json:"migration"`
	// Server is the Postgres server's version (for the report only).
	Server string    `json:"server"`
	Taken  time.Time `json:"taken"`
}

// Table describes one table's frame and, after its data, what it held.
type Table struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Rows    int64    `json:"rows"`
	SHA256  string   `json:"sha256"`
}

// Sequence is one sequence's position (identity columns' and serials').
type Sequence struct {
	Name     string `json:"name"`
	Last     int64  `json:"last"`
	IsCalled bool   `json:"isCalled"`
}

// Summary is what a dump wrote or a load read: the manifest's database
// part, and what a restore test compares against the restored copy.
type Summary struct {
	Header    Header     `json:"header"`
	Tables    []Table    `json:"tables"`
	Sequences []Sequence `json:"sequences"`
}

// Rows maps each table to its row count.
func (s Summary) Rows() map[string]int64 {
	out := make(map[string]int64, len(s.Tables))
	for _, t := range s.Tables {
		out[t.Name] = t.Rows
	}
	return out
}

// skipped are tables the stream leaves out: goose's own bookkeeping, which
// the migrations on the restoring side write themselves.
var skipped = map[string]bool{"public.goose_db_version": true}

// Dump writes the whole database to w as of one snapshot.
func Dump(ctx context.Context, pool *pgxpool.Pool, w io.Writer) (Summary, error) {
	return dump(ctx, pool, w, true)
}

// DumpData writes another program's whole database to w as of one
// snapshot, for LoadData. A role that may only read is enough.
func DumpData(ctx context.Context, pool *pgxpool.Pool, w io.Writer) (Summary, error) {
	return dump(ctx, pool, w, false)
}

// dump writes the database; ours: it has Hearth's migrations.
func dump(ctx context.Context, pool *pgxpool.Pool, w io.Writer, ours bool) (Summary, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return Summary{}, err
	}
	defer conn.Release()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Summary{}, err
	}
	// Read-only: rolling back is how it ends either way.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var sum Summary
	sum.Header = Header{Format: Format, Taken: time.Now().UTC()}
	if err := tx.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&sum.Header.Server); err != nil {
		return sum, err
	}
	// The first statement fixes the snapshot; the version is read in it.
	if ours {
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&sum.Header.Migration); err != nil {
			return sum, fmt.Errorf("dbcopy: schema version: %w", err)
		}
	}
	tables, err := listTables(ctx, tx)
	if err != nil {
		return sum, err
	}
	fw := newFrameWriter(w)
	if err := fw.json(frameHeader, sum.Header); err != nil {
		return sum, err
	}
	for _, t := range tables {
		if err := fw.json(frameTable, t); err != nil {
			return sum, err
		}
		h := sha256.New()
		data := fw.data()
		tag, err := tx.Conn().PgConn().CopyTo(ctx, io.MultiWriter(data, h),
			"COPY "+t.Name+" ("+quoteColumns(t.Columns)+") TO STDOUT (FORMAT binary)")
		if err != nil {
			return sum, fmt.Errorf("dbcopy: %s: %w", t.Name, err)
		}
		if err := data.Close(); err != nil {
			return sum, err
		}
		t.Rows = tag.RowsAffected()
		t.SHA256 = hex.EncodeToString(h.Sum(nil))
		if err := fw.json(frameTableEnd, t); err != nil {
			return sum, err
		}
		sum.Tables = append(sum.Tables, t)
	}
	if sum.Sequences, err = readSequences(ctx, tx); err != nil {
		return sum, err
	}
	if err := fw.json(frameSequences, sum.Sequences); err != nil {
		return sum, err
	}
	return sum, fw.json(frameEnd, struct{}{})
}

// listTables gives every ordinary table of the public schema with its
// stored columns (generated ones are computed again on load, so they are
// never copied), in name order.
func listTables(ctx context.Context, q pgx.Tx) ([]Table, error) {
	rows, err := q.Query(ctx, `
		SELECT format('%I.%I', n.nspname, c.relname),
		       coalesce(array_agg(quote_ident(a.attname) ORDER BY a.attnum) FILTER (WHERE a.attnum > 0), '{}')
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
		WHERE c.relkind = 'r' AND n.nspname = 'public'
		GROUP BY n.nspname, c.relname
		ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Table
	for rows.Next() {
		var t Table
		if err := rows.Scan(&t.Name, &t.Columns); err != nil {
			return nil, err
		}
		if !skipped[t.Name] {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// quoteColumns joins already quoted column names.
func quoteColumns(cols []string) string { return strings.Join(cols, ", ") }

// readSequences reads every sequence of the public schema. Sequences are
// not transactional: the value read is at or past what the snapshot's
// rows used, which is what a restore needs (no number given out twice).
func readSequences(ctx context.Context, q pgx.Tx) ([]Sequence, error) {
	rows, err := q.Query(ctx, `
		SELECT format('%I.%I', n.nspname, c.relname) FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'S' AND n.nspname = 'public' ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make([]Sequence, 0, len(names))
	for _, n := range names {
		s := Sequence{Name: n}
		if err := q.QueryRow(ctx, "SELECT last_value, is_called FROM "+n).Scan(&s.Last, &s.IsCalled); err != nil {
			return nil, fmt.Errorf("dbcopy: sequence %s: %w", n, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// ErrNotEmpty: Load was pointed at a database that already holds Hearth's
// tables. A restore never writes over a live database.
var ErrNotEmpty = errors.New("dbcopy: the database is not empty")

// Load restores a stream Dump wrote into pool's database, which must hold
// no tables in its public schema. The schema comes from the migrations up
// to the stream's version, the data from the stream, then the remaining
// migrations run. On any error nothing of the data is committed (the
// migrations up to the stream's version may stay; the database is a
// throwaway or about to be dropped either way).
func Load(ctx context.Context, pool *pgxpool.Pool, r io.Reader) (Summary, error) {
	fr, sum, err := begin(ctx, pool, r)
	if err != nil {
		return sum, err
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return load(ctx, tx, fr, &sum)
	})
	if err != nil {
		return sum, err
	}
	if err := db.Migrate(ctx, pool); err != nil {
		return sum, fmt.Errorf("dbcopy: migrating the restored data on: %w", err)
	}
	return sum, nil
}

// begin checks that pool's database is empty, reads the stream's header
// and makes the schema the stream was taken at.
func begin(ctx context.Context, pool *pgxpool.Pool, r io.Reader) (*frameReader, Summary, error) {
	var sum Summary
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace ns ON ns.oid = c.relnamespace
		WHERE c.relkind = 'r' AND ns.nspname = 'public'`).Scan(&n); err != nil {
		return nil, sum, err
	}
	if n > 0 {
		return nil, sum, ErrNotEmpty
	}
	fr := newFrameReader(r)
	if err := fr.expectJSON(frameHeader, &sum.Header); err != nil {
		return nil, sum, err
	}
	if sum.Header.Format != Format {
		return nil, sum, fmt.Errorf("dbcopy: stream format %q, want %q", sum.Header.Format, Format)
	}
	latest, err := db.LatestMigration()
	if err != nil {
		return nil, sum, err
	}
	if sum.Header.Migration > latest {
		return nil, sum, fmt.Errorf("dbcopy: the backup is of schema %d, newer than this Hearth's %d: restore with the release that made it", sum.Header.Migration, latest)
	}
	if err := db.MigrateTo(ctx, pool, sum.Header.Migration); err != nil {
		return nil, sum, fmt.Errorf("dbcopy: schema %d: %w", sum.Header.Migration, err)
	}
	return fr, sum, nil
}

// LoadTables restores only the named tables of a stream into pool's empty
// database, at the schema the stream was taken at: for reading some rows
// back (one person's calendars and contacts, internal/backup), never for
// running Hearth on. The other tables' data is read past; the foreign
// keys are dropped and stay so (most tables they point at are not
// there), the tables' triggers stay off and no later migration runs, so a
// reader names the columns it reads. Names without a schema are in
// public. Each loaded table's row count and
// checksum are checked as Load checks them.
func LoadTables(ctx context.Context, pool *pgxpool.Pool, r io.Reader, names ...string) (Summary, error) {
	fr, sum, err := begin(ctx, pool, r)
	if err != nil {
		return sum, err
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return loadSome(ctx, tx, fr, &sum, names)
	})
	return sum, err
}

// loadSome is LoadTables' transaction.
func loadSome(ctx context.Context, tx pgx.Tx, fr *frameReader, sum *Summary, names []string) error {
	tables, err := listTables(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := dropForeignKeys(ctx, tx); err != nil {
		return err
	}
	want := map[string]Table{}
	for _, n := range names {
		// The stream names tables with their schema (public.users).
		if !strings.Contains(n, ".") {
			n = "public." + n
		}
		for _, t := range tables {
			if t.Name == n {
				want[n] = t
			}
		}
		if _, ok := want[n]; !ok {
			return fmt.Errorf("dbcopy: schema %d has no table %s", sum.Header.Migration, n)
		}
		if _, err := tx.Exec(ctx, "ALTER TABLE "+n+" DISABLE TRIGGER USER"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "TRUNCATE "+n); err != nil {
			return err
		}
	}
	for {
		kind, body, err := fr.next()
		if err != nil {
			return err
		}
		switch kind {
		case frameTable:
			var t Table
			if err := json.Unmarshal(body, &t); err != nil {
				return err
			}
			here, ok := want[t.Name]
			if !ok {
				if _, err := io.Copy(io.Discard, fr.dataReader()); err != nil {
					return err
				}
				if err := fr.expectJSON(frameTableEnd, new(Table)); err != nil {
					return err
				}
				continue
			}
			if strings.Join(here.Columns, ",") != strings.Join(t.Columns, ",") {
				return fmt.Errorf("dbcopy: %s: columns differ from schema %d", t.Name, sum.Header.Migration)
			}
			got, err := copyIn(ctx, tx, fr, t)
			if err != nil {
				return err
			}
			sum.Tables = append(sum.Tables, got)
			delete(want, t.Name)
		case frameSequences:
			// Not needed to read rows back.
		case frameEnd:
			if len(want) > 0 {
				missing := make([]string, 0, len(want))
				for k := range want {
					missing = append(missing, k)
				}
				return fmt.Errorf("dbcopy: the backup lacks tables %s", strings.Join(missing, ", "))
			}
			return nil
		default:
			return fmt.Errorf("dbcopy: unexpected frame %q", kind)
		}
	}
}

// LoadData restores a stream DumpData wrote into pool's database, whose
// tables the program it belongs to has already made (it was started once
// and stopped). What is in them is replaced, all in one transaction: on
// any error the database is as it was. A table or column the program has
// gained since the backup stays empty; one it no longer has fails the
// restore, before anything is written over.
func LoadData(ctx context.Context, pool *pgxpool.Pool, r io.Reader) (Summary, error) {
	var sum Summary
	fr := newFrameReader(r)
	if err := fr.expectJSON(frameHeader, &sum.Header); err != nil {
		return sum, err
	}
	if sum.Header.Format != Format {
		return sum, fmt.Errorf("dbcopy: stream format %q, want %q", sum.Header.Format, Format)
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return loadData(ctx, tx, fr, &sum) })
	return sum, err
}

// loadData is LoadData's transaction.
func loadData(ctx context.Context, tx pgx.Tx, fr *frameReader, sum *Summary) error {
	tables, err := listTables(ctx, tx)
	if err != nil {
		return err
	}
	if len(tables) == 0 {
		return errors.New("dbcopy: the database has no tables yet")
	}
	fks, err := dropForeignKeys(ctx, tx)
	if err != nil {
		return err
	}
	here := map[string]map[string]bool{}
	names := make([]string, len(tables))
	for i, t := range tables {
		names[i] = t.Name
		here[t.Name] = map[string]bool{}
		for _, c := range t.Columns {
			here[t.Name][c] = true
		}
		if _, err := tx.Exec(ctx, "ALTER TABLE "+t.Name+" DISABLE TRIGGER USER"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "TRUNCATE "+strings.Join(names, ", ")); err != nil {
		return err
	}
	err = eachTable(fr, sum, func(t Table) (Table, error) {
		cols, ok := here[t.Name]
		if !ok {
			return t, fmt.Errorf("dbcopy: the backup has table %s, which this database does not", t.Name)
		}
		for _, c := range t.Columns {
			if !cols[c] {
				return t, fmt.Errorf("dbcopy: the backup has column %s of %s, which this database does not", c, t.Name)
			}
		}
		return copyIn(ctx, tx, fr, t)
	})
	if err != nil {
		return err
	}
	for _, s := range sum.Sequences {
		if _, err := tx.Exec(ctx, "SELECT setval($1::regclass, $2, $3)", s.Name, s.Last, s.IsCalled); err != nil {
			return fmt.Errorf("dbcopy: sequence %s: %w", s.Name, err)
		}
	}
	for _, n := range names {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+n+" ENABLE TRIGGER USER"); err != nil {
			return err
		}
	}
	for _, fk := range fks {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+fk.table+" ADD CONSTRAINT "+fk.name+" "+fk.def); err != nil {
			return fmt.Errorf("dbcopy: %s %s: %w", fk.table, fk.name, err)
		}
	}
	return nil
}

// eachTable reads a stream after its header to its end mark, giving each
// table to take, which reads its data and end frame; the sequences go into
// sum.
func eachTable(fr *frameReader, sum *Summary, take func(Table) (Table, error)) error {
	for {
		kind, body, err := fr.next()
		if err != nil {
			return err
		}
		switch kind {
		case frameTable:
			var t Table
			if err := json.Unmarshal(body, &t); err != nil {
				return err
			}
			got, err := take(t)
			if err != nil {
				return err
			}
			sum.Tables = append(sum.Tables, got)
		case frameSequences:
			if err := json.Unmarshal(body, &sum.Sequences); err != nil {
				return err
			}
		case frameEnd:
			return nil
		default:
			return fmt.Errorf("dbcopy: unexpected frame %q", kind)
		}
	}
}

// Verify reads a whole stream without a database: it must be complete and
// every table's bytes must match the checksum it was written with.
func Verify(r io.Reader) (Summary, error) {
	var sum Summary
	fr := newFrameReader(r)
	if err := fr.expectJSON(frameHeader, &sum.Header); err != nil {
		return sum, err
	}
	if sum.Header.Format != Format {
		return sum, fmt.Errorf("dbcopy: stream format %q, want %q", sum.Header.Format, Format)
	}
	err := eachTable(fr, &sum, func(t Table) (Table, error) {
		h := sha256.New()
		if _, err := io.Copy(h, fr.dataReader()); err != nil {
			return t, err
		}
		return tableEnd(fr, t, h)
	})
	return sum, err
}

// load is Load's transaction: switches off, copies, switches back on.
func load(ctx context.Context, tx pgx.Tx, fr *frameReader, sum *Summary) error {
	tables, err := listTables(ctx, tx)
	if err != nil {
		return err
	}
	fks, err := dropForeignKeys(ctx, tx)
	if err != nil {
		return err
	}
	// The tables' own triggers (the audit log's guards, Photos' counters)
	// must not fire on rows that are only coming back: the counters are in
	// the stream already. Foreign keys are dropped above instead of
	// disabled, which only a superuser may.
	for _, t := range tables {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+t.Name+" DISABLE TRIGGER USER"); err != nil {
			return err
		}
	}
	// What the migrations seeded (singleton settings rows) is in the
	// stream as it was; empty first so it is not there twice.
	if len(tables) > 0 {
		names := make([]string, len(tables))
		for i, t := range tables {
			names[i] = t.Name
		}
		if _, err := tx.Exec(ctx, "TRUNCATE "+strings.Join(names, ", ")); err != nil {
			return err
		}
	}
	known := map[string]Table{}
	for _, t := range tables {
		known[t.Name] = t
	}
	for {
		kind, body, err := fr.next()
		if err != nil {
			return err
		}
		switch kind {
		case frameTable:
			var t Table
			if err := json.Unmarshal(body, &t); err != nil {
				return err
			}
			here, ok := known[t.Name]
			if !ok {
				return fmt.Errorf("dbcopy: the backup has table %s, which schema %d does not", t.Name, sum.Header.Migration)
			}
			if strings.Join(here.Columns, ",") != strings.Join(t.Columns, ",") {
				return fmt.Errorf("dbcopy: %s: columns differ from schema %d", t.Name, sum.Header.Migration)
			}
			got, err := copyIn(ctx, tx, fr, t)
			if err != nil {
				return err
			}
			sum.Tables = append(sum.Tables, got)
			delete(known, t.Name)
		case frameSequences:
			if err := json.Unmarshal(body, &sum.Sequences); err != nil {
				return err
			}
			for _, s := range sum.Sequences {
				if _, err := tx.Exec(ctx, "SELECT setval($1::regclass, $2, $3)", s.Name, s.Last, s.IsCalled); err != nil {
					return fmt.Errorf("dbcopy: sequence %s: %w", s.Name, err)
				}
			}
		case frameEnd:
			if len(known) > 0 {
				missing := make([]string, 0, len(known))
				for k := range known {
					missing = append(missing, k)
				}
				return fmt.Errorf("dbcopy: the backup lacks tables %s", strings.Join(missing, ", "))
			}
			for _, t := range tables {
				if _, err := tx.Exec(ctx, "ALTER TABLE "+t.Name+" ENABLE TRIGGER USER"); err != nil {
					return err
				}
			}
			// Postgres checks every row here: a stream that broke a
			// reference fails the restore.
			for _, fk := range fks {
				if _, err := tx.Exec(ctx, "ALTER TABLE "+fk.table+" ADD CONSTRAINT "+fk.name+" "+fk.def); err != nil {
					return fmt.Errorf("dbcopy: %s %s: %w", fk.table, fk.name, err)
				}
			}
			return nil
		default:
			return fmt.Errorf("dbcopy: unexpected frame %q", kind)
		}
	}
}

// copyIn streams one table's data frames into COPY FROM and checks the
// rows and checksum the table's end frame names.
func copyIn(ctx context.Context, tx pgx.Tx, fr *frameReader, t Table) (Table, error) {
	h := sha256.New()
	data := fr.dataReader()
	tag, err := tx.Conn().PgConn().CopyFrom(ctx, io.TeeReader(data, h),
		"COPY "+t.Name+" ("+quoteColumns(t.Columns)+") FROM STDIN (FORMAT binary)")
	if err != nil {
		return t, fmt.Errorf("dbcopy: %s: %w", t.Name, err)
	}
	// COPY may stop reading at its end marker: the rest of the data frames
	// (none, in a good stream) still count towards the checksum.
	if _, err := io.Copy(h, data); err != nil {
		return t, err
	}
	end, err := tableEnd(fr, t, h)
	if err != nil {
		return t, err
	}
	if tag.RowsAffected() != end.Rows {
		return t, fmt.Errorf("dbcopy: %s: %d rows, the backup says %d", t.Name, tag.RowsAffected(), end.Rows)
	}
	return end, nil
}

// tableEnd reads the frame after a table's data and holds the bytes read
// (h) against it.
func tableEnd(fr *frameReader, t Table, h hash.Hash) (Table, error) {
	var end Table
	if err := fr.expectJSON(frameTableEnd, &end); err != nil {
		return t, err
	}
	if end.Name != t.Name {
		return t, fmt.Errorf("dbcopy: %s: the end frame names %s", t.Name, end.Name)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != end.SHA256 {
		return t, fmt.Errorf("dbcopy: %s: checksum %s, the backup says %s", t.Name, got, end.SHA256)
	}
	return end, nil
}

type foreignKey struct{ table, name, def string }

// dropForeignKeys drops every foreign key of the public schema, returning
// their definitions to add back once the data is in.
func dropForeignKeys(ctx context.Context, tx pgx.Tx) ([]foreignKey, error) {
	rows, err := tx.Query(ctx, `
		SELECT format('%I.%I', n.nspname, c.relname), quote_ident(con.conname), pg_get_constraintdef(con.oid)
		FROM pg_constraint con
		JOIN pg_class c ON c.oid = con.conrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE con.contype = 'f' AND n.nspname = 'public'
		ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	var fks []foreignKey
	for rows.Next() {
		var fk foreignKey
		if err := rows.Scan(&fk.table, &fk.name, &fk.def); err != nil {
			rows.Close()
			return nil, err
		}
		fks = append(fks, fk)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, fk := range fks {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+fk.table+" DROP CONSTRAINT "+fk.name); err != nil {
			return nil, err
		}
	}
	return fks, nil
}

// Count gives every table's row count in pool's database now (for the
// restore test's comparison with a Summary).
func Count(ctx context.Context, pool *pgxpool.Pool) (map[string]int64, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tables, err := listTables(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(tables))
	for _, t := range tables {
		var n int64
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+t.Name).Scan(&n); err != nil {
			return nil, err
		}
		out[t.Name] = n
	}
	return out, nil
}

// CompareRows names every table whose count differs between want (a
// dump's) and got, as "table: want N, got M". Tables only in got (made by
// migrations newer than the dump) are compared with zero only when want
// knows them.
func CompareRows(want, got map[string]int64) []string {
	var out []string
	for name, n := range want {
		if g := got[name]; g != n {
			out = append(out, name+": "+strconv.FormatInt(n, 10)+" in the backup, "+strconv.FormatInt(g, 10)+" restored")
		}
	}
	return out
}
