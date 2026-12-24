// Package lookback is the mark that makes a restored database a copy for
// looking back (docs/look-back.md): Hearth as it was one night, to read and
// never to change.
//
// The mark and the guard are both in the database. Begin writes the mark
// before a restore loads anything; Lock, after it, puts a trigger on every
// table that refuses every change. So a copy cannot be written by a
// request, a job, a command or an older Hearth that knows nothing of it,
// and none has to remember a setting. Start reads the mark (Read) and
// turns off the rest: the jobs, the outgoing connections, the file store's
// writes, the routes (internal/app).
//
// Three tables stay open, for adding only: the audit log, the audit of
// reads and the log's anchors. Who looked at what in the copy is part of
// what a copy is for.
package lookback

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Copy is what a look-back copy is of.
type Copy struct {
	// Run is the backup's run; Taken is when it began.
	Run   string    `json:"run"`
	Taken time.Time `json:"taken"`
}

// ErrRefused answers whatever a copy does not do. Every refusal a person
// sees is this one.
var ErrRefused = fault.New(403, "look_back", "This is a copy for looking back. Nothing can be changed here.")

// errUnfinished stops a start on a database whose restore was cut short.
var errUnfinished = errors.New("this database is a look-back restore that did not finish: empty it and run `hearth backup restore-server --look-back` again")

// refusedCode is the triggers' SQLSTATE: Postgres' own for a write where
// only reading is allowed.
const refusedCode = "25006"

// Refused reports whether err is the database refusing a change to a copy.
func Refused(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == refusedCode
}

// Begin marks an empty database as a look-back copy in the making, before
// anything is loaded into it. The mark has a schema of its own: the
// restore asks for an empty public one.
func Begin(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		CREATE SCHEMA look_back;
		CREATE TABLE look_back.copy (run text NOT NULL, taken timestamptz NOT NULL);
		CREATE FUNCTION look_back.refuse() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'a copy for looking back: % on % refused', TG_OP, TG_TABLE_NAME USING ERRCODE = '`+refusedCode+`';
		END $$`)
	if err != nil {
		return fmt.Errorf("marking the look-back copy: %w", err)
	}
	return nil
}

// adding are the tables that stay open for adding; what else each needs is
// refused by name. The log's sealer fills a new entry's hash in (an
// UPDATE), which the log's own trigger allows once per entry.
var adding = map[string]string{
	"audit_log":     "DELETE",
	"audit_reads":   "UPDATE OR DELETE",
	"audit_anchors": "UPDATE OR DELETE",
}

// Settle makes what Hearth makes the first time it is asked for: the rows
// of settings nobody ever opened (every query named Ensure that takes no
// argument). In a copy they could not be made any more.
func Settle(ctx context.Context, pool *pgxpool.Pool) error {
	q := reflect.ValueOf(store.New(pool))
	for i := range q.NumMethod() {
		ensure, ok := q.Method(i).Interface().(func(context.Context) error)
		if !ok || !strings.HasPrefix(q.Type().Method(i).Name, "Ensure") {
			continue
		}
		if err := ensure(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Lock closes every table of the restored database and finishes the mark,
// in one transaction. A trigger fires for each row changed, after the
// change, whose refusal takes it back: so a statement that changes nothing
// ("make this row unless it is there", which reading settings begins with)
// goes through, and one that would change anything does not.
func Lock(ctx context.Context, pool *pgxpool.Pool, c Copy) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') ORDER BY 1`)
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, t := range tables {
			events, ok := adding[t]
			if !ok {
				events = "INSERT OR UPDATE OR DELETE"
			}
			on := " ON " + pgx.Identifier{"public", t}.Sanitize()
			if _, err := tx.Exec(ctx, "CREATE TRIGGER look_back AFTER "+events+on+" FOR EACH ROW EXECUTE FUNCTION look_back.refuse();"+
				"CREATE TRIGGER look_back_truncate BEFORE TRUNCATE"+on+" FOR EACH STATEMENT EXECUTE FUNCTION look_back.refuse()"); err != nil {
				return fmt.Errorf("closing %s: %w", t, err)
			}
		}
		_, err = tx.Exec(ctx, "INSERT INTO look_back.copy (run, taken) VALUES ($1, $2)", c.Run, c.Taken)
		return err
	})
}

// Read is what the database is a copy of; nil for an ordinary one. A copy
// this program's schema is newer than is refused: bringing it up to date
// would change it.
func Read(ctx context.Context, pool *pgxpool.Pool) (*Copy, error) {
	var marked bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass('look_back.copy') IS NOT NULL").Scan(&marked); err != nil || !marked {
		return nil, err
	}
	var c Copy
	err := pool.QueryRow(ctx, "SELECT run, taken FROM look_back.copy").Scan(&c.Run, &c.Taken)
	if db.NotFound(err) {
		return nil, errUnfinished
	}
	if err != nil {
		return nil, err
	}
	latest, err := db.LatestMigration()
	if err != nil {
		return nil, err
	}
	var has int64
	if err := pool.QueryRow(ctx, "SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&has); err != nil {
		return nil, err
	}
	if has != latest {
		return nil, fmt.Errorf("this look-back copy has schema %d and this Hearth needs %d: start it with the image that restored it, or restore the backup again with this one", has, latest)
	}
	return &c, nil
}
