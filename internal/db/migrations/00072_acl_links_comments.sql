-- +goose Up
-- Phase 8a step A (docs/plans/phase-8a.md, "Rights: one model"): Sites'
-- permission scopes and grants become Hearth's one rights model, used by
-- Sites, Tables, Forms and Collectives (internal/acl). A scope may now
-- belong to no site (a person's table, a form, a collective of nobody's
-- team). The ids are kept, so every site, library, list, page and item
-- keeps its permissions as they are.
ALTER TABLE site_scopes RENAME TO acl_scopes;
ALTER TABLE acl_scopes RENAME CONSTRAINT site_scopes_pkey TO acl_scopes_pkey;
ALTER TABLE acl_scopes RENAME CONSTRAINT site_scopes_site_id_fkey TO acl_scopes_site_id_fkey;
ALTER INDEX site_scopes_site RENAME TO acl_scopes_site;
ALTER TABLE acl_scopes ALTER COLUMN site_id DROP NOT NULL;
ALTER SEQUENCE site_scopes_id_seq RENAME TO acl_scopes_id_seq;

ALTER TABLE site_grants RENAME TO acl_grants;
ALTER TABLE acl_grants RENAME CONSTRAINT site_grants_pkey TO acl_grants_pkey;
ALTER TABLE acl_grants RENAME CONSTRAINT site_grants_scope_id_fkey TO acl_grants_scope_id_fkey;
ALTER INDEX site_grants_principal RENAME TO acl_grants_principal;

-- Public links (internal/publink): one table for every kind of thing
-- shown to anyone holding the link, as the server's own page under /p/.
-- The token is the whole secret (22 random characters); a password and
-- an end are optional. target_id names a row of the kind's own table, so
-- the kind's module deletes its links with the thing.
CREATE TABLE public_links (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token         text NOT NULL UNIQUE CHECK (length(token) BETWEEN 16 AND 64),
    kind          text NOT NULL CHECK (kind IN ('form', 'table_view', 'page')),
    target_id     bigint NOT NULL,
    password_hash text,
    expires_at    timestamptz,
    created_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX public_links_target ON public_links (kind, target_id);
CREATE INDEX public_links_created_by ON public_links (created_by);

-- Comments with mentions on a table's row or a page (internal/comments).
-- target_id names a row of the kind's own table; the kind's module
-- decides who reads and writes, and deletes a thing's comments with it.
-- A reply names its thread's first comment (parent_id); resolving is per
-- thread. mentions are the people named in the body, told once each.
CREATE TABLE comments (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind        text NOT NULL CHECK (kind IN ('row', 'page')),
    target_id   bigint NOT NULL,
    parent_id   bigint REFERENCES comments (id) ON DELETE CASCADE,
    author_id   bigint REFERENCES users (id) ON DELETE SET NULL,
    body        text NOT NULL CHECK (length(body) BETWEEN 1 AND 10000),
    mentions    bigint[] NOT NULL DEFAULT '{}',
    resolved_by bigint REFERENCES users (id) ON DELETE SET NULL,
    resolved_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    edited_at   timestamptz
);
CREATE INDEX comments_target ON comments (kind, target_id, id);
CREATE INDEX comments_parent ON comments (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX comments_author ON comments (author_id);
CREATE INDEX comments_resolved_by ON comments (resolved_by) WHERE resolved_by IS NOT NULL;

-- +goose Down
DROP TABLE comments, public_links;
ALTER INDEX acl_grants_principal RENAME TO site_grants_principal;
ALTER TABLE acl_grants RENAME CONSTRAINT acl_grants_scope_id_fkey TO site_grants_scope_id_fkey;
ALTER TABLE acl_grants RENAME CONSTRAINT acl_grants_pkey TO site_grants_pkey;
ALTER TABLE acl_grants RENAME TO site_grants;
DELETE FROM acl_scopes WHERE site_id IS NULL;
ALTER SEQUENCE acl_scopes_id_seq RENAME TO site_scopes_id_seq;
ALTER TABLE acl_scopes ALTER COLUMN site_id SET NOT NULL;
ALTER INDEX acl_scopes_site RENAME TO site_scopes_site;
ALTER TABLE acl_scopes RENAME CONSTRAINT acl_scopes_site_id_fkey TO site_scopes_site_id_fkey;
ALTER TABLE acl_scopes RENAME CONSTRAINT acl_scopes_pkey TO site_scopes_pkey;
ALTER TABLE acl_scopes RENAME TO site_scopes;
