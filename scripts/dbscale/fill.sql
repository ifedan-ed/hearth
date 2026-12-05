-- fill.sql: a made-up Hearth of realistic size, written straight into a
-- throwaway test database, for measuring queries and Postgres settings
-- (docs/performance.md, "The database at scale"). Never a live database:
-- scripts/dbscale/run.sh refuses anything but a local container.
--
-- What it makes, on top of the accounts that already exist (it adds
-- accounts up to 200; the first account is the heavy one):
--   - 100,000 files in folders three deep, skewed like a real server:
--     account 1 has 30,000 (8,000 of them in one camera folder), accounts
--     2 to 11 have 4,000 each, the other 189 about 160 each
--   - every row numbered for the sync feed (change_seq, fs_feed_heads)
--   - 20 groups and 10 teams; 5,000 shares (to people, groups, teams and
--     links), most of the shares to a person already placed
--   - 300,000 activity rows, 30,000 finished jobs and 3,000 waiting in
--     lanes, 50,000 feed markers, 20,000 notifications, 5,000
--     favourites, a version per file, 5,000 trash rows
--   - 3,000 Notes pages (Notebooks/<book>/<section>/<page>.md) with words
--   - 20,000 indexed documents of three parts each, for the word search
--
-- Rows only, no bytes in the storage: measure through run.sh, not the
-- server. A listing through Hearth checks the storage and removes the rows
-- whose files are not there (a first listing of the heavy account took
-- 115 s and left its home empty).
--
-- Names come from a small word list, so name and word searches find a
-- realistic share of rows. random() is seeded: the same database each run.
\set ON_ERROR_STOP on
SELECT setseed(0.42);

BEGIN;

CREATE TEMP TABLE words(w) AS
SELECT unnest(string_to_array(
  'report budget invoice meeting notes summary project plan draft final review contract letter photo holiday '
  'family school thesis chapter slides lecture minutes agenda receipt tax return insurance medical scan '
  'paediatrics cardiology echo protocol guideline audit poster abstract manuscript figure table data export '
  'backup archive music lagos abuja london garden recipe kitchen travel ticket passport visa bank statement',
  ' ')) ;
CREATE TEMP TABLE w AS SELECT row_number() OVER () AS i, w FROM words;
CREATE FUNCTION pg_temp.word(n bigint) RETURNS text LANGUAGE sql IMMUTABLE AS
  $$ SELECT w FROM w WHERE i = 1 + (abs(n) % (SELECT count(*) FROM w)) $$;

-- --------------------------------------------------------------- people --
INSERT INTO users (username, display_name, password_hash, webauthn_handle)
SELECT 'user' || g, 'User ' || g, 'x', sha256(('handle' || g)::bytea)
FROM generate_series((SELECT count(*) + 1 FROM users), 200) g;

-- How many files each account gets.
CREATE TEMP TABLE plan AS
SELECT id AS uid, 'home:' || id AS key,
       CASE WHEN rn = 1 THEN 30000 WHEN rn <= 11 THEN 4000 ELSE 160 END AS nfiles
FROM (SELECT id, row_number() OVER (ORDER BY id) rn FROM users) u;

-- ------------------------------------------------------------- the tree --
-- Root, eight top folders, then subfolders of about 25 files each.
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag)
SELECT key, '', NULL, '', true, now(), md5(key) FROM plan;

CREATE TEMP TABLE tops(t, name) AS VALUES
  (1, 'Documents'), (2, 'Photos'), (3, 'Projects'), (4, 'Music'), (5, 'Archive'), (6, 'Work'), (7, 'School'), (8, 'Shared');
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag)
SELECT p.key, t.name, r.id, t.name, true, now() - random() * interval '400 days', md5(p.key || t.name)
FROM plan p JOIN fs_entries r ON r.storage_key = p.key AND r.path = '' CROSS JOIN tops t;

CREATE TEMP TABLE subs AS
SELECT p.uid, p.key, t.name AS top, s AS n,
       initcap(pg_temp.word(s * 7 + t.t)) || ' ' || (2019 + s % 8) AS name
FROM plan p CROSS JOIN tops t
CROSS JOIN LATERAL generate_series(1, greatest(1, p.nfiles / 25 / 8)) s;
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag)
SELECT s.key, s.top || '/' || s.name || ' ' || s.n, f.id, s.name || ' ' || s.n, true,
       now() - random() * interval '400 days', md5(s.key || s.top || s.n)
FROM subs s JOIN fs_entries f ON f.storage_key = s.key AND f.path = s.top;

-- The heavy account's camera folder: one folder of 8,000.
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag)
SELECT p.key, 'Photos/Camera', f.id, 'Camera', true, now(), md5('camera')
FROM plan p JOIN fs_entries f ON f.storage_key = p.key AND f.path = 'Photos' WHERE p.uid = (SELECT min(uid) FROM plan);

-- Files: each account's spread over its subfolders (the camera folder
-- takes 8,000 of the heavy account's).
CREATE TEMP TABLE dirs AS
SELECT f.id, f.storage_key, f.path, row_number() OVER (PARTITION BY f.storage_key ORDER BY f.id) - 1 AS k,
       count(*) OVER (PARTITION BY f.storage_key) AS nd
FROM fs_entries f WHERE f.is_dir AND f.path LIKE '%/%' AND f.path <> 'Photos/Camera';
CREATE INDEX ON dirs (storage_key, k);

CREATE TEMP TABLE exts(e, mime) AS VALUES
  ('pdf', 'application/pdf'), ('docx', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'),
  ('xlsx', 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'), ('jpg', 'image/jpeg'),
  ('png', 'image/png'), ('md', 'text/markdown'), ('txt', 'text/plain'), ('mp3', 'audio/mpeg'),
  ('pptx', 'application/vnd.openxmlformats-officedocument.presentationml.presentation'), ('heic', 'image/heic');
CREATE TEMP TABLE ex AS SELECT row_number() OVER () - 1 AS i, e, mime FROM exts;

INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime, content_hash)
SELECT d.storage_key, d.path || '/' || nm, d.id, nm, false, (random() * 5e6)::bigint,
       now() - (random() ^ 2) * interval '5 years', md5(d.storage_key || g), x.mime,
       CASE WHEN g % 10 <> 0 THEN sha256(int8send(g) || convert_to(d.storage_key, 'UTF8')) END
FROM plan p
CROSS JOIN LATERAL generate_series(1, p.nfiles - CASE WHEN p.uid = (SELECT min(uid) FROM plan) THEN 8000 ELSE 0 END) g
JOIN dirs d ON d.storage_key = p.key AND d.k = g % d.nd
JOIN ex x ON x.i = g % 10
CROSS JOIN LATERAL (SELECT initcap(pg_temp.word(g * 31 + p.uid)) || ' ' || pg_temp.word(g * 17 + 3) || ' ' || g || '.' || x.e AS nm) n;

INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime, content_hash)
SELECT f.storage_key, 'Photos/Camera/IMG_' || lpad(g::text, 5, '0') || '.jpg', f.id, 'IMG_' || lpad(g::text, 5, '0') || '.jpg', false,
       (2e6 + random() * 4e6)::bigint, now() - (g::float / 8000) * interval '3 years', md5('cam' || g), 'image/jpeg',
       sha256(convert_to('cam' || g, 'UTF8'))
FROM fs_entries f CROSS JOIN generate_series(1, 8000) g WHERE f.path = 'Photos/Camera';

-- Folder sizes, then the sync feed's numbers: one per row, in id order,
-- per storage, and each storage's head at its last number.
UPDATE fs_entries d SET size = s.total
FROM (SELECT parent_id, sum(size) total FROM fs_entries GROUP BY parent_id) s WHERE s.parent_id = d.id;
UPDATE fs_entries f SET change_seq = r.n, placed_seq = r.n
FROM (SELECT id, row_number() OVER (PARTITION BY storage_key ORDER BY id) n FROM fs_entries) r WHERE r.id = f.id;
INSERT INTO fs_feed_heads (storage_key, seq)
SELECT storage_key, max(change_seq) FROM fs_entries GROUP BY storage_key
ON CONFLICT (storage_key) DO UPDATE SET seq = EXCLUDED.seq;

-- Markers of things moved or deleted (the feed reads them past a cursor).
INSERT INTO fs_gone (storage_key, seq, entry_id, reason, before_chain, at)
SELECT p.key, h.seq + g, 10000000 + g, (ARRAY['trashed', 'deleted', 'moved'])[1 + g % 3], ARRAY[g::bigint], now() - random() * interval '60 days'
FROM plan p JOIN fs_feed_heads h ON h.storage_key = p.key
CROSS JOIN LATERAL generate_series(1, 50000 * p.nfiles / 100000) g;
UPDATE fs_feed_heads h SET seq = m.seq FROM (SELECT storage_key, max(seq) seq FROM fs_gone GROUP BY 1) m
WHERE m.storage_key = h.storage_key AND m.seq > h.seq;

-- ------------------------------------------------- groups, teams, shares --
INSERT INTO groups (name) SELECT 'Group ' || g FROM generate_series(1, 20) g;
INSERT INTO group_members (group_id, user_id)
SELECT DISTINCT g.id, 1 + (abs(hashint8(g.id * 100 + k)) % 200) FROM groups g CROSS JOIN generate_series(1, 10) k
ON CONFLICT DO NOTHING;
INSERT INTO teams (name) SELECT 'Team ' || g FROM generate_series(1, 10) g;
INSERT INTO team_members (team_id, user_id, role)
SELECT DISTINCT t.id, 1 + (abs(hashint8(t.id * 1000 + k)) % 200), 'member' FROM teams t CROSS JOIN generate_series(1, 8) k
ON CONFLICT DO NOTHING;
-- The heavy account belongs to some of each.
INSERT INTO group_members (group_id, user_id) SELECT id, (SELECT min(uid) FROM plan) FROM groups WHERE id % 4 = 0 ON CONFLICT DO NOTHING;
INSERT INTO team_members (team_id, user_id, role) SELECT id, (SELECT min(uid) FROM plan), 'member' FROM teams WHERE id % 3 = 0 ON CONFLICT DO NOTHING;

CREATE TEMP TABLE shareable AS
SELECT f.id, p.uid, row_number() OVER (ORDER BY random()) rn
FROM fs_entries f JOIN plan p ON p.key = f.storage_key WHERE f.path <> '' AND (f.is_dir OR random() < 0.05);
INSERT INTO shares (owner_id, file_id, share_type, with_user_id, with_group_id, with_team_id, permissions, token, created_at)
SELECT s.uid, s.id, t.kind,
       CASE WHEN t.kind = 'user' THEN 1 + (s.uid + s.rn) % 200 END,
       CASE WHEN t.kind = 'group' THEN (SELECT min(id) FROM groups) + s.rn % 20 END,
       CASE WHEN t.kind = 'team' THEN (SELECT min(id) FROM teams) + s.rn % 10 END,
       CASE WHEN t.kind = 'link' THEN 1 ELSE 31 END,
       CASE WHEN t.kind = 'link' THEN md5('tok' || s.rn) END,
       now() - random() * interval '300 days'
FROM shareable s
CROSS JOIN LATERAL (SELECT CASE WHEN s.rn % 10 < 6 THEN 'user' WHEN s.rn % 10 = 6 THEN 'group' WHEN s.rn % 10 = 7 THEN 'team' ELSE 'link' END AS kind) t
WHERE s.rn <= 5000 AND NOT (t.kind = 'user' AND 1 + (s.uid + s.rn) % 200 = s.uid);
INSERT INTO share_mounts (share_id, user_id, path)
SELECT s.id, s.with_user_id, 'Shared with me/' || e.name || ' ' || s.id
FROM shares s JOIN fs_entries e ON e.id = s.file_id WHERE s.share_type = 'user' AND s.id % 10 < 7;

-- ------------------------------------------------- activity, jobs, misc --
INSERT INTO activities (at, actor_id, action, file_id, name, path, user_ids)
SELECT now() - (g::float / 300000) * interval '365 days', u.uid,
       (ARRAY['created', 'changed', 'deleted', 'shared', 'moved'])[1 + g % 5],
       -- Nearly every row names a file, as on live (ids in the files' range).
       CASE WHEN g % 50 <> 0 THEN 7000 + g % 100000 END,
       pg_temp.word(g) || '.pdf', 'Documents/' || pg_temp.word(g) || '.pdf',
       CASE WHEN g % 7 = 0 THEN ARRAY[u.uid, 1 + (u.uid + g) % 200] ELSE ARRAY[u.uid] END
FROM generate_series(300000, 1, -1) g
-- Skewed like the files: a third of the rows are the heavy account's.
CROSS JOIN LATERAL (SELECT CASE WHEN g % 3 = 0 THEN (SELECT min(uid) FROM plan) ELSE 1 + g % 200 END AS uid) u;

INSERT INTO jobs (kind, key, payload, run_at, state, finished_at, lane, priority, created_at)
SELECT (ARRAY['index.file', 'scan.file', 'preview.make', 'mail.sync'])[1 + g % 4], 'k' || g, '{}',
       now() - g * interval '20 seconds', 'done', now() - g * interval '20 seconds', '', 0, now() - g * interval '20 seconds'
FROM generate_series(1, 30000) g;
INSERT INTO jobs (kind, key, payload, run_at, state, lane, priority)
SELECT 'photo.stage', 'p' || g, '{}', now() + (g % 50) * interval '1 minute', 'pending',
       (ARRAY['photos-thumb', 'photos-meta', 'index'])[1 + g % 3], g % 3
FROM generate_series(1, 3000) g;

INSERT INTO notifications (user_id, kind, subject, created_at, read_at)
SELECT 1 + g % 200, 'share', 'Shared ' || pg_temp.word(g), now() - random() * interval '200 days',
       CASE WHEN g % 3 <> 0 THEN now() END
FROM generate_series(1, 20000) g;

INSERT INTO favourites (user_id, file_id)
SELECT p.uid, f.id FROM fs_entries f JOIN plan p ON p.key = f.storage_key
WHERE f.id % 20 = 0 AND f.path <> '' LIMIT 5000;

INSERT INTO file_versions (file_id, version_id, size, mtime, author_id)
SELECT f.id, 1, f.size, f.mtime, p.uid FROM fs_entries f JOIN plan p ON p.key = f.storage_key WHERE NOT f.is_dir;

INSERT INTO trash_items (owner_key, original_path, name, is_dir, size, deleted_at, deleted_by)
SELECT p.key, 'Documents/old ' || g, 'old ' || g, false, 1000, now() - random() * interval '30 days', p.uid
FROM generate_series(1, 5000) g JOIN plan p ON p.uid = 1 + g % 200;

-- ---------------------------------------------------------------- notes --
-- 3,000 pages: 1,000 in the heavy account, the rest spread over ten more.
CREATE TEMP TABLE nb AS
SELECT p.uid, p.key, g,
       'Notebooks/' || CASE WHEN g % 2 = 0 THEN 'Clinic' ELSE 'Research' END || '/Section ' || (g % 6) || '/Page ' || g || '.md' AS path
FROM plan p CROSS JOIN LATERAL generate_series(1, CASE WHEN p.uid = (SELECT min(uid) FROM plan) THEN 1000 WHEN p.uid <= (SELECT min(uid) FROM plan) + 10 THEN 200 ELSE 0 END) g;
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime)
SELECT nb.key, nb.path, r.id, 'Page ' || nb.g || '.md', false, 2000, now() - random() * interval '200 days', md5(nb.path || nb.uid), 'text/markdown'
FROM nb JOIN fs_entries r ON r.storage_key = nb.key AND r.path = '';
INSERT INTO note_pages (id, file_id, title, body, etag, updated_at, updated_by)
SELECT 'pg' || lpad(e.id::text, 10, '0'), e.id, initcap(pg_temp.word(e.id)) || ' ' || pg_temp.word(e.id * 3) || ' ' || e.id,
       (SELECT string_agg(pg_temp.word(e.id * 13 + k), ' ') FROM generate_series(1, 300) k), e.etag,
       now() - random() * interval '200 days', (SELECT uid FROM plan WHERE key = e.storage_key)
FROM fs_entries e WHERE e.path LIKE 'Notebooks/%/%/%.md';

-- ------------------------------------------------------- content index --
-- 20,000 documents (the files of the first eleven accounts), three parts
-- each of about 150 words, under the same text search setting the index
-- uses (internal/index).
CREATE TEMP TABLE idocs AS
SELECT f.id, f.storage_key, f.path, f.name, f.mime, f.mtime, f.size, f.etag, sha256(convert_to('doc' || f.id, 'UTF8')) AS hash
FROM fs_entries f JOIN plan p ON p.key = f.storage_key
WHERE NOT f.is_dir AND p.nfiles >= 4000 AND f.mime NOT LIKE 'image/%' AND f.mime NOT LIKE 'audio/%'
ORDER BY f.id LIMIT 20000;
INSERT INTO index_texts (hash, state, chars) SELECT hash, 'ready', 3000 FROM idocs;
-- The parts' words (tsv) are a generated column: Postgres makes them.
INSERT INTO index_parts (hash, n, body)
SELECT d.hash, k, t.body
FROM idocs d CROSS JOIN generate_series(0, 2) k
CROSS JOIN LATERAL (SELECT string_agg(pg_temp.word(d.id * 7 + k * 1000 + j), ' ') AS body FROM generate_series(1, 150) j) t;
INSERT INTO index_docs (kind, ref, scope, title, path, mime, doc_date, size, etag, hash, state, title_tsv)
SELECT 'file', d.id::text, d.storage_key, d.name, d.path, d.mime, d.mtime, d.size, d.etag, d.hash, 'ready', to_tsvector('english', d.name)
FROM idocs d;

COMMIT;

VACUUM (ANALYZE);
SELECT (SELECT count(*) FROM users) AS accounts, (SELECT count(*) FROM fs_entries WHERE NOT is_dir) AS files,
       (SELECT count(*) FROM fs_entries WHERE is_dir) AS folders, (SELECT count(*) FROM shares) AS shares,
       (SELECT count(*) FROM activities) AS activities, (SELECT count(*) FROM jobs) AS jobs,
       (SELECT count(*) FROM note_pages) AS notes, (SELECT count(*) FROM index_parts) AS parts,
       pg_size_pretty(pg_database_size(current_database())) AS size;
