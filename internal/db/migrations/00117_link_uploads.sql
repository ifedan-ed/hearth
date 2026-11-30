-- +goose Up
-- Uploads from a link (internal/linkupload): a person pastes an address
-- and the server downloads it into one of their folders in the
-- background, a job in the "links" lane (in the jobs process). The row
-- is the upload's record: the tabs read it after a reconnect, the job
-- writes its progress into it, and Cancel reaches the job through its
-- state (the job runs in another process). Rows go a week after they
-- were made.
CREATE TABLE link_uploads (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    url         text NOT NULL CHECK (length(url) <= 4096),
    -- The folder's entry, followed through moves and renames; NULL: the
    -- top of one's files. No foreign key to fs_entries: only the files
    -- code writes and locks those rows (its lock order).
    folder_id   bigint,
    -- The file's name once the answer gave it, and the file made.
    name        text NOT NULL DEFAULT '' CHECK (length(name) <= 255),
    file_id     bigint,
    state       text NOT NULL DEFAULT 'queued'
                CHECK (state IN ('queued', 'running', 'cancelling', 'cancelled', 'done', 'failed')),
    -- Bytes received, and the size the answer announced (-1: not said).
    received    bigint NOT NULL DEFAULT 0,
    total       bigint NOT NULL DEFAULT -1,
    error       text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
-- A person's uploads, newest first; the per-person limit counts the
-- unfinished ones through it.
CREATE INDEX link_uploads_user ON link_uploads (user_id, id DESC);
CREATE INDEX link_uploads_created ON link_uploads (created_at);

-- The admins' limits for uploads from links: the largest download.
CREATE TABLE link_upload_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    max_bytes  bigint NOT NULL DEFAULT 5368709120 CHECK (max_bytes BETWEEN 1048576 AND 1099511627776),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO link_upload_settings DEFAULT VALUES;

-- Where a person's uploads from Home (and from a link, unless they pick
-- another folder) go: a folder's entry, followed through moves; no row
-- or NULL: the top of their files, as before this setting.
CREATE TABLE user_upload_folder (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    folder_id  bigint,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE user_upload_folder;
DROP TABLE link_upload_settings;
DROP TABLE link_uploads;
