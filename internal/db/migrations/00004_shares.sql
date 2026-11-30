-- +goose Up
-- Shares. A share points at a file or folder by its fs_entries id (and the
-- storage it is in), and says with whom and with what permissions (bits as
-- files.Perm). Link, mail and remote (federated) shares carry a token.
CREATE TABLE shares (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Who made the share (needs Share permission on the item).
    owner_id        bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id         bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    share_type      text NOT NULL CHECK (share_type IN ('user', 'group', 'team', 'link', 'email', 'remote')),
    with_user_id    bigint REFERENCES users (id) ON DELETE CASCADE,
    with_group_id   bigint REFERENCES groups (id) ON DELETE CASCADE,
    with_team_id    bigint REFERENCES teams (id) ON DELETE CASCADE,
    -- An email address (email) or a federated cloud id user@server (remote).
    with_text       text NOT NULL DEFAULT '',
    permissions     int NOT NULL CHECK (permissions BETWEEN 1 AND 31),
    token           text UNIQUE,
    password_hash   text,
    expires_at      timestamptz,
    download_limit  int CHECK (download_limit IS NULL OR download_limit > 0),
    download_count  int NOT NULL DEFAULT 0,
    hide_download   boolean NOT NULL DEFAULT false,
    label           text NOT NULL DEFAULT '',
    note            text NOT NULL DEFAULT '',
    -- remote: the receiving server's id for this share, once it answered.
    remote_id       text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (share_type <> 'user' OR with_user_id IS NOT NULL),
    CHECK (share_type <> 'group' OR with_group_id IS NOT NULL),
    CHECK (share_type <> 'team' OR with_team_id IS NOT NULL),
    CHECK (share_type NOT IN ('link', 'email', 'remote') OR token IS NOT NULL)
);
CREATE INDEX shares_file ON shares (file_id);
CREATE INDEX shares_owner ON shares (owner_id);
CREATE INDEX shares_user ON shares (with_user_id) WHERE with_user_id IS NOT NULL;
CREATE INDEX shares_group ON shares (with_group_id) WHERE with_group_id IS NOT NULL;
CREATE INDEX shares_team ON shares (with_team_id) WHERE with_team_id IS NOT NULL;

-- Where a share appears in a recipient's files (they may move it), or that
-- they removed it from their view (a group or team share stays for others).
CREATE TABLE share_mounts (
    share_id bigint NOT NULL REFERENCES shares (id) ON DELETE CASCADE,
    user_id  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    path     text NOT NULL,
    hidden   boolean NOT NULL DEFAULT false,
    PRIMARY KEY (share_id, user_id)
);
CREATE UNIQUE INDEX share_mounts_path ON share_mounts (user_id, lower(path)) WHERE NOT hidden;

-- Shares from other servers (Open Cloud Mesh), offered to a person here.
CREATE TABLE remote_shares (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id         bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    remote_url      text NOT NULL,
    remote_share_id text NOT NULL,
    owner           text NOT NULL,
    sender          text NOT NULL DEFAULT '',
    name            text NOT NULL,
    resource_type   text NOT NULL DEFAULT 'file',
    -- The secret the remote server checks when this server reads the share.
    secret_enc      bytea NOT NULL,
    permissions     int NOT NULL DEFAULT 1,
    accepted        boolean NOT NULL DEFAULT false,
    mount_path      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (remote_url, remote_share_id, user_id)
);

-- +goose Down
DROP TABLE remote_shares, share_mounts, shares;
