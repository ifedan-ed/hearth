package index

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// The word index's pending list (docs/performance.md, "Words after a
// bulk load"). Postgres's GIN indexes take new entries into a pending
// list (fastupdate) and fold them into the index later (autovacuum, or
// when the list passes gin_pending_list_limit); every search reads the
// whole list meanwhile. After a backfill or an import the list is large
// and a word search took about 400 ms instead of 30. INDEX_GIN_BENCH=1
// compares the ways out on the index's real shape: a bulk load, then
// searches; then steady saves, each followed by a search. Not in the
// suite (minutes); the choice it led to is in migration 00052.

type ginOption struct {
	name  string
	setup string // SQL run on the empty index first
	// flushEvery: gin_clean_pending_list after every this many
	// documents (0: never), as a backfill batch would.
	flushEvery int
}

func TestWordIndexPendingList(t *testing.T) {
	if os.Getenv("INDEX_GIN_BENCH") == "" {
		t.Skip("INDEX_GIN_BENCH not set")
	}
	pool := testenv.Postgres(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log})
	opts := []ginOption{
		{name: "pending list on, 4 MB (Postgres's default)", setup: `ALTER INDEX index_parts_tsv SET (fastupdate = on); ALTER INDEX index_parts_tsv RESET (gin_pending_list_limit)`},
		{name: "pending list on, 256 kB", setup: `ALTER INDEX index_parts_tsv SET (fastupdate = on, gin_pending_list_limit = 256)`},
		{name: "pending list on, cleaned every 64 documents", setup: `ALTER INDEX index_parts_tsv SET (fastupdate = on); ALTER INDEX index_parts_tsv RESET (gin_pending_list_limit)`, flushEvery: 64},
		{name: "no pending list (fastupdate off)", setup: `ALTER INDEX index_parts_tsv SET (fastupdate = off)`},
	}
	words := vocabulary()
	for _, o := range opts {
		if _, err := pool.Exec(ctx, `TRUNCATE index_docs, index_parts, index_texts CASCADE`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, o.setup); err != nil {
			t.Fatal(err)
		}
		r := rand.New(rand.NewPCG(7, 9))
		body := func() string {
			var b strings.Builder
			for range 300 {
				b.WriteString(words[int(float64(len(words))*r.Float64()*r.Float64()*r.Float64())] + " ")
			}
			return b.String()
		}
		save := func(d int) time.Duration {
			hash := sha256.Sum256(binary.BigEndian.AppendUint64(nil, uint64(d)))
			text := strings.Join([]string{body(), body(), body(), body()}, "\n\n")
			begin := time.Now()
			if err := s.storeParts(ctx, addText(hash[:]), text); err != nil {
				t.Fatal(err)
			}
			if _, err := s.q.PutIndexDoc(ctx, putDoc(d, hash[:])); err != nil {
				t.Fatal(err)
			}
			if o.flushEvery > 0 && (d+1)%o.flushEvery == 0 {
				if _, err := pool.Exec(ctx, `SELECT gin_clean_pending_list('index_parts_tsv')`); err != nil {
					t.Fatal(err)
				}
			}
			return time.Since(begin)
		}
		f := newFilter([]Area{{Scope: "bench:1"}}, Query{})
		search := func() time.Duration {
			q := strings.Join([]string{words[r.IntN(len(words))], words[r.IntN(len(words))], words[r.IntN(300)]}, " ")
			begin := time.Now()
			if _, err := s.wordParts(ctx, f, q); err != nil {
				t.Fatal(err)
			}
			return time.Since(begin)
		}
		pct := func(ds []time.Duration, p int) time.Duration {
			slices.Sort(ds)
			return ds[len(ds)*p/100].Round(100 * time.Microsecond)
		}
		// The bulk load: 2 500 documents, 10 000 parts, as a backfill
		// writes them; statistics as autovacuum would leave them, the
		// pending list as the load leaves it.
		begin := time.Now()
		for d := range 2500 {
			save(d)
		}
		bulk := time.Since(begin)
		if _, err := pool.Exec(ctx, `ANALYZE index_parts`); err != nil {
			t.Fatal(err)
		}
		s.terms.at = time.Time{}
		var after []time.Duration
		for range 40 {
			after = append(after, search())
		}
		// Steady saves, each followed by a search.
		var saves, steady []time.Duration
		for d := 2500; d < 2700; d++ {
			saves = append(saves, save(d))
			steady = append(steady, search())
		}
		t.Logf("%s: bulk %v (%.0f documents/s); search after it p50 %v p95 %v; save p50 %v p95 %v; search among saves p50 %v p95 %v",
			o.name, bulk.Round(time.Second), 2500/bulk.Seconds(), pct(after, 50), pct(after, 95),
			pct(saves, 50), pct(saves, 95), pct(steady, 50), pct(steady, 95))
	}
}
