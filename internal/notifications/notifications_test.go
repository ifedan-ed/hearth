package notifications_test

import (
	"testing"

	"hearth/internal/notifications"
	"hearth/internal/testenv"
)

// A notice that quotes a server's answer in another encoding is stored,
// without the bytes Postgres refuses.
func TestNotifyQuotesAnyAnswer(t *testing.T) {
	pool := testenv.Postgres(t)
	var uid int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (username, kind, password_hash, webauthn_handle)
		VALUES ('ann','user','x',sha256('ann'::bytea)) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	s := notifications.New(pool, nil, nil)
	if _, err := s.Notify(t.Context(), nil, uid, notifications.KindMail, "Not sent: Hello (550 Bo\xeete\x00 inconnue)", "/mail"); err != nil {
		t.Fatal(err)
	}
	list, _, err := s.List(t.Context(), uid, 10)
	if err != nil || len(list) != 1 || list[0].Subject != "Not sent: Hello (550 Bote inconnue)" {
		t.Fatalf("%+v %v", list, err)
	}
}
