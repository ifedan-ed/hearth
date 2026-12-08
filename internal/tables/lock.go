package tables

import (
	"context"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Rows and columns written at once. A write of rows reads the table's
// columns and checks each value against them; a change of columns
// (deleted, choices changed, a kind changed by a form) rewrites or
// drops values under them. Without a lock the two could cross: a form
// answer that read its columns, then a column deleted and its values
// dropped, then the answer written with a value under the deleted
// column's key, where a later column of the same name (and key) would
// have shown it. So every write of rows takes the table for rows
// (FOR KEY SHARE: writers do not wait on each other) before it reads
// the columns, and every change of columns takes it for columns (FOR
// UPDATE: it waits for the writers in flight, and they for it). Both
// take the table before any row, so neither waits on the other in a
// circle (docs/decisions.md, "Rows and columns written at once").

// LockForRows takes table for a write of its rows, in q's transaction,
// before the columns are read (a form's answer, internal/forms, compares
// them with the ones it built the answer from).
func LockForRows(ctx context.Context, q *store.Queries, table int64) error {
	_, err := q.LockTableForRows(ctx, table)
	if db.NotFound(err) {
		return fault.NotFound
	}
	return err
}

// lockForColumns takes table for a change of its columns, in q's
// transaction, before the columns are read.
func lockForColumns(ctx context.Context, q *store.Queries, table int64) error {
	_, err := q.LockTableForColumns(ctx, table)
	if db.NotFound(err) {
		return fault.NotFound
	}
	return err
}
