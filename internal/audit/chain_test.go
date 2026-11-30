package audit_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

func record(t *testing.T, ctx context.Context, pool *pgxpool.Pool, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		err := db.InTx(ctx, pool, func(q *store.Queries) error {
			return audit.Record(ctx, q, audit.Actor{ID: int64(i + 1), Name: fmt.Sprintf("user%d", i)}, audit.SigninOK,
				audit.UserTarget(int64(i+1), "user"), map[string]any{"n": i, "big": 12345678901234567, "html": "<b>&</b>", "f": 1.50})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// tamper runs SQL with the log's triggers off (a throwaway test database's
// superuser; what someone with the database's own rights could do).
func tamper(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET session_replication_role = replica"); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(ctx, "SET session_replication_role = origin")
	if _, err := conn.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func kinds(r audit.ChainReport) string {
	var k []string
	for _, p := range r.Problems {
		k = append(k, fmt.Sprintf("%s@%d", p.Kind, p.Seq))
	}
	return strings.Join(k, ",")
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestChainSealsAndVerifies: entries are sealed in order, the chain holds,
// the trigger lets a seal through once and refuses every other change, and
// each kind of tampering is found: a field changed, an entry removed from
// the middle and from the end (past an anchor), the start removed other
// than by the prune, an anchor changed, an entry left unsealed.
func TestChainSealsAndVerifies(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	c := audit.NewChain(pool, quiet())
	day := time.Date(2026, 11, 3, 0, 5, 0, 0, time.UTC) // before the day's anchor time
	c.SetClock(func() time.Time { return day })

	rep, err := c.Verify(ctx)
	if err != nil || !rep.OK || rep.Checked != 0 {
		t.Fatalf("empty: %+v %v", rep, err)
	}
	record(t, ctx, pool, 30)
	if n, err := c.Seal(ctx); err != nil || n != 30 {
		t.Fatalf("sealed %d: %v", n, err)
	}
	if n, _ := c.Seal(ctx); n != 0 {
		t.Fatalf("sealed again: %d", n)
	}
	rep, err = c.Verify(ctx)
	if err != nil || !rep.OK || rep.Checked != 30 || rep.First != 1 || rep.Last != 30 {
		t.Fatalf("verify: %+v %v", rep, err)
	}

	// The trigger: a sealed entry cannot be sealed again, changed or
	// deleted; an unsealed one cannot change a field while being sealed.
	for _, sql := range []string{
		`UPDATE audit_log SET hash = '\x00' WHERE chain_seq = 3`,
		`UPDATE audit_log SET actor_name = 'x' WHERE chain_seq = 3`,
		`DELETE FROM audit_log WHERE chain_seq = 3`,
	} {
		if _, err := pool.Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	record(t, ctx, pool, 1)
	if _, err := pool.Exec(ctx, `UPDATE audit_log SET chain_seq = 99, prev_hash = '\x00', hash = '\x00', actor_name = 'x' WHERE chain_seq IS NULL`); err == nil {
		t.Fatal("a seal that changed a field went through")
	}
	if _, err := pool.Exec(ctx, `TRUNCATE audit_log`); err == nil {
		t.Fatal("truncate went through")
	}
	if _, err := c.Seal(ctx); err != nil {
		t.Fatal(err)
	}

	// The day after, a quarter past midnight: the anchor is taken.
	c.SetClock(func() time.Time { return day.Add(24*time.Hour + 10*time.Minute) })
	record(t, ctx, pool, 2)
	if _, err := c.Seal(ctx); err != nil {
		t.Fatal(err)
	}
	anchors, err := c.Anchors(ctx)
	if err != nil || len(anchors) != 1 || anchors[0].Day != "2026-11-03" || anchors[0].Seq != 33 {
		t.Fatalf("anchors: %+v %v", anchors, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM audit_anchors`); err == nil {
		t.Fatal("an anchor deleted")
	}
	record(t, ctx, pool, 2) // 35 entries in all
	if rep, _ = c.Verify(ctx); !rep.OK || rep.Anchors != 1 || rep.Last != 35 {
		t.Fatalf("with an anchor: %+v", rep)
	}

	// A field changed: that entry's hash fails.
	tamper(t, ctx, pool, `UPDATE audit_log SET actor_name = 'someone else' WHERE chain_seq = 7`)
	if rep, _ = c.Verify(ctx); rep.OK || kinds(rep) != "changed@7" {
		t.Fatalf("changed: %+v", rep)
	}
	// Rehashed by someone who knows the rule: the next entry's link fails.
	tamper(t, ctx, pool, `UPDATE audit_log SET hash = sha256(hash) WHERE chain_seq = 7`)
	if rep, _ = c.Verify(ctx); rep.OK || !strings.Contains(kinds(rep), "changed@8") {
		t.Fatalf("rehashed: %+v", rep)
	}
	tamper(t, ctx, pool, `UPDATE audit_log SET actor_name = 'user6' WHERE chain_seq = 7`)
	tamper(t, ctx, pool, `UPDATE audit_log SET hash = (SELECT prev_hash FROM audit_log WHERE chain_seq = 8) WHERE chain_seq = 7`)
	if rep, _ = c.Verify(ctx); !rep.OK {
		t.Fatalf("put back: %+v", rep)
	}

	// An entry removed from the middle.
	tamper(t, ctx, pool, `DROP TABLE IF EXISTS kept`)
	defer tamper(t, ctx, pool, `DROP TABLE IF EXISTS kept`)
	tamper(t, ctx, pool, `CREATE TABLE kept AS SELECT * FROM audit_log WHERE chain_seq = 12`)
	tamper(t, ctx, pool, `DELETE FROM audit_log WHERE chain_seq = 12`)
	if rep, _ = c.Verify(ctx); rep.OK || kinds(rep) != "missing@12" {
		t.Fatalf("removed: %+v", rep)
	}
	tamper(t, ctx, pool, `INSERT INTO audit_log OVERRIDING SYSTEM VALUE SELECT * FROM kept`)

	// The start removed (not by the prune, which cuts at an anchor).
	tamper(t, ctx, pool, `INSERT INTO kept SELECT * FROM audit_log WHERE chain_seq <= 2`)
	tamper(t, ctx, pool, `DELETE FROM audit_log WHERE chain_seq <= 2`)
	if rep, _ = c.Verify(ctx); rep.OK || kinds(rep) != "start@3" {
		t.Fatalf("start removed: %+v", rep)
	}
	tamper(t, ctx, pool, `INSERT INTO audit_log OVERRIDING SYSTEM VALUE SELECT * FROM kept WHERE chain_seq <= 2`)

	// An anchor changed.
	tamper(t, ctx, pool, `UPDATE audit_anchors SET hash = sha256(hash)`)
	if rep, _ = c.Verify(ctx); rep.OK || kinds(rep) != "anchor@33" {
		t.Fatalf("anchor: %+v", rep)
	}
	tamper(t, ctx, pool, `UPDATE audit_anchors SET hash = (SELECT hash FROM audit_log WHERE chain_seq = 33)`)

	// The end removed back past the anchor: the anchor finds it.
	tamper(t, ctx, pool, `DELETE FROM audit_log WHERE chain_seq >= 30`)
	if rep, _ = c.Verify(ctx); rep.OK || kinds(rep) != "missing@30" {
		t.Fatalf("end removed: %+v", rep)
	}
}

// TestChainUnderConcurrentWriters: entries written in many transactions
// at once, committed in any order, with seals running beside them, are
// each sealed exactly once and the chain holds. Without the seal's lock
// two sealers would give two entries one place (the unique index refuses
// it) or fork the chain.
func TestChainUnderConcurrentWriters(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	c := audit.NewChain(pool, quiet())
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				err := db.InTx(ctx, pool, func(q *store.Queries) error {
					if err := audit.Record(ctx, q, audit.Actor{Name: "w"}, audit.SigninOK, audit.Target{}, map[string]any{"w": w, "i": i}); err != nil {
						return err
					}
					time.Sleep(time.Duration(i%3) * time.Millisecond) // commits out of id order
					return nil
				})
				if err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	for s := 0; s < 3; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				if _, err := c.Seal(ctx); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	rep, err := c.Verify(ctx)
	if err != nil || !rep.OK || rep.Checked != 320 || rep.Last != 320 {
		t.Fatalf("%+v %v", rep, err)
	}
}

// TestVerifyLines: an export's lines verify on their own, with numbers,
// HTML-like text and big integers in the details written as the export
// writes them; a line changed is found.
func TestVerifyLines(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	c := audit.NewChain(pool, quiet())
	record(t, ctx, pool, 5)
	if _, err := c.Seal(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := store.New(pool).AuditChainPage(ctx, store.AuditChainPageParams{After: 0, Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // as readaudit's export: HTML escaped, compacted
	for _, r := range rows {
		_ = enc.Encode(map[string]any{"id": r.ID, "at": r.At, "actorId": *r.ActorID, "actorName": r.ActorName, "action": r.Action,
			"targetType": r.TargetType, "targetId": r.TargetID, "targetName": r.TargetName, "ip": r.Ip, "userAgent": r.UserAgent,
			"details": json.RawMessage(r.Details), "seq": *r.ChainSeq, "prevHash": hex.EncodeToString(r.PrevHash), "hash": hex.EncodeToString(r.Hash)})
	}
	rep, first, err := audit.VerifyLines(bytes.NewReader(buf.Bytes()))
	if err != nil || !rep.OK || rep.Checked != 5 || first != strings.Repeat("0", 64) {
		t.Fatalf("%+v %q %v", rep, first, err)
	}
	bad := strings.Replace(buf.String(), `"actorName":"user2"`, `"actorName":"user9"`, 1)
	if rep, _, _ = audit.VerifyLines(strings.NewReader(bad)); rep.OK || kinds(rep) != "changed@3" {
		t.Fatalf("changed line: %+v", rep)
	}
}

// TestChainScale (AUDIT_SCALE=1): the first seal of 100,000 entries made
// before the chain existed, then a Verify of them all; prints both times
// (docs/performance.md, "The audit log's hash chain").
func TestChainScale(t *testing.T) {
	if os.Getenv("AUDIT_SCALE") == "" {
		t.Skip("AUDIT_SCALE=1")
	}
	pool := testenv.Postgres(t)
	ctx := context.Background()
	c := audit.NewChain(pool, quiet())
	if _, err := pool.Exec(ctx, `INSERT INTO audit_log (actor_id, actor_name, action, target_type, target_id, target_name, ip, user_agent, details)
		SELECT g, 'user' || g, 'signin.ok', 'user', g::text, 'user' || g, '192.0.2.1', 'Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0',
			jsonb_build_object('method', 'password', 'n', g) FROM generate_series(1, 100000) g`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	n, err := c.Seal(ctx)
	if err != nil || n != 100000 {
		t.Fatalf("%d %v", n, err)
	}
	seal := time.Since(t0)
	t0 = time.Now()
	rep, err := c.Verify(ctx)
	if err != nil || !rep.OK {
		t.Fatalf("%+v %v", rep, err)
	}
	t.Logf("100000 entries: first seal %v, verify %v", seal, time.Since(t0))
}
