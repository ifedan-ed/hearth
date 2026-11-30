-- +goose Up
-- Writes that carry the device's epochs (docs/sync-api.md 8.1, changelog
-- (l), feature `epoch-writes`).

-- A device that has sent X-Hearth-Epoch with a write once is held to it on
-- every write after: a write of its without the header is 428. A device
-- that never sent it (a client built before the feature) writes as it
-- always did.
ALTER TABLE sync_devices ADD COLUMN epoch_writes boolean NOT NULL DEFAULT false;

-- The epochs an upload session was started with: a condition of the
-- session, fixed for its life like its etag, judged again at its finish
-- (10.1, 21.5). NULL: started without them.
ALTER TABLE sync_uploads ADD COLUMN epochs text[];

-- A write's early check asks whether each epoch it names is some
-- storage's present epoch.
CREATE INDEX fs_feed_heads_epoch ON fs_feed_heads (epoch);

-- +goose Down
DROP INDEX fs_feed_heads_epoch;
ALTER TABLE sync_uploads DROP COLUMN epochs;
ALTER TABLE sync_devices DROP COLUMN epoch_writes;
