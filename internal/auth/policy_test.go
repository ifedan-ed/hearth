package auth

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestLimitsNotReadAreNoLimits: a database that does not answer is an
// error, never "no limits": the session would keep that answer until the
// next policy change.
func TestLimitsNotReadAreNoLimits(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=2")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if lim, err := (&Service{pool: pool}).limitsFor(t.Context(), 7); err == nil {
		t.Fatalf("limits without a database: %+v", lim)
	}
}
