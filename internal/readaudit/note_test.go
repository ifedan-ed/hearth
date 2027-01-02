package readaudit

import (
	"log/slog"
	"strings"
	"testing"

	"hearth/internal/testenv"
)

// One read with an odd name or id does not take the others written with it
// along: what Postgres refuses in a text is left out of it.
func TestOddNamesDropNoReads(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, kind, password_hash, webauthn_handle)
		VALUES ('ann','user','x',sha256('ann'::bytea)) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	s := New(pool, slog.Default(), nil)
	s.Everyone()
	s.Note(ctx, uid, KindMail, "1/plain", "plain", Opened)
	s.Note(ctx, uid, KindMail, "1/name", "a\x00b", Downloaded)
	s.Note(ctx, uid, KindMail, "1/\x00id", "", Opened)
	s.Note(ctx, uid, KindEvent, "7", "x"+strings.Repeat("é", 400), Opened)
	s.Flush(ctx)
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM audit_reads WHERE user_id = $1", uid).Scan(&n); err != nil || n != 4 {
		t.Fatalf("%d reads written of 4: %v", n, err)
	}
}
