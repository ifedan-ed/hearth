package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestFromRelease111 takes a database of the published version 1.1.1 (up to
// migration 291), with rows in the tables the later migrations change, to
// today's schema and back: what a person or an administrator saved is
// there after both, and the one backup target becomes the first place.
func TestFromRelease111(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, next := provider(t, pool, "_meetings_removed.sql")
	if _, err := p.DownTo(ctx, next-1); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO users (username, display_name, password_hash, webauthn_handle) VALUES ('ana', 'Ana', 'x', sha256('ana')), ('bo.b@x', 'Bo', 'x', sha256('bo'))`,
		`INSERT INTO users (username, kind, password_hash, webauthn_handle) VALUES ('g1', 'guest', 'x', sha256('g1'))`,
		`INSERT INTO groups (name) VALUES ('Family')`,
		`INSERT INTO backup_settings (id, kind, params, secret_sealed, hour) VALUES (true, 's3', '{"bucket": "b"}', '\x0102', 5)
		 ON CONFLICT (id) DO UPDATE SET kind = 's3', params = EXCLUDED.params, secret_sealed = EXCLUDED.secret_sealed, hour = 5`,
		`INSERT INTO backup_runs (kind, state, run_ref, report, error) VALUES ('backup', 'done', 'r1', '{"run": "r1", "bytes": 7}', ''),
		 ('backup', 'failed', '', '{}', 'no room'), ('test', 'done', 'r1', '{"read": 3}', '')`,
		`INSERT INTO talk_rooms (kind, name, standard) VALUES ('group', 'Trip', true)`,
		// Reminders: past and quiet, coming and quiet, coming with its job.
		`INSERT INTO pim_collections (owner_id, kind, uri, name) SELECT id, 'calendar', 'home', 'Home' FROM users WHERE username = 'ana'`,
		`INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size) SELECT c.id, u || '.ics', u, 'e', 'VEVENT', 'x', 1
		 FROM pim_collections c, unnest(ARRAY['past', 'coming', 'waiting']) u WHERE c.uri = 'home'`,
		`INSERT INTO pim_alarms (object_id, user_id, fire_at, occurrence, action)
		 SELECT o.id, c.owner_id, now() + CASE o.uid WHEN 'past' THEN -interval '3 days' ELSE interval '1 day' END, now(), 'display'
		 FROM pim_objects o JOIN pim_collections c ON c.id = o.collection_id WHERE c.uri = 'home'`,
		`INSERT INTO jobs (kind, key, payload, run_at) SELECT 'pim.alarm', 'obj:' || id, '{"object": 0}', now() + interval '1 day' FROM pim_objects WHERE uid = 'waiting'`,
		`INSERT INTO sign_requests (owner_id, file_id, folder, name, status, doc, doc_sha256, original_sha256, remind_days)
		 SELECT id, 1, '/', v.n, v.s, '', '', '', v.d FROM users, (VALUES ('asks', 'active', 3), ('silent', 'active', 0), ('over', 'completed', 3)) v(n, s, d)
		 WHERE username = 'ana'`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// kept is what must be the same before, after going up and after going
	// back; the runs' reports are only added to.
	kept := func() string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, `SELECT concat_ws(' ', (SELECT string_agg(username || '=' || kind, ',' ORDER BY id) FROM users),
			(SELECT string_agg(name, ',') FROM groups), (SELECT concat_ws(',', kind, params, secret_sealed, hour) FROM backup_settings),
			(SELECT string_agg(concat_ws(',', kind, state, run_ref, report - 'places', error), ';' ORDER BY id) FROM backup_runs),
			(SELECT string_agg(concat_ws(',', kind, name, standard), ';') FROM talk_rooms))`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := kept()
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if now := kept(); now != before {
		t.Fatalf("after going up:\n%s\nwas\n%s", now, before)
	}
	var place string
	if err := pool.QueryRow(ctx, `SELECT concat_ws(' ', name, kind, params, secret_sealed, last_ok_at IS NOT NULL) FROM backup_places`).Scan(&place); err != nil {
		t.Fatal(err)
	}
	if place != `S3 s3 {"bucket": "b"} \x0102 t` {
		t.Fatalf("the backup's place: %s", place)
	}
	// Every reminder waits again, once, and none for a time that went by.
	waiting := func() string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, `SELECT concat_ws(' ', (SELECT string_agg(concat_ws(',', o.uid, (j.payload->>'object')::bigint = o.id,
				j.run_at = a.fire_at, a.fire_at > now() - interval '1 minute'), ' ' ORDER BY o.id)
				FROM jobs j JOIN pim_objects o ON j.key = 'obj:' || o.id JOIN pim_alarms a ON a.object_id = o.id WHERE j.kind = 'pim.alarm'),
			(SELECT string_agg(concat_ws(',', r.name, (j.payload->>'request')::bigint = r.id, j.run_at > now() + interval '71 hours'), ' ')
				FROM jobs j JOIN sign_requests r ON j.key = r.id::text WHERE j.kind = 'signing.remind'))`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	const again = "past,t,t,t coming,t,t,t waiting,f,f,t asks,t,t"
	if got := waiting(); got != again {
		t.Fatalf("reminders waiting: %s, want %s", got, again)
	}
	if _, err := p.DownTo(ctx, next-1); err != nil {
		t.Fatal(err)
	}
	if now := kept(); now != before {
		t.Fatalf("after going back:\n%s\nwas\n%s", now, before)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := waiting(); got != again {
		t.Fatalf("after going up again: %s, want %s", got, again)
	}
}
