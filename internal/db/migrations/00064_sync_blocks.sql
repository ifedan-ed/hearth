-- +goose Up
-- Block transfer (docs/sync-api.md section 21; docs/sync-server.md
-- section 14; internal/files blocks.go, blocksession.go, blockbuild.go,
-- blockcut.go).
--
-- 1. Block uploads are upload sessions of another kind: the same row, the
--    same states, leases, gate and finish as section 10's sessions
--    (migration 61), with the client's manifest as the session's plan in
--    place of a fixed chunk size. A received chunk is a row of
--    sync_upload_chunks whose n is an index of the manifest (from 0)
--    that names its hash: one row serves every place the manifest names
--    that hash, so a block upload's chunks are looked up by hash.
ALTER TABLE sync_uploads
    ADD COLUMN kind text NOT NULL DEFAULT 'chunks' CHECK (kind IN ('chunks', 'blocks')),
    -- The other mounts whose files may supply chunks (21.5), as the
    -- client named them; the target's mount is always one.
    ADD COLUMN sources text[],
    ALTER COLUMN chunk_size DROP NOT NULL,
    ADD CONSTRAINT sync_uploads_kind_shape CHECK ((kind = 'chunks') = (chunk_size IS NOT NULL)
                                                  AND (kind = 'blocks') = (sources IS NOT NULL));

ALTER TABLE sync_upload_chunks DROP CONSTRAINT sync_upload_chunks_n_check,
    ADD CONSTRAINT sync_upload_chunks_n_check CHECK (n >= 0);
CREATE INDEX sync_upload_chunks_hash ON sync_upload_chunks (upload_id, hash);

-- A block upload's plan: the client's manifest, kept for the session's
-- life only (it is how the finish knows what to build) and never given to
-- anyone. hashes: the chunks' SHA-256 one after another; sizes: their
-- lengths, 4 bytes big-endian each. Kept apart from sync_uploads so the
-- session's own statements never read megabytes.
CREATE TABLE sync_upload_plans (
    upload_id bigint PRIMARY KEY REFERENCES sync_uploads (id) ON DELETE CASCADE,
    hashes    bytea NOT NULL CHECK (length(hashes) % 32 = 0),
    sizes     bytea NOT NULL CHECK (length(sizes) % 4 = 0 AND length(sizes) / 4 = length(hashes) / 32)
);

-- 2. The server's own manifests: of a file (its entry) at a content (the
--    SHA-256 of its bytes), cut from those bytes by cdc1. Derived, never
--    the only description of anything, outside the backup's promise:
--    dropped and made again at any time.
--
--    Keyed by the entry, never by content alone: a manifest answers only
--    for the file whose own bytes went through the cutter, and only while
--    that entry still has that content on that storage (every lookup
--    joins fs_entries on id, content_hash and storage_key). So what one
--    file's manifest says is never an answer about another file with the
--    same bytes, which on a shared storage could be a file the asker may
--    not read (docs/sync-api.md 21.6). A commit of new content, the
--    scanner's "hash unknown" and a move to the trash (whose rows take
--    the trash's storage key) retire a file's manifest and index rows in
--    their own transaction, without writing them; a rename or a move
--    within the storage keeps them. No foreign key to fs_entries: these
--    rows are derived and swept (files.SweepManifests), and must never
--    add a lock to the entries' own lock order.
--
--    What a cut found instead of a manifest is remembered the same way,
--    with empty lists and a mark, so that the file is not read again at
--    every walk or request and every instance answers alike: 'large', a
--    content that cuts into more chunks than a manifest may hold
--    (blocksChunksMax; it travels whole), and 'mismatch', bytes that were
--    not the recorded hash (changed behind Hearth's back; the file has no
--    manifest until its row's hash changes).
CREATE TABLE sync_manifests (
    file_id      bigint PRIMARY KEY,
    storage_key  text NOT NULL,
    content_hash bytea NOT NULL CHECK (length(content_hash) = 32),
    size         bigint NOT NULL CHECK (size > 0),
    mark         text NOT NULL DEFAULT '' CHECK (mark IN ('', 'large', 'mismatch')),
    hashes       bytea NOT NULL CHECK (length(hashes) % 32 = 0),
    sizes        bytea NOT NULL CHECK (length(sizes) % 4 = 0 AND length(sizes) / 4 = length(hashes) / 32),
    made_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((mark = '') = (length(sizes) > 0))
);

-- The chunk index (21.9): one row per distinct chunk of a manifest (its
-- first place), with the storage and content it was cut at. Read two
-- ways (queries/syncblocks.sql): for a mount that is a whole storage by
-- (storage_key, chunk_hash); for a mount that is part of one (a share)
-- from that part's own files, by (file_id, chunk_hash), so that what the
-- rest of the storage holds is never read.
CREATE TABLE sync_manifest_chunks (
    file_id      bigint NOT NULL REFERENCES sync_manifests (file_id) ON DELETE CASCADE,
    chunk_hash   bytea NOT NULL CHECK (length(chunk_hash) = 32),
    storage_key  text NOT NULL,
    content_hash bytea NOT NULL,
    off          bigint NOT NULL CHECK (off >= 0),
    len          integer NOT NULL CHECK (len > 0),
    PRIMARY KEY (file_id, chunk_hash)
);
CREATE INDEX sync_manifest_chunks_storage ON sync_manifest_chunks (storage_key, chunk_hash);

-- The files a manifest is cut for (21.2's blocksMinFile: 8 MiB and a
-- byte), for the job that finds those not cut yet: few among all files,
-- found without reading the rest. The number is blocks.MinFile
-- (TestUncutIndexIsMinFile holds the two together).
CREATE INDEX fs_entries_large ON fs_entries (id) WHERE NOT is_dir AND size >= 8388609;

-- +goose Down
DROP INDEX fs_entries_large;
DROP INDEX sync_upload_chunks_hash;
DROP TABLE sync_manifest_chunks;
DROP TABLE sync_manifests;
DROP TABLE sync_upload_plans;
DELETE FROM sync_uploads WHERE kind = 'blocks';
ALTER TABLE sync_upload_chunks DROP CONSTRAINT sync_upload_chunks_n_check,
    ADD CONSTRAINT sync_upload_chunks_n_check CHECK (n >= 1);
ALTER TABLE sync_uploads DROP CONSTRAINT sync_uploads_kind_shape,
    ALTER COLUMN chunk_size SET NOT NULL,
    DROP COLUMN sources,
    DROP COLUMN kind;
