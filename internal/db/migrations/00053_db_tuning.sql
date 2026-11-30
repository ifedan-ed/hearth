-- +goose Up
-- The database at scale (docs/performance.md, "The database at scale";
-- decisions.md, 2026-11-25, "Postgres settings, indexes and pgbouncer"):
-- what a filled test database (scripts/dbscale: 200 accounts, 100,000
-- files) showed to be slow, fixed where the schema is the cause.

-- 1. Paths compare byte by byte. A folder's subtree is every path that
-- starts with "<folder>/"; under the database's language collation no
-- index can find such a range, so a delete, move or check of one folder
-- read every row of its storage (54 ms in an account of 30,000 files,
-- 1.9 ms after). In "C" the unique index on (storage_key, path) serves
-- starts_with(path, ...) and LIKE 'prefix%' as a range, and each
-- comparison is a memcmp instead of a locale lookup. Equality is
-- unchanged (the old collation is deterministic: equal meant the same
-- bytes), so no two rows that were different become equal. The lock
-- order already sorted paths in "C" (files.sql, LockPaths). Only the
-- column's indexes are rebuilt; the table is not rewritten.
ALTER TABLE fs_entries ALTER COLUMN path TYPE text COLLATE "C";

-- 2. Foreign keys into fs_entries with no index on their column: each
-- row deleted from fs_entries made Postgres read the whole referencing
-- table to find what to cascade. Deleting a folder of 521 files took
-- 374 ms in favourites alone (5,000 rows); the others grow the same way
-- (an imported library's faces, a reader's marks).
CREATE INDEX favourites_file ON favourites (file_id);
CREATE INDEX reader_progress_by_file ON reader_progress (file_id);
CREATE INDEX reader_marks_by_file ON reader_marks (file_id);
CREATE INDEX index_excluded_entry ON index_excluded (entry_id);
CREATE INDEX photo_import_faces_file ON photo_import_faces (file_id);
CREATE INDEX photo_import_albums_cover ON photo_import_albums (cover) WHERE cover IS NOT NULL;
-- A chat's runs going take their messages (copilot_messages.parent_run).
CREATE INDEX copilot_messages_parent_run ON copilot_messages (parent_run) WHERE parent_run IS NOT NULL;

-- 3. One file's activity (the details pane): the newest first, found by
-- the file instead of read backwards through everyone's (129 ms at
-- 300,000 rows).
CREATE INDEX activities_file ON activities (file_id, id DESC) WHERE file_id IS NOT NULL;

-- 4. Notes' search matches words (note_pages_search) or a piece of the
-- title (ILIKE '%...%'). Without an index for the title half, the OR
-- made Postgres read every page (13 ms at 3,000 pages, the todo's N10 at
-- 10,000); with this trigram index both halves are index scans (0.8 ms).
CREATE INDEX note_pages_title_trgm ON note_pages USING gin (title gin_trgm_ops);

-- 5. The jobs table is written all day (claimed, finished, purged), and
-- the default waits for a fifth of it to be dead before vacuuming; the
-- claims and counts read the partial indexes, which keep pointing at dead
-- rows until then. Vacuumed and analysed after 1 % plus a few hundred.
ALTER TABLE jobs SET (autovacuum_vacuum_scale_factor = 0.01, autovacuum_vacuum_threshold = 500,
                      autovacuum_analyze_scale_factor = 0.01, autovacuum_analyze_threshold = 500);

-- +goose Down
ALTER TABLE jobs RESET (autovacuum_vacuum_scale_factor, autovacuum_vacuum_threshold,
                        autovacuum_analyze_scale_factor, autovacuum_analyze_threshold);
DROP INDEX note_pages_title_trgm;
DROP INDEX activities_file;
DROP INDEX copilot_messages_parent_run;
DROP INDEX photo_import_albums_cover;
DROP INDEX photo_import_faces_file;
DROP INDEX index_excluded_entry;
DROP INDEX reader_marks_by_file;
DROP INDEX reader_progress_by_file;
DROP INDEX favourites_file;
ALTER TABLE fs_entries ALTER COLUMN path TYPE text COLLATE "default";
