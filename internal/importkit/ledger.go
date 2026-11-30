package importkit

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
)

// Record is one thing an earlier run copied (table import_items).
type Record struct {
	SourceID  string
	SourceTag string
	// Target is the Hearth object made: a collection id, an object's
	// address, a page id, a path, a file's id.
	Target string
	// TargetTag is Hearth's etag right after the copy; "" while the copy
	// is still being written (an interrupted run).
	TargetTag string
}

// Pending says the copy was begun and not finished.
func (r Record) Pending() bool { return r.TargetTag == "" }

// Ledger is what earlier runs of one importer copied into one account
// from one source. Each kind's records are read once per run; every copy
// is recorded as begun before it is written and as done after, so an
// interrupted run is finished by the next. The ledger outlives what it
// records: a copy the person deleted is remembered, and not made again.
type Ledger struct {
	q        *store.Queries
	importer string
	user     int64
	source   string
}

// NewLedger is the ledger of importer ("nextcloud", "immich") for one
// account and source (an instance and its account there: two sources
// never mix their records).
func NewLedger(pool *pgxpool.Pool, importer string, user int64, source string) *Ledger {
	return &Ledger{q: store.New(pool), importer: importer, user: user, source: source}
}

// All reads a kind's records by source id.
func (l *Ledger) All(ctx context.Context, kind string) (map[string]Record, error) {
	rows, err := l.q.ImportItems(ctx, store.ImportItemsParams{Importer: l.importer, UserID: l.user, Source: l.source, Kind: kind})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Record, len(rows))
	for _, r := range rows {
		out[r.SourceID] = Record{SourceID: r.SourceID, SourceTag: r.SourceTag, Target: r.Target, TargetTag: r.TargetTag}
	}
	return out, nil
}

// Put records a copy (TargetTag "" while it is being made).
func (l *Ledger) Put(ctx context.Context, kind string, r Record) error {
	return l.q.ImportPut(ctx, store.ImportPutParams{Importer: l.importer, UserID: l.user, Source: l.source, Kind: kind,
		SourceID: r.SourceID, SourceTag: r.SourceTag, Target: r.Target, TargetTag: r.TargetTag})
}
