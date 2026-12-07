package mailapp

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"hearth/internal/jmap"
	"hearth/internal/pim"
	"hearth/internal/testenv"
)

// Other contacts from what the watcher sees (arrivals.go noteArrivals),
// on a real Postgres and Valkey: a sent message counts once however often
// it is seen (created in Drafts, moved to Sent, flagged), old sent mail
// counts nobody, and an answer from someone kept moves them up without
// counting.
func TestSentMailCountedOnce(t *testing.T) {
	pool, kvc := testenv.Postgres(t), testenv.Valkey(t)
	ctx := context.Background()
	s := New(Deps{Pool: pool, KV: kvc, PIM: pim.New(pim.Deps{Pool: pool, Log: slog.Default()}), Log: slog.Default()})
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, display_name, password_hash, webauthn_handle)
		VALUES ('ada', 'ada@example.org', 'Ada', 'x', sha256('ada'::bytea)) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	var acct int64
	if err := pool.QueryRow(ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
		VALUES ($1, 'jmap', 'password', 'https://mail.test', 'ada@mail.test', '\x00', true) RETURNING id`, uid).Scan(&acct); err != nil {
		t.Fatal(err)
	}
	a := MailAccount{ID: acct, Username: "ada@mail.test", userID: uid}
	roles := map[string]string{"in": "inbox", "out": "sent", "drafts": "drafts"}
	own := map[string]bool{"ada@mail.test": true}
	now := time.Now().UTC().Format(time.RFC3339)
	msg := func(id, box, received string, to ...string) jmap.Email {
		e := jmap.Email{ID: id, MailboxIDs: map[string]bool{box: true}, ReceivedAt: received}
		for _, x := range to {
			e.To = append(e.To, jmap.Address{Name: "", Email: x})
		}
		return e
	}
	uses := func(email string) int {
		var n int
		err := pool.QueryRow(ctx, `SELECT uses FROM mail_other_contacts WHERE user_id = $1 AND email = $2`, uid, email).Scan(&n)
		if err != nil {
			return 0
		}
		return n
	}

	// Written in Drafts: nothing. Moved to Sent: counted. Flagged later and
	// seen again: not counted again.
	s.noteArrivals(ctx, a, roles, []jmap.Email{msg("m1", "drafts", now, "bo@example.net")}, nil, own)
	if uses("bo@example.net") != 0 {
		t.Fatal("a draft counted")
	}
	s.noteArrivals(ctx, a, roles, nil, []jmap.Email{msg("m1", "out", now, "bo@example.net", "ada@mail.test", "ADA@example.org")}, own)
	s.noteArrivals(ctx, a, roles, nil, []jmap.Email{msg("m1", "out", now, "bo@example.net")}, own)
	if n := uses("bo@example.net"); n != 1 {
		t.Fatalf("one message counted %d times", n)
	}
	if uses("ada@mail.test") != 0 || uses("ada@example.org") != 0 {
		t.Fatal("mail to herself kept")
	}
	// A second message created straight in Sent (a phone, a desktop program).
	s.noteArrivals(ctx, a, roles, []jmap.Email{msg("m2", "out", now, "Bo@Example.net")}, nil, own)
	if n := uses("bo@example.net"); n != 2 {
		t.Fatalf("two messages: %d", n)
	}
	// Old sent mail showing up (moved back from the archive): nobody.
	old := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	s.noteArrivals(ctx, a, roles, nil, []jmap.Email{msg("m0", "out", old, "old@example.net")}, own)
	if uses("old@example.net") != 0 {
		t.Fatal("an old message counted")
	}

	// Bo answers: last used moves, uses stays.
	if _, err := pool.Exec(ctx, `UPDATE mail_other_contacts SET last_used = now() - interval '9 days' WHERE user_id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	in := msg("r1", "in", now)
	in.From = []jmap.Address{{Email: "BO@example.net"}}
	s.noteArrivals(ctx, a, roles, []jmap.Email{in}, nil, own)
	var fresh bool
	if err := pool.QueryRow(ctx, `SELECT last_used > now() - interval '1 minute' FROM mail_other_contacts WHERE user_id = $1 AND email = 'bo@example.net'`, uid).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("answer did not move bo up: %v %v", fresh, err)
	}
	if n := uses("bo@example.net"); n != 2 {
		t.Fatalf("an answer counted as written to: %d", n)
	}
}
