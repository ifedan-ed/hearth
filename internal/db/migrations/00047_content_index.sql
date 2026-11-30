-- +goose Up
-- The content index (internal/index, docs/copilot-v2.md C1, step S2a): the
-- text of everything a person can read, kept for two finders. Words live
-- here in Postgres (full text, beside the tables that say who may read
-- what); meaning lives in Hearth's Qdrant as vectors, one point per part,
-- which can always be rebuilt from these rows. Nothing here says who may
-- read a document: that is computed per search from the modules' own
-- rules (files' mounts) and checked again through their read paths.

-- The index's settings, one row, written here with their defaults (one
-- explicit value each; Administration, Search index changes them).
CREATE TABLE index_settings (
    id              boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- Whether files are indexed and searched at all.
    enabled         boolean NOT NULL DEFAULT true,
    -- The LiteLLM embedding model for search by meaning; '' is off (words
    -- only), and the admin screen says "Off". Choosing one is the go for
    -- embedding the backlog, whose size the screen shows first.
    embed_model     text NOT NULL DEFAULT '',
    -- How many backlog documents a minute may be indexed, by day and in
    -- the night window (JOBS_NIGHT_HOURS). What a person just saved is
    -- never held to these.
    rate_day        integer NOT NULL DEFAULT 60 CHECK (rate_day BETWEEN 1 AND 100000),
    rate_night      integer NOT NULL DEFAULT 600 CHECK (rate_night BETWEEN 1 AND 100000),
    -- This database's name in Qdrant's collections (made here, random):
    -- vectors point at document ids of this database, so a new database
    -- (a test server, a fresh install beside an old Qdrant) never reads
    -- another's points, and a restored one finds its own again.
    space           text NOT NULL DEFAULT substr(md5(random()::text || clock_timestamp()::text), 1, 10),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
INSERT INTO index_settings DEFAULT VALUES;

-- One row per distinct content, by its SHA-256: what was read from those
-- bytes. Two files with the same bytes (a copy, a file in two places)
-- share it, so a copy is never read or embedded again.
CREATE TABLE index_texts (
    hash         bytea PRIMARY KEY CHECK (length(hash) = 32),
    -- ready: text read and cut into parts; none: nothing to read (an
    -- empty file, a picture or a scan with no text yet: the OCR step
    -- picks those up, ocr_wanted); failed: the reader failed (reason).
    state        text NOT NULL CHECK (state IN ('ready', 'none', 'failed')),
    reason       text NOT NULL DEFAULT '',
    -- A scan or picture whose words need recognition (step S2b).
    ocr_wanted   boolean NOT NULL DEFAULT false,
    -- The text came from recognition.
    ocr          boolean NOT NULL DEFAULT false,
    chars        integer NOT NULL DEFAULT 0,
    -- The text was longer than the index keeps and was cut.
    cut          boolean NOT NULL DEFAULT false,
    read_ms      integer NOT NULL DEFAULT 0,
    read_at      timestamptz NOT NULL DEFAULT now()
);

-- The text in parts of about 2 000 characters, cut at paragraphs, in
-- order. The parts joined in order are the whole text, so "read the whole
-- document" is one indexed read and nothing is extracted at question
-- time. tsv is the part's words (its heading weighted above its body),
-- made when the part is written.
CREATE TABLE index_parts (
    hash    bytea NOT NULL REFERENCES index_texts (hash) ON DELETE CASCADE,
    n       integer NOT NULL,
    -- The heading (or page, sheet, slide) the part sits under.
    heading text NOT NULL DEFAULT '',
    body    text NOT NULL,
    tsv     tsvector NOT NULL,
    PRIMARY KEY (hash, n)
);
CREATE INDEX index_parts_tsv ON index_parts USING gin (tsv);
-- The word finder weighs words by how many parts hold them, read from
-- these statistics (internal/index terms.go): a longer list of common
-- words than Postgres keeps by default.
ALTER TABLE index_parts ALTER COLUMN tsv SET STATISTICS 1000;
-- The word finder reads, for each word, the rows of the parts holding it
-- (hash and number only); the text and words of a part are read for the
-- few hundred best. Keeping both out of line (TOAST) leaves the table
-- itself narrow, about a hundred rows a page instead of three, which
-- made a search on 100 000 parts several times faster.
ALTER TABLE index_parts SET (toast_tuple_target = 128);

-- One row per indexed thing (for now a file or a note page), where it is
-- and what it holds. scope and dirs place it for the permission filter:
-- scope is its storage ("home:5", "tf:3", "lib:9"), dirs the folders
-- above it (ids); both follow moves (the change feed), and every hit is
-- checked again through Files before it is shown, so a stale place can
-- lose a hit but never show one.
CREATE TABLE index_docs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- file or note (a Notes page: a Markdown file under /Notebooks).
    kind        text NOT NULL,
    -- Its identity in its source: the file's fs_entries id.
    ref         text NOT NULL,
    scope       text NOT NULL,
    dirs        bigint[] NOT NULL DEFAULT '{}',
    title       text NOT NULL,
    -- As stored (the storage path), for the admin view; people see the
    -- path in their own tree, from the check.
    path        text NOT NULL,
    mime        text NOT NULL DEFAULT '',
    -- Owner and authors, lower case (the person filter).
    people      text[] NOT NULL DEFAULT '{}',
    doc_date    timestamptz NOT NULL,
    size        bigint NOT NULL DEFAULT 0,
    -- What was indexed: the entry's etag; another etag means stale.
    etag        text NOT NULL DEFAULT '',
    -- Its text (NULL while waiting or skipped).
    hash        bytea REFERENCES index_texts (hash),
    -- ready (findable), waiting (to be read, or held by the virus
    -- check), skipped (not indexed, with the reason: too large, a kind
    -- with no text) or failed (the reader failed, with the reason).
    state       text NOT NULL CHECK (state IN ('ready', 'waiting', 'skipped', 'failed')),
    reason      text NOT NULL DEFAULT '',
    -- The embedding model its vectors are in ('' none yet).
    vec_model   text NOT NULL DEFAULT '',
    title_tsv   tsvector NOT NULL DEFAULT ''::tsvector,
    indexed_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, ref)
);
CREATE INDEX index_docs_scope ON index_docs (scope, doc_date DESC);
CREATE INDEX index_docs_dirs ON index_docs USING gin (dirs);
CREATE INDEX index_docs_hash ON index_docs (hash);
CREATE INDEX index_docs_title ON index_docs USING gin (title_tsv);
CREATE INDEX index_docs_state ON index_docs (state) WHERE state <> 'ready';

-- How far the index has read each storage's change feed (fs_entries.
-- change_seq; internal/files feed.go), as (seq, last_id): entries are
-- read in (change_seq, id) order, so the first pass can page through the
-- many entries that predate the feed (all numbered 0). (-1, 0) is "from
-- the start", the backfill. Only what changed after the cursor is read
-- again, so unchanged files are never re-indexed.
CREATE TABLE index_feeds (
    storage_key  text PRIMARY KEY,
    seq          bigint NOT NULL DEFAULT -1,
    last_id      bigint NOT NULL DEFAULT 0,
    -- When the first pass (the backfill) of this storage was finished.
    caught_up_at timestamptz
);

-- Folders a person keeps out of the index (Settings, Copilot): only
-- folders of their own files; what is inside is not indexed and not
-- found. By entry id, so a moved folder stays out.
CREATE TABLE index_excluded (
    user_id  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    entry_id bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, entry_id)
);

-- +goose Down
DROP TABLE index_excluded, index_feeds, index_docs, index_parts, index_texts, index_settings;
