-- +goose Up
-- Where a space's library or an external storage sits in a person's
-- tree (docs/sync-api.md section 4, changelog (o)). Shares keep theirs in
-- share_mounts and shares from other servers in remote_shares.mount_path;
-- these two kinds were named afresh on every read of the mount table,
-- so their place was never fixed at a moment a write of the same name
-- could be judged against. A row is made when the mount is first placed
-- (under a hold of that name, internal/files placement.go) and dropped
-- when the person no longer has the mount.
CREATE TABLE mount_points (
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    storage_key text   NOT NULL,
    path        text   NOT NULL,
    PRIMARY KEY (user_id, storage_key)
);
CREATE UNIQUE INDEX mount_points_path ON mount_points (user_id, lower(path));

-- +goose Down
DROP TABLE mount_points;
