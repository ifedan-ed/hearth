-- +goose Up
-- References (internal/references): reference libraries, as Zotero's,
-- for citing in Office documents, Notes and Sites. A library is a
-- person's own or a team's; everything in it carries its library's id,
-- so the API's access middleware decides from one row who may touch it.
-- Records are CSL-JSON (internal/csl), the format citation processors
-- read; the columns beside it are copies made on every write for
-- listing, sorting, finding duplicates and searching.

-- A library. uid is random and never changes: it names the library in
-- the item URIs written into documents with each citation (Zotero's
-- field codes carry a URI per item), so a citation finds its record
-- again in any document.
CREATE TABLE ref_libraries (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id   bigint UNIQUE REFERENCES users (id) ON DELETE CASCADE,
    team_id    bigint UNIQUE REFERENCES teams (id) ON DELETE CASCADE,
    uid        text NOT NULL UNIQUE CHECK (uid ~ '^[a-z0-9]{12}$'),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((owner_id IS NULL) <> (team_id IS NULL))
);

-- A collection (Zotero's word; a project's references). Nested by
-- parent_id; deleting one deletes those under it but never the records,
-- which stay in the library.
CREATE TABLE ref_collections (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    library_id bigint NOT NULL REFERENCES ref_libraries (id) ON DELETE CASCADE,
    parent_id  bigint REFERENCES ref_collections (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 200 AND name = btrim(name)),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ref_collections_library ON ref_collections (library_id);

-- A record. key: eight characters from Zotero's alphabet, unique in the
-- library, the stable name in item URIs. csl is the record itself; the
-- columns after it are derived from it (and the tags and notes) on every
-- write by internal/references, never edited on their own.
CREATE TABLE ref_items (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    library_id  bigint NOT NULL REFERENCES ref_libraries (id) ON DELETE CASCADE,
    key         text NOT NULL CHECK (key ~ '^[23456789ABCDEFGHIJKLMNPQRSTUVWXYZ]{8}$'),
    csl         jsonb NOT NULL,
    -- Source fields that have no CSL home, kept as they came (an import's
    -- leftovers, PubMed's MeSH headings): shown, exported, never lost.
    extra       jsonb NOT NULL DEFAULT '{}',
    tags        text[] NOT NULL DEFAULT '{}',
    -- Derived from csl, for the list and its sorting.
    type        text NOT NULL,
    title       text NOT NULL DEFAULT '',
    authors     text NOT NULL DEFAULT '',
    year        integer,
    container   text NOT NULL DEFAULT '',
    -- Identifiers, normalised (ncbi.NormalizeDOI and friends), and the
    -- duplicate keys: the title folded to letters and digits, and the
    -- first author's family name folded the same way.
    doi         text,
    pmid        text,
    pmcid       text,
    title_key   text NOT NULL DEFAULT '',
    first_author text NOT NULL DEFAULT '',
    search      tsvector NOT NULL,
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    -- In the library's trash; restored or emptied by a person.
    deleted_at  timestamptz,
    UNIQUE (library_id, key)
);
CREATE INDEX ref_items_library ON ref_items (library_id, deleted_at);
CREATE INDEX ref_items_doi ON ref_items (library_id, doi) WHERE doi IS NOT NULL;
CREATE INDEX ref_items_pmid ON ref_items (library_id, pmid) WHERE pmid IS NOT NULL;
CREATE INDEX ref_items_title ON ref_items (library_id, title_key);
CREATE INDEX ref_items_search ON ref_items USING gin (search);
-- Finding the records that cite a file, and the record behind a PMID or
-- DOI across one's libraries.
CREATE INDEX ref_items_pmid_all ON ref_items (pmid) WHERE pmid IS NOT NULL;
CREATE INDEX ref_items_doi_all ON ref_items (doi) WHERE doi IS NOT NULL;

-- Which collections a record is in.
CREATE TABLE ref_item_collections (
    item_id       bigint NOT NULL REFERENCES ref_items (id) ON DELETE CASCADE,
    collection_id bigint NOT NULL REFERENCES ref_collections (id) ON DELETE CASCADE,
    PRIMARY KEY (collection_id, item_id)
);
CREATE INDEX ref_item_collections_item ON ref_item_collections (item_id);

-- Notes, in Markdown: on a record, or on a collection (a project's own
-- notes). Exactly one of the two.
CREATE TABLE ref_notes (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    library_id    bigint NOT NULL REFERENCES ref_libraries (id) ON DELETE CASCADE,
    item_id       bigint REFERENCES ref_items (id) ON DELETE CASCADE,
    collection_id bigint REFERENCES ref_collections (id) ON DELETE CASCADE,
    body          text NOT NULL CHECK (length(body) <= 200000),
    created_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CHECK ((item_id IS NULL) <> (collection_id IS NULL))
);
CREATE INDEX ref_notes_item ON ref_notes (item_id);
CREATE INDEX ref_notes_collection ON ref_notes (collection_id);

-- A file in Files linked to a record (its PDF): a link, not a copy, so
-- the file's own sharing decides who can open it; a record in a team
-- library may link a file only some members can see.
CREATE TABLE ref_files (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    item_id    bigint NOT NULL REFERENCES ref_items (id) ON DELETE CASCADE,
    file_id    bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    added_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (item_id, file_id)
);
CREATE INDEX ref_files_file ON ref_files (file_id);

-- +goose Down
DROP TABLE ref_files;
DROP TABLE ref_notes;
DROP TABLE ref_item_collections;
DROP TABLE ref_items;
DROP TABLE ref_collections;
DROP TABLE ref_libraries;
