-- +goose Up
-- Received shares go straight into the recipient's files, as in
-- Nextcloud (2026-12-04): the mount table places a share when it first
-- sees it, with " (2)" and so on when the name is taken. A person who
-- wants the old way, each share waiting under Files' Shared until they
-- choose Add to My files, has a row here with add_manually set. No row is
-- the default, so every share still waiting to be added today is placed
-- on its recipient's next request, the way shares from before step S6
-- always were; one a recipient removed from their files stays removed
-- (share_mounts.hidden).
CREATE TABLE share_prefs (
    user_id      bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    add_manually boolean NOT NULL DEFAULT false
);

-- +goose Down
DROP TABLE share_prefs;
