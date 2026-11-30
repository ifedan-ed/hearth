-- +goose Up
-- Notes (internal/notes): OneNote-style notebooks kept as Markdown files in
-- each person's Files, under /Notebooks/<notebook>/<section>/<page>.md.
-- The files are the truth; these tables are the index Hearth keeps beside
-- them (search, links, the co-editing state, a page filed in several
-- places). Pages are found again by the id in their front matter, so a
-- sync client rewriting a file keeps its links and backlinks.

-- One page: its file (moves keep the id), the words for search, and the
-- live co-editing state.
CREATE TABLE note_pages (
    id          text PRIMARY KEY CHECK (length(id) BETWEEN 8 AND 64),
    file_id     bigint NOT NULL UNIQUE REFERENCES fs_entries (id) ON DELETE CASCADE,
    title       text NOT NULL,
    -- The page's words, without formatting: search and the dashboard.
    body        text NOT NULL DEFAULT '',
    search      tsvector GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || body)) STORED,
    -- The file's etag when it was last read or written here: a different
    -- one means the file was changed outside Notes.
    etag        text NOT NULL,
    -- Order within its section (lower first; equal: by title).
    position    double precision NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    updated_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    -- Co-editing (Yjs): the whole document's state as of update yseq, and
    -- the updates after it in note_updates. NULL until the page is first
    -- opened in the editor, and again when the file changes outside.
    ystate      bytea,
    yseq        bigint NOT NULL DEFAULT 0,
    -- The last update number handed out (note_updates.seq).
    ylast       bigint NOT NULL DEFAULT 0
);
CREATE INDEX note_pages_search ON note_pages USING gin (search);
CREATE INDEX note_pages_updated ON note_pages (updated_at DESC);

-- Edits not yet folded into note_pages.ystate, in order.
CREATE TABLE note_updates (
    page_id    text NOT NULL REFERENCES note_pages (id) ON DELETE CASCADE,
    seq        bigint NOT NULL,
    data       bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (page_id, seq)
);

-- Links between pages (note:<id> in the Markdown), for backlinks. The
-- target may not be indexed yet, so it is not a foreign key.
CREATE TABLE note_links (
    from_id text NOT NULL REFERENCES note_pages (id) ON DELETE CASCADE,
    to_id   text NOT NULL,
    PRIMARY KEY (from_id, to_id)
);
CREATE INDEX note_links_to ON note_links (to_id);

-- A page filed in more sections than its own (TriliumNext's clones): the
-- page stays one file; these sections list it too.
CREATE TABLE note_placements (
    page_id    text NOT NULL REFERENCES note_pages (id) ON DELETE CASCADE,
    section_id bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    added_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    position   double precision NOT NULL DEFAULT 0,
    PRIMARY KEY (page_id, section_id)
);
CREATE INDEX note_placements_section ON note_placements (section_id);

-- A notebook's or section's colour and place (folders hold neither).
CREATE TABLE note_folders (
    file_id  bigint PRIMARY KEY REFERENCES fs_entries (id) ON DELETE CASCADE,
    color    text NOT NULL DEFAULT '',
    position double precision NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE note_folders;
DROP TABLE note_placements;
DROP TABLE note_links;
DROP TABLE note_updates;
DROP TABLE note_pages;
