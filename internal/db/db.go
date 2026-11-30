// Package db owns Hearth's Postgres: the schema (migrations/, applied with
// goose and carried inside the binary, so a deploy is one file), the SQL
// (queries/, turned into Go by sqlc into store/) and the helpers every
// module uses to open a pool and run a transaction.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"hearth/internal/db/store"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Open connects a pool and checks the database answers.
func Open(ctx context.Context, url string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	cfg.MaxConns = maxConns
	cfg.ConnConfig.Tracer = counter{}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	return pool, nil
}

// Migrations are the schema's migrations, for tests that take the schema
// to an earlier version and back (a migration's own data test).
func Migrations() (fs.FS, error) { return fs.Sub(migrations, "migrations") }

// Migrate brings the schema up to date. It holds goose's session lock (a
// Postgres advisory lock) while it does, so several instances starting at
// once apply each migration exactly once: the others wait, then find
// nothing left to do. (Without the locker they ran a migration side by
// side, and one of them failed: found by the review of sync merge 2.)
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	provider, closeFn, err := newProvider(pool)
	if err != nil {
		return err
	}
	defer closeFn()
	_, err = provider.Up(ctx)
	return err
}

// MigrateTo brings the schema up to version and no further: a restore
// loads a backup's data into the schema it was taken from
// (internal/backup/dbcopy), then Migrate takes it on.
func MigrateTo(ctx context.Context, pool *pgxpool.Pool, version int64) error {
	provider, closeFn, err := newProvider(pool)
	if err != nil {
		return err
	}
	defer closeFn()
	_, err = provider.UpTo(ctx, version)
	return err
}

// LatestMigration is the newest migration this binary carries.
func LatestMigration() (int64, error) {
	files, err := Migrations()
	if err != nil {
		return 0, err
	}
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, e := range entries {
		var v int64
		if _, err := fmt.Sscanf(e.Name(), "%d_", &v); err == nil && v > latest {
			latest = v
		}
	}
	return latest, nil
}

// newProvider is goose over pool with the session lock (see Migrate).
func newProvider(pool *pgxpool.Pool) (*goose.Provider, func(), error) {
	files, err := Migrations()
	if err != nil {
		return nil, nil, err
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, nil, err
	}
	conn := stdlib.OpenDBFromPool(pool)
	provider, err := goose.NewProvider(goose.DialectPostgres, conn, files, goose.WithSessionLocker(locker))
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return provider, func() { conn.Close() }, nil
}

// InTx runs fn in one transaction: committed when fn returns nil, rolled
// back otherwise. A change and its audit entry go through the same one, so
// neither can exist without the other.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(q *store.Queries) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return fn(store.New(tx)) })
}

// IsUniqueViolation reports whether err is Postgres refusing a duplicate
// (a taken username, a group name in use), so callers can answer 409.
func IsUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// IsCheckViolation reports whether err is a CHECK constraint refusing a
// value (a username with spaces), so callers can answer 422.
func IsCheckViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23514"
}

// IsForeignKeyViolation reports whether err is Postgres refusing a row
// whose parent is not there (a sticker for a deleted pack), so callers
// can answer 404.
func IsForeignKeyViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23503"
}

// NotFound reports whether a query found no row.
func NotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
