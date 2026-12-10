package db_test

import (
	"context"
	"crypto/sha256"
	"testing"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// A part's words are computed by Postgres from its heading and body (the
// heading weighted B, the body D, English), so no writer can leave them
// out or get them wrong, and a dump or backup carries the text once.
func TestIndexPartsWordsAreGenerated(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	q := store.New(pool)
	hash := sha256.Sum256([]byte("a text"))
	if err := q.AddIndexText(ctx, store.AddIndexTextParams{Hash: hash[:], State: "ready"}); err != nil {
		t.Fatal(err)
	}
	if err := q.AddIndexParts(ctx, store.AddIndexPartsParams{Hash: hash[:],
		Headings: []string{"Budgets", ""}, Bodies: []string{"The invoices were paid.", "Nothing about money here."}}); err != nil {
		t.Fatal(err)
	}
	var generated string
	if err := pool.QueryRow(ctx, `SELECT attgenerated::text FROM pg_attribute WHERE attrelid = 'index_parts'::regclass AND attname = 'tsv'`).
		Scan(&generated); err != nil {
		t.Fatal(err)
	}
	if generated != "s" {
		t.Errorf("index_parts.tsv is not a stored generated column (attgenerated %q)", generated)
	}
	var words string
	if err := pool.QueryRow(ctx, `SELECT tsv::text FROM index_parts WHERE hash = $1 AND n = 0`, hash[:]).Scan(&words); err != nil {
		t.Fatal(err)
	}
	if want := `'budget':1B 'invoic':3 'paid':5`; words != want {
		t.Errorf("the first part's words = %s; want %s", words, want)
	}
	// The word search's own read finds the part by a word of its heading
	// and by one of its body, and not the other part.
	for _, word := range []string{"budget", "invoice"} {
		rows, err := pool.Query(ctx, `SELECT n FROM index_parts WHERE tsv @@ to_tsquery('english', $1)`, word)
		if err != nil {
			t.Fatal(err)
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[int32])
		if err != nil {
			t.Fatal(err)
		}
		if len(found) != 1 || found[0] != 0 {
			t.Errorf("parts holding %q = %v; want the first only", word, found)
		}
	}
}
