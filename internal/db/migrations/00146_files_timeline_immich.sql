-- +goose Up
-- Photos becomes Files' Timeline view (Maintainer, 2026-12-04): a timeline of
-- any folder and its subfolders, or of all of Files. The index behind it
-- now covers a person's whole tree: their one "photos" source is their
-- root, and folder sources in their own storage go (the root holds them).
-- Sources in other storages (team folders, shares, external storages)
-- stay. scanned_at is cleared so the next timeline read queues the
-- first index of the tree (read from Files' records, not the disk).
DELETE FROM photo_sources f WHERE f.kind = 'folder' AND EXISTS (
    SELECT 1 FROM photo_sources p WHERE p.user_id = f.user_id AND p.kind = 'photos' AND p.storage_key = f.storage_key);
UPDATE photo_sources SET path = '/', root = '', scanned_at = NULL WHERE kind = 'photos';

-- A folder's timeline shows what listing shows in it, mounts included;
-- external and network storage (kinds external and remote) only once the
-- person includes that mount (Maintainer, 2026-12-04: they can be slow and
-- huge). photo_mounts holds those choices, by storage.
CREATE TABLE photo_mounts (
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    storage_key text NOT NULL CHECK (length(storage_key) BETWEEN 1 AND 64),
    PRIMARY KEY (user_id, storage_key)
);

-- A source whose storage did not answer its last read is offline: what
-- was read before still shows, with a quiet note.
ALTER TABLE photo_sources DROP CONSTRAINT photo_sources_state_check,
    ADD CONSTRAINT photo_sources_state_check CHECK (state IN ('ok', 'missing', 'offline'));
DROP INDEX photo_sources_storage;
CREATE INDEX photo_sources_storage ON photo_sources (storage_key) WHERE state <> 'missing';

-- The catch-up (no nightly walk any more): per storage with a source, how
-- far along Files' change numbers (fs_entries.change_seq) it has looked
-- for pictures that changed outside Hearth's write paths.
-- The nightly walk of every source goes with it.
DELETE FROM jobs WHERE kind = 'photos.rescan';
CREATE TABLE photo_catchup (
    storage_key text PRIMARY KEY CHECK (length(storage_key) BETWEEN 1 AND 64),
    seq         bigint NOT NULL DEFAULT 0
);

-- A person's own Immich, connected in Settings (internal/immichlive):
-- its photos are offered in the attach and insert pickers, a picture in
-- Files can be sent to it and opened in it. Nothing of it is copied or
-- indexed here; only the connection is kept.
--
-- immich_settings, one row: the address offered when someone
-- connects (an admin's choice, often the deployment's own Immich on a
-- private network, which only this address may reach).
CREATE TABLE immich_settings (
    one         boolean PRIMARY KEY DEFAULT true CHECK (one),
    default_url text NOT NULL DEFAULT '' CHECK (length(default_url) <= 2048),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO immich_settings DEFAULT VALUES;

-- immich_connections: one person's connection. key is their own Immich API
-- key, sealed with the master key (secretbox, bound to the user's id),
-- never shown again. permissions are the key's, read when connecting,
-- so the screens offer only what it allows; immich_user is the account
-- the key belongs to.
CREATE TABLE immich_connections (
    user_id     bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    url         text NOT NULL CHECK (length(url) BETWEEN 1 AND 2048),
    key         bytea NOT NULL,
    immich_user text NOT NULL DEFAULT '' CHECK (length(immich_user) <= 64),
    name        text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
    permissions text[] NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- Faces and places are not Hearth's (Maintainer, 2026-12-04): the two
-- switches stored for steps that were never built go.
ALTER TABLE photo_libraries DROP COLUMN faces, DROP COLUMN places;

-- +goose Down
DROP TABLE photo_catchup;
UPDATE photo_sources SET state = 'ok' WHERE state = 'offline';
DROP INDEX photo_sources_storage;
CREATE INDEX photo_sources_storage ON photo_sources (storage_key) WHERE state = 'ok';
ALTER TABLE photo_sources DROP CONSTRAINT photo_sources_state_check,
    ADD CONSTRAINT photo_sources_state_check CHECK (state IN ('ok', 'missing'));
DROP TABLE photo_mounts;
UPDATE photo_sources SET path = '/Photos', root = 'Photos', scanned_at = NULL WHERE kind = 'photos';
ALTER TABLE photo_libraries ADD COLUMN faces boolean, ADD COLUMN places boolean;
DROP TABLE immich_connections;
DROP TABLE immich_settings;
