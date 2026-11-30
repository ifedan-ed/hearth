-- +goose Up
-- A Typst document's bibliography kept from a References library
-- (internal/typstbib; docs/typst-v2.md, step 2): Hearth writes the
-- library's (or one collection's) records as a BibLaTeX file in the
-- document's folder and rewrites it when they change. One row per such
-- file. file_id names the file in Files without a foreign key: the
-- files core keeps one lock order for fs_entries (AGENTS.md), and a key
-- here would lock its rows from outside it; a row whose file is gone is
-- dropped when it is next read.
CREATE TABLE typst_bibliographies (
    id            bigserial PRIMARY KEY,
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id       bigint NOT NULL UNIQUE,
    library_id    bigint NOT NULL REFERENCES ref_libraries (id) ON DELETE CASCADE,
    collection_id bigint REFERENCES ref_collections (id) ON DELETE CASCADE,
    -- The SHA-256 of what Hearth last wrote, so an unchanged library
    -- writes nothing (no new version).
    written       bytea,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE typst_bibliographies;
