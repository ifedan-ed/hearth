//go:build dbprobe

package probe

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Capture the statement and arguments sqlc actually sent for each read.
type probeRead struct {
	*pgxpool.Pool
	sql  string
	args []any
}

func (r *probeRead) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	r.sql, r.args = sql, args
	return r.Pool.Query(ctx, sql, args...)
}

func (r *probeRead) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	r.sql, r.args = sql, args
	return r.Pool.QueryRow(ctx, sql, args...)
}

func (r *probeRead) measure(t *testing.T, name string, indexed ...string) {
	t.Helper()
	plan, _ := explain(t, r.Pool, r.sql, r.args...)
	t.Logf("%s median %.3f ms, %d buffers, %v", name, plan.ms, plan.buffers, plan.scans)
	for _, relation := range indexed {
		if slices.Contains(plan.scans, "Seq Scan "+relation) {
			t.Errorf("%s scanned %s sequentially", name, relation)
		}
	}
}

func scaleFixture(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile("../" + file + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
