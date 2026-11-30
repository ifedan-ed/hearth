-- +goose Up
-- Phase 8a step T1 (docs/plans/phase-8a.md, "One engine, not two"): Sites'
-- lists become Tables, one rows engine (internal/tables). A table has a
-- site (a site's list, as before) or an owner (a person's table, with an
-- acl scope of its own). Every id is kept, so every address
-- (/sites/<slug>/lists/<id>), page block, alert, approval and view link
-- keeps working.
ALTER TABLE site_lists RENAME TO tbl_tables;
ALTER TABLE tbl_tables RENAME CONSTRAINT site_lists_pkey TO tbl_tables_pkey;
ALTER TABLE tbl_tables RENAME CONSTRAINT site_lists_site_id_fkey TO tbl_tables_site_id_fkey;
ALTER TABLE tbl_tables RENAME CONSTRAINT site_lists_scope_id_fkey TO tbl_tables_scope_id_fkey;
ALTER TABLE tbl_tables RENAME CONSTRAINT site_lists_title_check TO tbl_tables_title_check;
ALTER TABLE tbl_tables RENAME CONSTRAINT site_lists_description_check TO tbl_tables_description_check;
ALTER TABLE tbl_tables RENAME CONSTRAINT site_lists_item_read_check TO tbl_tables_item_read_check;
ALTER TABLE tbl_tables RENAME CONSTRAINT site_lists_item_edit_check TO tbl_tables_item_edit_check;
ALTER INDEX site_lists_site RENAME TO tbl_tables_site;
ALTER INDEX site_lists_title RENAME TO tbl_tables_site_title;
ALTER SEQUENCE site_lists_id_seq RENAME TO tbl_tables_id_seq;
ALTER TABLE tbl_tables
    ALTER COLUMN site_id DROP NOT NULL,
    -- A person's table: its maker (full control through its scope).
    ADD COLUMN owner_id bigint REFERENCES users (id) ON DELETE CASCADE,
    ADD COLUMN icon text NOT NULL DEFAULT '' CHECK (length(icon) <= 40),
    -- How many rows it holds, kept by the engine in each write's
    -- transaction: Home and a site's contents never count rows.
    ADD COLUMN row_count bigint NOT NULL DEFAULT 0,
    ADD COLUMN modified_at timestamptz NOT NULL DEFAULT now(),
    ADD CONSTRAINT tbl_tables_home CHECK ((site_id IS NULL) <> (owner_id IS NULL));
CREATE INDEX tbl_tables_owner ON tbl_tables (owner_id) WHERE owner_id IS NOT NULL;
CREATE UNIQUE INDEX tbl_tables_owner_title ON tbl_tables (owner_id, lower(title)) WHERE owner_id IS NOT NULL;
CREATE INDEX tbl_tables_scope ON tbl_tables (scope_id) WHERE scope_id IS NOT NULL;

ALTER TABLE site_list_items RENAME TO tbl_rows;
ALTER TABLE tbl_rows RENAME COLUMN list_id TO table_id;
ALTER TABLE tbl_rows RENAME CONSTRAINT site_list_items_pkey TO tbl_rows_pkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT site_list_items_list_id_fkey TO tbl_rows_table_id_fkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT site_list_items_scope_id_fkey TO tbl_rows_scope_id_fkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT site_list_items_approval_check TO tbl_rows_approval_check;
ALTER TABLE tbl_rows RENAME CONSTRAINT site_list_items_created_by_fkey TO tbl_rows_created_by_fkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT site_list_items_modified_by_fkey TO tbl_rows_modified_by_fkey;
ALTER INDEX site_list_items_list RENAME TO tbl_rows_table;
ALTER INDEX site_list_items_values RENAME TO tbl_rows_values;
ALTER SEQUENCE site_list_items_id_seq RENAME TO tbl_rows_id_seq;
-- Search over every value reads a stored lower-case text of the values
-- (not the keys) through a trigram index, instead of lowering every row's
-- JSON (460 ms at 50,000 rows; decisions.md, "Tables: the engine's fixes
-- at 50,000 rows").
ALTER TABLE tbl_rows ADD COLUMN search_text text NOT NULL
    GENERATED ALWAYS AS (lower(jsonb_path_query_array(data, 'strict $.*')::text)) STORED;
CREATE INDEX tbl_rows_search ON tbl_rows USING gin (search_text gin_trgm_ops);
-- Rows with permissions of their own (Sites' item permissions, until
-- S7), "only their own rows", and the foreign keys to users.
CREATE INDEX tbl_rows_scope ON tbl_rows (scope_id) WHERE scope_id IS NOT NULL;
CREATE INDEX tbl_rows_created_by ON tbl_rows (created_by, table_id);
CREATE INDEX tbl_rows_modified_by ON tbl_rows (modified_by) WHERE modified_by IS NOT NULL;
UPDATE tbl_tables t SET row_count = (SELECT count(*) FROM tbl_rows r WHERE r.table_id = t.id);

ALTER TABLE site_list_item_versions RENAME TO tbl_row_versions;
ALTER TABLE tbl_row_versions RENAME COLUMN item_id TO row_id;
ALTER TABLE tbl_row_versions RENAME CONSTRAINT site_list_item_versions_pkey TO tbl_row_versions_pkey;
ALTER TABLE tbl_row_versions RENAME CONSTRAINT site_list_item_versions_item_id_fkey TO tbl_row_versions_row_id_fkey;
ALTER TABLE tbl_row_versions RENAME CONSTRAINT site_list_item_versions_modified_by_fkey TO tbl_row_versions_modified_by_fkey;
CREATE INDEX tbl_row_versions_modified_by ON tbl_row_versions (modified_by) WHERE modified_by IS NOT NULL;

-- Columns and views: a table's move here; a library's stay in
-- site_columns and site_views until Sites' step S7 makes libraries'
-- columns tables too. Both kinds take their ids from one sequence each
-- (Tables'), so Sites' routes /sites/{id}/columns/{col} and
-- /sites/{id}/views/{view} still find either by its id alone.
ALTER TABLE site_columns ALTER COLUMN id DROP IDENTITY;
CREATE SEQUENCE tbl_columns_id_seq;
SELECT setval('tbl_columns_id_seq', COALESCE((SELECT max(id) FROM site_columns), 0) + 1, false);
ALTER TABLE site_columns ALTER COLUMN id SET DEFAULT nextval('tbl_columns_id_seq');
CREATE TABLE tbl_columns (
    id       bigint PRIMARY KEY DEFAULT nextval('tbl_columns_id_seq'),
    table_id bigint NOT NULL REFERENCES tbl_tables (id) ON DELETE CASCADE,
    key      text NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{0,40}$'),
    title    text NOT NULL CHECK (length(title) BETWEEN 1 AND 100 AND title = btrim(title)),
    kind     text NOT NULL,
    required boolean NOT NULL DEFAULT false,
    settings jsonb NOT NULL DEFAULT '{}',
    position int NOT NULL DEFAULT 0
);
ALTER SEQUENCE tbl_columns_id_seq OWNED BY tbl_columns.id;
CREATE UNIQUE INDEX tbl_columns_key ON tbl_columns (table_id, key);
INSERT INTO tbl_columns (id, table_id, key, title, kind, required, settings, position)
SELECT id, list_id, key, title, kind, required, settings, position FROM site_columns WHERE list_id IS NOT NULL;
DELETE FROM site_columns WHERE list_id IS NOT NULL;
ALTER TABLE site_columns DROP COLUMN list_id;
ALTER TABLE site_columns ALTER COLUMN library_id SET NOT NULL;

ALTER TABLE site_views ALTER COLUMN id DROP IDENTITY;
CREATE SEQUENCE tbl_views_id_seq;
SELECT setval('tbl_views_id_seq', COALESCE((SELECT max(id) FROM site_views), 0) + 1, false);
ALTER TABLE site_views ALTER COLUMN id SET DEFAULT nextval('tbl_views_id_seq');
-- A table's views. filters: {"match": "all" or "any", "filters": [...],
-- "groups": [{"match", "filters"}]}, groups one level down. owner_id: a
-- view of one's own (NULL: everyone's). settings: what the view's kind
-- draws with (column widths, a board's column, a calendar's date).
CREATE TABLE tbl_views (
    id         bigint PRIMARY KEY DEFAULT nextval('tbl_views_id_seq'),
    table_id   bigint NOT NULL REFERENCES tbl_tables (id) ON DELETE CASCADE,
    owner_id   bigint REFERENCES users (id) ON DELETE CASCADE,
    kind       text NOT NULL DEFAULT 'grid' CHECK (kind IN ('grid', 'board', 'calendar', 'gallery')),
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 100 AND title = btrim(title)),
    columns    text[] NOT NULL DEFAULT '{}',
    filters    jsonb NOT NULL DEFAULT '{"match": "all", "filters": []}',
    sort       jsonb NOT NULL DEFAULT '[]',
    group_by   text NOT NULL DEFAULT '',
    settings   jsonb NOT NULL DEFAULT '{}',
    is_default boolean NOT NULL DEFAULT false,
    position   int NOT NULL DEFAULT 0
);
ALTER SEQUENCE tbl_views_id_seq OWNED BY tbl_views.id;
CREATE INDEX tbl_views_table ON tbl_views (table_id, position);
CREATE INDEX tbl_views_owner ON tbl_views (owner_id) WHERE owner_id IS NOT NULL;
INSERT INTO tbl_views (id, table_id, title, columns, filters, sort, group_by, is_default, position)
SELECT id, list_id, title, columns, jsonb_build_object('match', 'all', 'filters', filters), sort, group_by, is_default, position
FROM site_views WHERE list_id IS NOT NULL;
DELETE FROM site_views WHERE list_id IS NOT NULL;
DROP INDEX site_views_list;
ALTER TABLE site_views DROP COLUMN list_id;
ALTER TABLE site_views ALTER COLUMN library_id SET NOT NULL;

-- site_alerts.list_id and site_approvals.container_id name the same ids,
-- now of tbl_tables.

-- +goose Down

ALTER TABLE site_views ADD COLUMN list_id bigint REFERENCES tbl_tables (id) ON DELETE CASCADE,
    ALTER COLUMN library_id DROP NOT NULL;
CREATE INDEX site_views_list ON site_views (list_id) WHERE list_id IS NOT NULL;
INSERT INTO site_views (id, list_id, title, columns, filters, sort, group_by, is_default, position)
SELECT id, table_id, title, columns, filters->'filters', sort, group_by, is_default, position FROM tbl_views WHERE owner_id IS NULL;
ALTER TABLE site_views ALTER COLUMN id DROP DEFAULT;
DROP TABLE tbl_views;
ALTER TABLE site_views ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY;
SELECT setval(pg_get_serial_sequence('site_views', 'id'), COALESCE((SELECT max(id) FROM site_views), 0) + 1, false);

ALTER TABLE site_columns ADD COLUMN list_id bigint REFERENCES tbl_tables (id) ON DELETE CASCADE,
    ALTER COLUMN library_id DROP NOT NULL;
INSERT INTO site_columns (id, list_id, key, title, kind, required, settings, position)
SELECT id, table_id, key, title, kind, required, settings, position FROM tbl_columns;
CREATE UNIQUE INDEX site_columns_list_key ON site_columns (list_id, key) WHERE list_id IS NOT NULL;
ALTER TABLE site_columns ALTER COLUMN id DROP DEFAULT;
DROP TABLE tbl_columns;
ALTER TABLE site_columns ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY;
SELECT setval(pg_get_serial_sequence('site_columns', 'id'), COALESCE((SELECT max(id) FROM site_columns), 0) + 1, false);
ALTER TABLE site_columns ADD CHECK ((list_id IS NULL) <> (library_id IS NULL));
ALTER TABLE site_views ADD CHECK ((list_id IS NULL) <> (library_id IS NULL));

DROP INDEX tbl_row_versions_modified_by;
ALTER TABLE tbl_row_versions RENAME CONSTRAINT tbl_row_versions_modified_by_fkey TO site_list_item_versions_modified_by_fkey;
ALTER TABLE tbl_row_versions RENAME CONSTRAINT tbl_row_versions_row_id_fkey TO site_list_item_versions_item_id_fkey;
ALTER TABLE tbl_row_versions RENAME CONSTRAINT tbl_row_versions_pkey TO site_list_item_versions_pkey;
ALTER TABLE tbl_row_versions RENAME COLUMN row_id TO item_id;
ALTER TABLE tbl_row_versions RENAME TO site_list_item_versions;

DROP INDEX tbl_rows_modified_by, tbl_rows_created_by, tbl_rows_scope, tbl_rows_search;
ALTER TABLE tbl_rows DROP COLUMN search_text;
ALTER SEQUENCE tbl_rows_id_seq RENAME TO site_list_items_id_seq;
ALTER INDEX tbl_rows_values RENAME TO site_list_items_values;
ALTER INDEX tbl_rows_table RENAME TO site_list_items_list;
ALTER TABLE tbl_rows RENAME CONSTRAINT tbl_rows_modified_by_fkey TO site_list_items_modified_by_fkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT tbl_rows_created_by_fkey TO site_list_items_created_by_fkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT tbl_rows_approval_check TO site_list_items_approval_check;
ALTER TABLE tbl_rows RENAME CONSTRAINT tbl_rows_scope_id_fkey TO site_list_items_scope_id_fkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT tbl_rows_table_id_fkey TO site_list_items_list_id_fkey;
ALTER TABLE tbl_rows RENAME CONSTRAINT tbl_rows_pkey TO site_list_items_pkey;
ALTER TABLE tbl_rows RENAME COLUMN table_id TO list_id;
ALTER TABLE tbl_rows RENAME TO site_list_items;

DELETE FROM tbl_tables WHERE site_id IS NULL;
DROP INDEX tbl_tables_scope, tbl_tables_owner_title, tbl_tables_owner;
ALTER TABLE tbl_tables DROP CONSTRAINT tbl_tables_home,
    DROP COLUMN modified_at, DROP COLUMN row_count, DROP COLUMN icon, DROP COLUMN owner_id,
    ALTER COLUMN site_id SET NOT NULL;
ALTER SEQUENCE tbl_tables_id_seq RENAME TO site_lists_id_seq;
ALTER INDEX tbl_tables_site_title RENAME TO site_lists_title;
ALTER INDEX tbl_tables_site RENAME TO site_lists_site;
ALTER TABLE tbl_tables RENAME CONSTRAINT tbl_tables_item_edit_check TO site_lists_item_edit_check;
ALTER TABLE tbl_tables RENAME CONSTRAINT tbl_tables_item_read_check TO site_lists_item_read_check;
ALTER TABLE tbl_tables RENAME CONSTRAINT tbl_tables_description_check TO site_lists_description_check;
ALTER TABLE tbl_tables RENAME CONSTRAINT tbl_tables_title_check TO site_lists_title_check;
ALTER TABLE tbl_tables RENAME CONSTRAINT tbl_tables_scope_id_fkey TO site_lists_scope_id_fkey;
ALTER TABLE tbl_tables RENAME CONSTRAINT tbl_tables_site_id_fkey TO site_lists_site_id_fkey;
ALTER TABLE tbl_tables RENAME CONSTRAINT tbl_tables_pkey TO site_lists_pkey;
ALTER TABLE tbl_tables RENAME TO site_lists;
