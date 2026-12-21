-- On the test machine only, after fill.sql and migration 242.
--   docker exec -i CONTAINER psql -U hearth -d hearth -X -v ON_ERROR_STOP=1 < scripts/dbscale/spaces.sql
-- The probe instead starts at migration 241 and applies 242 between the
-- two transactions to measure the backfill on the same documents.
BEGIN;
WITH scope AS (
    INSERT INTO acl_scopes (space_id) VALUES (NULL) RETURNING id
)
INSERT INTO spaces (kind, template, slug, title, scope_id)
SELECT 'communication', 'blank', 'dbscale-approvals', 'Scale documents', id FROM scope;
UPDATE acl_scopes c SET space_id = s.id FROM spaces s
WHERE c.id = s.scope_id AND s.slug = 'dbscale-approvals';
-- Every approver can still decide on all these documents. Each library
-- inherits the space's scope, so a change of query must preserve the page.
INSERT INTO acl_grants (scope_id, kind, principal_id, level)
SELECT s.scope_id, 'user', u.id, 3 FROM spaces s CROSS JOIN users u
WHERE s.slug = 'dbscale-approvals';

-- A hundred libraries with two hundred documents each.
INSERT INTO space_libraries (space_id, title, content_approval)
SELECT s.id, 'Library ' || g, true
FROM spaces s CROSS JOIN generate_series(1, 100) g WHERE s.slug = 'dbscale-approvals';
INSERT INTO fs_entries (storage_key, path, name, is_dir, mtime, etag)
SELECT l.storage_key, '', '', true, now(), md5(l.storage_key)
FROM space_libraries l JOIN spaces s ON s.id = l.space_id WHERE s.slug = 'dbscale-approvals';
INSERT INTO fs_entries (storage_key, parent_id, path, name, is_dir, size, mtime, etag, mime, content_hash)
SELECT l.storage_key, f.id, g || '.pdf', g || '.pdf', false, 1024, now() - interval '1 day',
       md5(l.storage_key || '/' || g), 'application/pdf', sha256((l.storage_key || '/' || g)::bytea)
FROM space_libraries l JOIN spaces s ON s.id = l.space_id
JOIN fs_entries f ON f.storage_key = l.storage_key AND f.path = ''
CROSS JOIN generate_series(1, 200) g WHERE s.slug = 'dbscale-approvals'
ORDER BY l.id, g;

-- One in twenty is awaiting its first approval. All others should have
-- their current content pinned before any replacement is written.
INSERT INTO space_doc_meta (file_id, library_id, approval, approved_at)
SELECT f.id, l.id, CASE WHEN f.id % 20 = 0 THEN 'pending' ELSE 'approved' END,
       CASE WHEN f.id % 20 <> 0 THEN f.mtime END
FROM space_libraries l JOIN spaces s ON s.id = l.space_id
JOIN fs_entries f ON f.storage_key = l.storage_key AND NOT f.is_dir
WHERE s.slug = 'dbscale-approvals';
COMMIT;
ANALYZE space_doc_meta, fs_entries;

-- Apply migration 242 here in TestProbeApprovedSpaceFiles.
BEGIN;
CREATE TEMP TABLE changed ON COMMIT DROP AS
SELECT m.file_id, m.file_id % 20 AS kind FROM space_doc_meta m
JOIN space_libraries l ON l.id = m.library_id JOIN spaces s ON s.id = l.space_id
WHERE s.slug = 'dbscale-approvals' AND m.file_id % 20 >= 14;

-- 14 has only a new etag. For 15 to 17 the newest version matches,
-- 18 needs the oldest, and 19 has lost the approved bytes to thinning.
INSERT INTO file_versions (file_id, version_id, size, mtime, content_hash)
SELECT f.id, g, f.size, f.mtime,
       CASE WHEN g = CASE c.kind WHEN 18 THEN 1 WHEN 19 THEN 0 ELSE 25 END
            THEN f.content_hash ELSE sha256(f.content_hash || int4send(g)) END
FROM changed c JOIN fs_entries f ON f.id = c.file_id
CROSS JOIN generate_series(1, 25) g WHERE c.kind > 14;
UPDATE fs_entries f SET etag = md5(f.etag), mtime = now(),
       content_hash = CASE WHEN c.kind = 14 THEN f.content_hash ELSE sha256(f.content_hash) END,
       size = CASE WHEN c.kind = 14 THEN f.size ELSE 2048 END
FROM changed c WHERE c.file_id = f.id;
UPDATE space_doc_meta m SET approval = CASE WHEN c.kind = 18 THEN 'rejected' ELSE 'pending' END
FROM changed c WHERE m.file_id = c.file_id;
COMMIT;
ANALYZE acl_scopes, acl_grants, fs_entries, file_versions, space_libraries, space_doc_meta, space_approved_files;
