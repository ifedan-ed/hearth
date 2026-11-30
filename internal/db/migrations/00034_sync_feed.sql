-- +goose Up
-- The change feed of Hearth's own sync engine (docs/sync-api.md section 6,
-- docs/sync.md 4.2; package internal/changes reads it, internal/files writes
-- it). It is state with sequence numbers, not a log of operations: each
-- entry carries the number of its last change in its storage, and an entry
-- that leaves a place leaves a small marker with a number. Every column is
-- filled by the cache's writers in the same statement or transaction as
-- the change itself, so the feed can never disagree with fs_entries.

-- A random value, the restore epoch of one storage (docs/sync-api.md 6.8):
-- random, not a counter, because a counter restored from a backup and
-- raised again can repeat a value an earlier lineage already handed out.
-- +goose StatementBegin
CREATE FUNCTION fs_new_epoch() RETURNS text LANGUAGE sql VOLATILE AS $$
    SELECT 'e_' || replace(gen_random_uuid()::text, '-', '')
$$;
-- +goose StatementEnd

ALTER TABLE fs_entries
    -- The number, in this storage, of the entry's last change that a sync
    -- client must see (created, content, size, mtime, hash, exec, name,
    -- parent, restored). 0: unchanged since before the feed existed (a
    -- first sync lists the tree, so no client ever needs those numbers).
    -- A folder is not renumbered when something below it changes.
    ADD COLUMN change_seq bigint NOT NULL DEFAULT 0,
    -- The number at which the entry was last put where it is by a move or
    -- a restore from the trash: a folder with placed_seq above a client's
    -- cursor is sent with "list" (what is inside keeps older numbers).
    ADD COLUMN placed_seq bigint NOT NULL DEFAULT 0,
    -- SHA-256 of the file's bytes as the person has them (plain bytes for
    -- a folder encrypted at rest). NULL: not known yet (old files until
    -- the background job reaches them, files changed behind Hearth's
    -- back). Never stale: any change of content stores the new hash or
    -- NULL in the same statement.
    ADD COLUMN content_hash bytea CHECK (content_hash IS NULL OR length(content_hash) = 32),
    -- The Unix execute bit, carried for sync clients; false for folders.
    ADD COLUMN exec boolean NOT NULL DEFAULT false;

-- "What changed in this storage since number C".
CREATE INDEX fs_entries_feed ON fs_entries (storage_key, change_seq);
-- "Does this storage already hold these bytes" (docs/sync-api.md 12).
CREATE INDEX fs_entries_hash ON fs_entries (storage_key, content_hash) WHERE content_hash IS NOT NULL;
-- The background hashing walks these, oldest id first.
CREATE INDEX fs_entries_unhashed ON fs_entries (id) WHERE content_hash IS NULL AND NOT is_dir;

-- One row per storage: the last number given out, the restore epoch, and
-- how far markers were dropped (a cursor below pruned_seq may have missed
-- one: it is answered "expired, retention"). Taking a number locks this
-- row until the transaction ends, so the changes of one storage commit in
-- the order of their numbers: a reader that sees number N sees every
-- change numbered below N (F1). Rows stay when their storage is removed,
-- so the start-up check never mistakes a removed storage for a database
-- that went back in time.
CREATE TABLE fs_feed_heads (
    storage_key text PRIMARY KEY,
    seq         bigint NOT NULL DEFAULT 0 CHECK (seq >= 0),
    epoch       text NOT NULL DEFAULT fs_new_epoch(),
    pruned_seq  bigint NOT NULL DEFAULT 0 CHECK (pruned_seq >= 0)
);

-- Markers: an entry left a place. Which mounts see the marker is decided
-- from the folders above the entry just before the change (before_chain:
-- the entry first, then its parent, ..., the storage's root) and just
-- after it (after_chain, empty when it left the storage), both taken when
-- the change was made: a folder that leaves a share and comes back must
-- be seen as gone and back, which comparing present paths would miss.
CREATE TABLE fs_gone (
    storage_key  text NOT NULL,
    seq          bigint NOT NULL,
    entry_id     bigint NOT NULL,
    reason       text NOT NULL CHECK (reason IN ('trashed', 'deleted', 'moved')),
    before_chain bigint[] NOT NULL,
    after_chain  bigint[] NOT NULL DEFAULT '{}',
    at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (storage_key, seq, entry_id)
);
CREATE INDEX fs_gone_at ON fs_gone (at);

-- How far each sync device has durably applied each mount (POST
-- /sync/ack). Advice only: "last synced" in the device list, and, once the
-- device list exists, dropping markers early. device_id is the device's
-- id as the device grant names it (docs/sync-api.md 3.5).
CREATE TABLE sync_acks (
    device_id   text NOT NULL,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    mount       text NOT NULL,
    storage_key text NOT NULL,
    epoch       text NOT NULL,
    seq         bigint NOT NULL,
    at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, mount)
);
CREATE INDEX sync_acks_storage ON sync_acks (storage_key);

-- +goose Down
DROP TABLE sync_acks, fs_gone, fs_feed_heads;
ALTER TABLE fs_entries DROP COLUMN exec, DROP COLUMN content_hash, DROP COLUMN placed_seq, DROP COLUMN change_seq;
DROP FUNCTION fs_new_epoch();
