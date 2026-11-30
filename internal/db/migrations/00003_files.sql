-- +goose Up
-- Files (phase 1). The files themselves live in storage backends
-- (internal/storage); Postgres holds what a file tree cannot: stable ids,
-- etags, sizes per folder, and everything hung on a file (versions, trash,
-- favourites, tags, comments, shares, activity).

CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Quotas: NULL = no limit.
ALTER TABLE users ADD COLUMN quota_bytes bigint CHECK (quota_bytes IS NULL OR quota_bytes >= 0);

-- One row per file or folder Hearth has seen, in one storage. storage_key
-- names the storage ("home:5", "tf:3", "ext:7"); path is inside it ("" is
-- its root, no leading slash). The backend is the truth; this cache is
-- reconciled with it whenever a folder is listed, and by the scanner.
CREATE TABLE fs_entries (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    storage_key text NOT NULL,
    path        text NOT NULL,
    parent_id   bigint REFERENCES fs_entries (id) ON DELETE CASCADE,
    name        text NOT NULL,
    is_dir      boolean NOT NULL,
    size        bigint NOT NULL DEFAULT 0,
    mtime       timestamptz NOT NULL,
    -- Changes whenever the file, or for a folder anything inside it,
    -- changes: what sync clients compare.
    etag        text NOT NULL,
    mime        text NOT NULL DEFAULT '',
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (storage_key, path)
);
CREATE INDEX fs_entries_parent ON fs_entries (parent_id);
CREATE INDEX fs_entries_name_trgm ON fs_entries USING gin (lower(name) gin_trgm_ops);
CREATE INDEX fs_entries_recent ON fs_entries (storage_key, mtime DESC) WHERE NOT is_dir;

-- Old contents of a file, kept when it is overwritten (primary storage
-- only). version_id is the time it was replaced, in microseconds.
CREATE TABLE file_versions (
    file_id    bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    version_id bigint NOT NULL,
    size       bigint NOT NULL,
    mtime      timestamptz NOT NULL,
    author_id  bigint REFERENCES users (id) ON DELETE SET NULL,
    label      text NOT NULL DEFAULT '',
    PRIMARY KEY (file_id, version_id)
);

-- Deleted files and folders, kept until emptied or expired. The content is
-- under trash/<id> in the primary storage.
CREATE TABLE trash_items (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_key     text NOT NULL,           -- the storage it came from
    original_path text NOT NULL,
    name          text NOT NULL,
    is_dir        boolean NOT NULL,
    size          bigint NOT NULL,
    deleted_at    timestamptz NOT NULL DEFAULT now(),
    deleted_by    bigint REFERENCES users (id) ON DELETE SET NULL
);
CREATE INDEX trash_items_owner ON trash_items (owner_key, deleted_at DESC);

CREATE TABLE favourites (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, file_id)
);

-- Tags are shared by everyone (as Nextcloud's collaborative tags).
CREATE TABLE tags (
    id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 64 AND name = btrim(name))
);
CREATE UNIQUE INDEX tags_name_lower ON tags (lower(name));

CREATE TABLE file_tags (
    file_id bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    tag_id  bigint NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    PRIMARY KEY (file_id, tag_id)
);
CREATE INDEX file_tags_tag ON file_tags (tag_id);

CREATE TABLE file_comments (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    file_id    bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    author_id  bigint REFERENCES users (id) ON DELETE SET NULL,
    body       text NOT NULL CHECK (length(body) BETWEEN 1 AND 10000),
    created_at timestamptz NOT NULL DEFAULT now(),
    edited_at  timestamptz
);
CREATE INDEX file_comments_file ON file_comments (file_id, id);

-- Team folders: folders that belong to teams and groups rather than to a
-- person, with their own quota (as Nextcloud's group folders).
CREATE TABLE team_folders (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 64 AND name = btrim(name) AND position('/' in name) = 0),
    quota_bytes bigint CHECK (quota_bytes IS NULL OR quota_bytes >= 0),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX team_folders_name_lower ON team_folders (lower(name));

-- Who sees a team folder: a team or a group, with permissions (bits as
-- files.Perm: 1 read, 2 update, 4 create, 8 delete, 16 share).
CREATE TABLE team_folder_access (
    folder_id   bigint NOT NULL REFERENCES team_folders (id) ON DELETE CASCADE,
    team_id     bigint REFERENCES teams (id) ON DELETE CASCADE,
    group_id    bigint REFERENCES groups (id) ON DELETE CASCADE,
    permissions int NOT NULL CHECK (permissions BETWEEN 1 AND 31),
    CHECK ((team_id IS NULL) <> (group_id IS NULL))
);
CREATE UNIQUE INDEX team_folder_access_team ON team_folder_access (folder_id, team_id) WHERE team_id IS NOT NULL;
CREATE UNIQUE INDEX team_folder_access_group ON team_folder_access (folder_id, group_id) WHERE group_id IS NOT NULL;

-- External storage mounted as a folder. owner_id NULL: an admin's mount,
-- offered to everyone (or to the groups in applies_to); otherwise a
-- person's own. Secrets are sealed with the master key.
CREATE TABLE external_mounts (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    bigint REFERENCES users (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 64 AND name = btrim(name) AND position('/' in name) = 0),
    kind        text NOT NULL,
    params      jsonb NOT NULL DEFAULT '{}',
    secret_enc  bytea,
    read_only   boolean NOT NULL DEFAULT false,
    group_ids   bigint[] NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- What happened to files, for the activity feed: who did it and whom it
-- concerns (the owner, share recipients, a team folder's members).
CREATE TABLE activities (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at          timestamptz NOT NULL DEFAULT now(),
    actor_id    bigint REFERENCES users (id) ON DELETE SET NULL,
    action      text NOT NULL,
    file_id     bigint,
    name        text NOT NULL,
    -- The path as the actor saw it; each reader's own path is worked out
    -- when the feed is read where it differs.
    path        text NOT NULL,
    details     jsonb NOT NULL DEFAULT '{}',
    user_ids    bigint[] NOT NULL
);
CREATE INDEX activities_users ON activities USING gin (user_ids);

-- +goose Down
DROP TABLE activities, external_mounts, team_folder_access, team_folders, file_comments, file_tags, tags, favourites, trash_items, file_versions, fs_entries;
ALTER TABLE users DROP COLUMN quota_bytes;
