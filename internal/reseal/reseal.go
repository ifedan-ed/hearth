// Package reseal moves every value sealed with Hearth's master key to a new
// master key (`hearth crypt reseal`, docs/manual/admin/encryption.md).
//
// Before it, the command moved only the at-rest file keys: two-factor
// secrets, mailbox, storage and backup credentials, vault keys and the rest
// became unreadable after a key change, which turned two-factor off for
// everyone. Now each package that stores a sealed value declares its column
// (secretbox.Column, beside the context it seals with), Columns lists them
// all, and reseal_test fails when the schema has a binary column that is
// neither listed nor named there as not sealed, so a new one cannot be
// missed.
package reseal

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/atrest"
	"hearth/internal/auth"
	"hearth/internal/backup"
	"hearth/internal/backup/personal"
	"hearth/internal/conferenceauth"
	"hearth/internal/conferences"
	"hearth/internal/immichlive"
	"hearth/internal/kerbsignin"
	"hearth/internal/mailapp"
	"hearth/internal/meetingsettings"
	"hearth/internal/mounts"
	"hearth/internal/office"
	"hearth/internal/passwords"
	"hearth/internal/references"
	"hearth/internal/savedpages"
	"hearth/internal/secretbox"
	"hearth/internal/shares"
	"hearth/internal/signing"
	"hearth/internal/sso"
	"hearth/internal/talk"
	"hearth/internal/talkbots"
)

// Columns is every database column sealed with the master key or a key
// derived from it.
func Columns() []secretbox.Column {
	var out []secretbox.Column
	for _, cs := range [][]secretbox.Column{
		atrest.SealedColumns, auth.SealedColumns, backup.SealedColumns, personal.SealedColumns,
		conferenceauth.SealedColumns, conferences.SealedColumns,
		immichlive.SealedColumns, mailapp.SealedColumns, meetingsettings.SealedColumns, mounts.SealedColumns, office.SealedColumns, passwords.SealedColumns,
		references.SealedColumns, savedpages.SealedColumns, shares.SealedColumns, signing.SealedColumns,
		sso.SealedColumns, kerbsignin.SealedColumns, talk.SealedColumns, talkbots.SealedColumns,
	} {
		out = append(out, cs...)
	}
	return out
}

// Count is what happened to one column's values.
type Count struct {
	Table, Column string
	// Moved were sealed with the old key and now are with the new one.
	Moved int
	// Current already opened with the new key (a second run, or a value
	// written since the new key was in use).
	Current int
	// Lost opened with neither key: damaged, or sealed with a third key.
	// They are left as they are and named, never stopping the others.
	Lost int
}

// Run moves every sealed value in cols from oldKey to newKey, in one
// transaction: a failure leaves everything as it was, and a second run
// moves nothing twice. Values that open with neither key are counted as
// Lost; the caller says so (the command exits with an error).
func Run(ctx context.Context, pool *pgxpool.Pool, cols []secretbox.Column, oldKey, newKey []byte) ([]Count, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	out := make([]Count, 0, len(cols))
	for _, c := range cols {
		n, err := column(ctx, tx, c, oldKey, newKey)
		if err != nil {
			return nil, fmt.Errorf("reseal %s.%s: %w", c.Table, c.Column, err)
		}
		out = append(out, n)
	}
	return out, tx.Commit(ctx)
}

// column moves one column's values. Rows are locked as they are read and
// written back by their place (ctid), which the lock keeps still, so a
// column needs no knowledge of its table's key.
func column(ctx context.Context, tx pgx.Tx, c secretbox.Column, oldKey, newKey []byte) (Count, error) {
	n := Count{Table: c.Table, Column: c.Column}
	oldBox, err := c.Box(oldKey)
	if err != nil {
		return n, err
	}
	newBox, err := c.Box(newKey)
	if err != nil {
		return n, err
	}
	table, col := pgx.Identifier{c.Table}.Sanitize(), pgx.Identifier{c.Column}.Sanitize()
	fields := ""
	for _, f := range c.Fields {
		fields += ", (" + f + ")::text"
	}
	rows, err := tx.Query(ctx, "SELECT ctid::text, "+col+fields+" FROM "+table+
		" WHERE "+col+" IS NOT NULL AND length("+col+") > 0 FOR UPDATE")
	if err != nil {
		return n, err
	}
	type move struct {
		at     string
		sealed []byte
	}
	var moves []move
	for rows.Next() {
		var at string
		var sealed []byte
		vals := make([]string, len(c.Fields))
		dest := []any{&at, &sealed}
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return n, err
		}
		bind, err := c.Context(vals)
		if err != nil {
			rows.Close()
			return n, fmt.Errorf("context of %s: %w", strings.Join(vals, ","), err)
		}
		if _, err := newBox.Open(sealed, bind); err == nil {
			n.Current++
			continue
		}
		plain, err := oldBox.Open(sealed, bind)
		if err != nil {
			n.Lost++
			continue
		}
		again, err := newBox.Seal(plain, bind)
		if err != nil {
			rows.Close()
			return n, err
		}
		moves = append(moves, move{at, again})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return n, err
	}
	for _, m := range moves {
		if _, err := tx.Exec(ctx, "UPDATE "+table+" SET "+col+" = $1 WHERE ctid = $2::tid", m.sealed, m.at); err != nil {
			return n, err
		}
		n.Moved++
	}
	return n, nil
}
