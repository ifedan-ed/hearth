-- Sharing step S5's last part (docs/plans/sharing-and-sites.md): Sites is
-- Spaces, in the database too. Every table, column, index, sequence and
-- constraint named for sites is renamed for spaces ("sites" -> "spaces",
-- "site_libraries" -> "space_libraries", "site_id" -> "space_id",
-- acl_scopes' and tbl_tables' among them). Names only: no row moves, ids
-- and storage keys ("lib:<id>", "tf:<id>", the files under
-- sites/libraries/ on the primary store) stay as they are.
--
-- The strings Hearth kept in rows follow: job kinds ("sites.sweep"), the
-- notifications' kind and links, the app order and hidden apps (the app's
-- id is "spaces"), and in pages and a space's links the addresses
-- (/sites/... is /spaces/...) and a news block's scope ("site" is
-- "space").

-- +goose Up
-- Tables and columns by name (sqlc reads the schema from these files);
-- constraints, indexes and sequences by what the database holds, so an
-- instance whose generated names differ is renamed all the same.
ALTER TABLE site_alerts RENAME TO space_alerts;
ALTER TABLE site_approval_responses RENAME TO space_approval_responses;
ALTER TABLE site_approvals RENAME TO space_approvals;
ALTER TABLE site_columns RENAME TO space_columns;
ALTER TABLE site_doc_meta RENAME TO space_doc_meta;
ALTER TABLE site_libraries RENAME TO space_libraries;
ALTER TABLE site_page_versions RENAME TO space_page_versions;
ALTER TABLE site_pages RENAME TO space_pages;
ALTER TABLE site_views RENAME TO space_views;
ALTER TABLE sites RENAME TO spaces;
ALTER TABLE acl_scopes RENAME COLUMN site_id TO space_id;
ALTER TABLE space_approvals RENAME COLUMN site_id TO space_id;
ALTER TABLE space_libraries RENAME COLUMN site_id TO space_id;
ALTER TABLE space_pages RENAME COLUMN site_id TO space_id;
ALTER TABLE tbl_tables RENAME COLUMN site_id TO space_id;

-- +goose StatementBegin
DO $rename$
DECLARE
    r record;
BEGIN
    -- Constraints first: a primary key's or unique constraint's index
    -- follows its constraint.
    FOR r IN SELECT t.relname AS tbl, k.conname FROM pg_constraint k JOIN pg_class t ON t.oid = k.conrelid
             JOIN pg_namespace n ON n.oid = t.relnamespace
             WHERE n.nspname = current_schema() AND k.conname ~ '(^|_)sites?(_|$)' LOOP
        EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I', r.tbl, r.conname,
                       regexp_replace(r.conname, '(^|_)site(s?)(_|$)', '\1space\2\3', 'g'));
    END LOOP;
    FOR r IN SELECT c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
             WHERE n.nspname = current_schema() AND c.relkind IN ('i', 'S') AND c.relname ~ '(^|_)sites?(_|$)' LOOP
        EXECUTE format('ALTER %s %I RENAME TO %I', CASE r.relkind WHEN 'i' THEN 'INDEX' ELSE 'SEQUENCE' END, r.relname,
                       regexp_replace(r.relname, '(^|_)site(s?)(_|$)', '\1space\2\3', 'g'));
    END LOOP;
END $rename$;
-- +goose StatementEnd

ALTER TRIGGER site_library_key ON space_libraries RENAME TO space_library_key;
ALTER FUNCTION site_library_key() RENAME TO space_library_key;

UPDATE jobs SET kind = 'spaces.' || substr(kind, 7) WHERE kind LIKE 'sites.%';
UPDATE notifications SET kind = 'spaces' WHERE kind = 'sites';
UPDATE notifications SET link = '/spaces/' || substr(link, 8) WHERE link LIKE '/sites/%';
ALTER TABLE theming ALTER COLUMN app_order SET DEFAULT ARRAY['home', 'mail', 'calendar', 'contacts', 'tasks', 'files', 'notes', 'teams', 'spaces', 'pdf', 'passwords'];
UPDATE theming SET app_order = array_replace(app_order, 'sites', 'spaces'), app_hidden = array_replace(app_hidden, 'sites', 'spaces');
UPDATE user_theming SET app_order = array_replace(app_order, 'sites', 'spaces'), app_hidden = array_replace(app_hidden, 'sites', 'spaces')
WHERE 'sites' = ANY(app_order) OR 'sites' = ANY(app_hidden);
UPDATE space_pages SET content = replace(replace(replace(content::text, '"/sites/', '"/spaces/'), '](/sites/', '](/spaces/'), '"scope": "site"', '"scope": "space"')::jsonb,
    pub_content = replace(replace(replace(pub_content::text, '"/sites/', '"/spaces/'), '](/sites/', '](/spaces/'), '"scope": "site"', '"scope": "space"')::jsonb
WHERE content::text LIKE '%/sites/%' OR content::text LIKE '%"scope": "site"%'
   OR pub_content::text LIKE '%/sites/%' OR pub_content::text LIKE '%"scope": "site"%';
UPDATE space_page_versions SET content = replace(replace(replace(content::text, '"/sites/', '"/spaces/'), '](/sites/', '](/spaces/'), '"scope": "site"', '"scope": "space"')::jsonb
WHERE content::text LIKE '%/sites/%' OR content::text LIKE '%"scope": "site"%';
UPDATE spaces SET nav = replace(nav::text, '"/sites/', '"/spaces/')::jsonb WHERE nav::text LIKE '%"/sites/%';

-- +goose Down
UPDATE spaces SET nav = replace(nav::text, '"/spaces/', '"/sites/')::jsonb WHERE nav::text LIKE '%"/spaces/%';
UPDATE space_page_versions SET content = replace(replace(replace(content::text, '"/spaces/', '"/sites/'), '](/spaces/', '](/sites/'), '"scope": "space"', '"scope": "site"')::jsonb
WHERE content::text LIKE '%/spaces/%' OR content::text LIKE '%"scope": "space"%';
UPDATE space_pages SET content = replace(replace(replace(content::text, '"/spaces/', '"/sites/'), '](/spaces/', '](/sites/'), '"scope": "space"', '"scope": "site"')::jsonb,
    pub_content = replace(replace(replace(pub_content::text, '"/spaces/', '"/sites/'), '](/spaces/', '](/sites/'), '"scope": "space"', '"scope": "site"')::jsonb
WHERE content::text LIKE '%/spaces/%' OR content::text LIKE '%"scope": "space"%'
   OR pub_content::text LIKE '%/spaces/%' OR pub_content::text LIKE '%"scope": "space"%';
UPDATE user_theming SET app_order = array_replace(app_order, 'spaces', 'sites'), app_hidden = array_replace(app_hidden, 'spaces', 'sites')
WHERE 'spaces' = ANY(app_order) OR 'spaces' = ANY(app_hidden);
UPDATE theming SET app_order = array_replace(app_order, 'spaces', 'sites'), app_hidden = array_replace(app_hidden, 'spaces', 'sites');
ALTER TABLE theming ALTER COLUMN app_order SET DEFAULT ARRAY['home', 'mail', 'calendar', 'contacts', 'tasks', 'files', 'notes', 'teams', 'sites', 'pdf', 'passwords'];
UPDATE notifications SET link = '/sites/' || substr(link, 9) WHERE link LIKE '/spaces/%';
UPDATE notifications SET kind = 'sites' WHERE kind = 'spaces';
UPDATE jobs SET kind = 'sites.' || substr(kind, 8) WHERE kind LIKE 'spaces.%';

ALTER FUNCTION space_library_key() RENAME TO site_library_key;
ALTER TRIGGER space_library_key ON space_libraries RENAME TO site_library_key;

-- Only what Up renamed: index_settings.space is older and no site's.
-- +goose StatementBegin
DO $rename$
DECLARE
    r record;
BEGIN
    FOR r IN SELECT c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
             WHERE n.nspname = current_schema() AND c.relkind IN ('i', 'S') AND c.relname ~ '^(spaces?_|acl_scopes_space|tbl_tables_space)' LOOP
        EXECUTE format('ALTER %s %I RENAME TO %I', CASE r.relkind WHEN 'i' THEN 'INDEX' ELSE 'SEQUENCE' END, r.relname,
                       regexp_replace(r.relname, '(^|_)space(s?)(_|$)', '\1site\2\3', 'g'));
    END LOOP;
    FOR r IN SELECT t.relname AS tbl, k.conname FROM pg_constraint k JOIN pg_class t ON t.oid = k.conrelid
             JOIN pg_namespace n ON n.oid = t.relnamespace
             WHERE n.nspname = current_schema() AND k.conname ~ '^(spaces?_|acl_scopes_space|tbl_tables_space)' LOOP
        EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I', r.tbl, r.conname,
                       regexp_replace(r.conname, '(^|_)space(s?)(_|$)', '\1site\2\3', 'g'));
    END LOOP;
END $rename$;
-- +goose StatementEnd
ALTER TABLE tbl_tables RENAME COLUMN space_id TO site_id;
ALTER TABLE space_pages RENAME COLUMN space_id TO site_id;
ALTER TABLE space_libraries RENAME COLUMN space_id TO site_id;
ALTER TABLE space_approvals RENAME COLUMN space_id TO site_id;
ALTER TABLE acl_scopes RENAME COLUMN space_id TO site_id;
ALTER TABLE spaces RENAME TO sites;
ALTER TABLE space_views RENAME TO site_views;
ALTER TABLE space_pages RENAME TO site_pages;
ALTER TABLE space_page_versions RENAME TO site_page_versions;
ALTER TABLE space_libraries RENAME TO site_libraries;
ALTER TABLE space_doc_meta RENAME TO site_doc_meta;
ALTER TABLE space_columns RENAME TO site_columns;
ALTER TABLE space_approvals RENAME TO site_approvals;
ALTER TABLE space_approval_responses RENAME TO site_approval_responses;
ALTER TABLE space_alerts RENAME TO site_alerts;
