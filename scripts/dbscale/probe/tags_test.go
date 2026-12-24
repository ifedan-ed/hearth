//go:build dbprobe

package probe

import (
	"fmt"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeTags measures migration 278 on 2,000 tags and 60,000 tagged
// files of 200 people, and the list of one person's tags after it, with
// and without a share of each other account's. On a test machine only, as
// in doc.go, with -run '^TestProbeTags$'.
func TestProbeTags(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 277); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	exec(t, pool, `INSERT INTO tags (name) SELECT 'tag ' || g FROM generate_series(1, 2000) g`)
	exec(t, pool, `INSERT INTO file_tags (file_id, tag_id)
		SELECT e.id, t.id FROM (SELECT id, row_number() OVER (ORDER BY id) AS n FROM fs_entries WHERE NOT is_dir) e
		JOIN tags t ON t.name = 'tag ' || (1 + e.n % 2000) WHERE e.n <= 60000`)
	exec(t, pool, `VACUUM (ANALYZE)`)
	r := &probeRead{Pool: pool}
	r.sql = `SELECT t.id, t.name, (SELECT count(*) FROM file_tags f WHERE f.tag_id = t.id)::bigint AS files FROM tags t ORDER BY lower(t.name)`
	r.measure(t, "ListTags before 278")
	start := time.Now()
	if err := db.MigrateTo(ctx, pool, 278); err != nil {
		t.Fatal(err)
	}
	t.Logf("migration 278 took %s", time.Since(start).Round(time.Millisecond))
	exec(t, pool, `INSERT INTO tag_people (user_id, tag_id, name) SELECT (SELECT min(id) FROM users), id, name FROM tags ORDER BY id LIMIT 200`)
	exec(t, pool, `VACUUM (ANALYZE) tags, file_tags, tag_people`)
	q := store.New(r)
	var user int64
	var keys, roots []string
	if err := pool.QueryRow(ctx, `SELECT min(id), ARRAY['home:' || min(id)], ARRAY[''] FROM users`).Scan(&user, &keys, &roots); err != nil {
		t.Fatal(err)
	}
	rows, err := q.VisibleTags(ctx, store.VisibleTagsParams{UserID: user, Keys: keys, Roots: roots})
	if err != nil || len(rows) < 200 {
		t.Fatalf("%d tags, %v", len(rows), err)
	}
	r.measure(t, "VisibleTags, one home", "fs_entries")
	if err := pool.QueryRow(ctx, `SELECT array_agg('home:' || id ORDER BY id), array_agg(CASE WHEN id = $1 THEN '' ELSE 'f' || id || '.txt' END ORDER BY id) FROM users`, user).Scan(&keys, &roots); err != nil {
		t.Fatal(err)
	}
	if _, err := q.VisibleTags(ctx, store.VisibleTagsParams{UserID: user, Keys: keys, Roots: roots}); err != nil {
		t.Fatal(err)
	}
	r.measure(t, "VisibleTags, a home and 199 shares", "fs_entries")
	// Home 1 as large as a heavy account's.
	exec(t, pool, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime)
		SELECT r.storage_key, 'big/' || g || '.txt', r.id, g || '.txt', false, 1000, now(), md5(g::text), 'text/plain'
		FROM generate_series(1, 30000) g JOIN fs_entries r ON r.path = '' AND r.storage_key = 'home:' || $1::text`, fmt.Sprint(user))
	exec(t, pool, `INSERT INTO file_tags (file_id, tag_id) SELECT e.id, (SELECT min(id) FROM tags) FROM fs_entries e WHERE e.path LIKE 'big/%' AND e.id % 10 = 0`)
	exec(t, pool, `VACUUM (ANALYZE) fs_entries, file_tags`)
	if _, err := q.VisibleTags(ctx, store.VisibleTagsParams{UserID: user, Keys: keys[:1], Roots: []string{""}}); err != nil {
		t.Fatal(err)
	}
	r.measure(t, "VisibleTags, a home of 30,000 files")
	if _, err := q.TaggedLibraries(ctx, keys); err != nil {
		t.Fatal(err)
	}
	r.measure(t, "TaggedLibraries")
}
