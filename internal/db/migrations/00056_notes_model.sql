-- +goose Up
-- Notes v2, step N1 (docs/notes-v2.md, B1 and "N1 as built"): the files
-- are the truth, these tables their index, rebuilt from the files alone
-- by `hearth notes reindex`.
--
-- What moves into the files: a page's order (front matter order:), the
-- other sections it is filed in (also-in:), a notebook's and its
-- sections' colours and order (/Notebooks/<notebook>/_notebook.json).
-- The columns and tables that held them (note_pages.position,
-- note_placements, note_folders) stay, read only for pages and notebooks
-- whose files do not say yet, until `hearth notes migrate` has written
-- every one of them into its files; they are dropped one release after
-- that (todo.md). So this migration changes nothing for a page that is
-- not migrated: it is safe before any notebook is.

-- A page's place among its siblings and the other sections that show it,
-- as its front matter says.
ALTER TABLE note_pages
    ADD COLUMN order_key text NOT NULL DEFAULT '',
    ADD COLUMN also_in   text[] NOT NULL DEFAULT '{}';
CREATE INDEX note_pages_also_in ON note_pages USING gin (also_in);
-- Quick look-ups by title, for resolving [[links]] by name.
CREATE INDEX note_pages_title_lower ON note_pages (lower(title));

-- Links as written: by name ([[target#anchor]], target and anchor),
-- embedded or not, or in the old form by id (target ''). to_id is the
-- page the link resolves to (NULL: no such page yet, shown "not made
-- yet"); it is kept when the target is renamed until the link's text is
-- rewritten (docs/notes-v2.md, B2, "Links"). seq keeps the page's order.
ALTER TABLE note_links DROP CONSTRAINT note_links_pkey;
ALTER TABLE note_links
    ADD COLUMN seq     integer NOT NULL DEFAULT 0,
    ADD COLUMN target  text NOT NULL DEFAULT '',
    ADD COLUMN anchor  text NOT NULL DEFAULT '',
    ADD COLUMN embed   boolean NOT NULL DEFAULT false,
    ALTER COLUMN to_id DROP NOT NULL;
UPDATE note_links l SET seq = n.rn
FROM (SELECT from_id, to_id, row_number() OVER (PARTITION BY from_id ORDER BY to_id) AS rn FROM note_links) n
WHERE n.from_id = l.from_id AND n.to_id = l.to_id;
ALTER TABLE note_links ADD PRIMARY KEY (from_id, seq);
-- The last part of a target's name, lower case: which links a page of
-- that title may now resolve.
ALTER TABLE note_links ADD COLUMN target_key text GENERATED ALWAYS AS
    (lower(regexp_replace(target, '^.*/', ''))) STORED;
CREATE INDEX note_links_target_key ON note_links (target_key) WHERE target <> '';

-- Tags written in a page (#tag in the text, tags: in front matter).
CREATE TABLE note_tags (
    page_id text NOT NULL REFERENCES note_pages (id) ON DELETE CASCADE,
    tag     text NOT NULL,
    PRIMARY KEY (page_id, tag)
);
CREATE INDEX note_tags_tag ON note_tags (lower(tag));

-- Where a link can point inside a page: its headings and block ids.
CREATE TABLE note_anchors (
    page_id text NOT NULL REFERENCES note_pages (id) ON DELETE CASCADE,
    seq     integer NOT NULL,
    key     text NOT NULL,
    level   integer NOT NULL DEFAULT 0,
    PRIMARY KEY (page_id, seq)
);

-- A notebook's settings file (_notebook.json) as last read: colours,
-- order, and the keys later steps add. folder_id is the notebook's
-- folder; etag the settings file's, so a changed file is read again.
CREATE TABLE note_notebooks (
    folder_id bigint PRIMARY KEY REFERENCES fs_entries (id) ON DELETE CASCADE,
    file_id   bigint NOT NULL UNIQUE REFERENCES fs_entries (id) ON DELETE CASCADE,
    settings  jsonb NOT NULL DEFAULT '{}',
    etag      text NOT NULL
);

-- `hearth notes migrate`'s ledger: one row per file it changed, with
-- what was before and after, and the version that keeps the old content,
-- so a run can stop anywhere, go on, report, and be undone.
CREATE TABLE note_migrations (
    id          bigserial PRIMARY KEY,
    run         text NOT NULL,
    owner_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id     bigint NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('page', 'move', 'notebook')),
    path_before text NOT NULL,
    path_after  text NOT NULL,
    etag_before text NOT NULL DEFAULT '',
    etag_after  text NOT NULL DEFAULT '',
    version_id  bigint,
    detail      jsonb NOT NULL DEFAULT '{}',
    undone_at   timestamptz,
    at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX note_migrations_owner ON note_migrations (owner_id, run);

-- Co-editing states made from documents of the old reader: dropped where
-- no edits wait in them, so the next editor starts from the file read
-- the new way (raw HTML, footnotes and the like are now blocks of their
-- own). States with edits waiting stay; `hearth notes migrate` lists
-- their pages.
UPDATE note_pages p SET ystate = NULL, yseq = ylast
WHERE ystate IS NOT NULL AND NOT EXISTS (SELECT 1 FROM note_updates u WHERE u.page_id = p.id);

-- +goose Down
DROP TABLE note_migrations;
DROP TABLE note_notebooks;
DROP TABLE note_anchors;
DROP TABLE note_tags;
DELETE FROM note_links WHERE to_id IS NULL;
DROP INDEX note_links_target_key;
ALTER TABLE note_links DROP COLUMN target_key;
ALTER TABLE note_links DROP CONSTRAINT note_links_pkey;
DELETE FROM note_links a USING note_links b WHERE a.from_id = b.from_id AND a.to_id = b.to_id AND a.seq > b.seq;
ALTER TABLE note_links DROP COLUMN seq, DROP COLUMN target, DROP COLUMN anchor, DROP COLUMN embed,
    ALTER COLUMN to_id SET NOT NULL;
ALTER TABLE note_links ADD PRIMARY KEY (from_id, to_id);
DROP INDEX note_pages_title_lower;
DROP INDEX note_pages_also_in;
ALTER TABLE note_pages DROP COLUMN also_in, DROP COLUMN order_key;
