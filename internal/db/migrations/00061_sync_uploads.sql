-- +goose Up
-- Upload sessions of the sync API (docs/sync-api.md section 10;
-- internal/files sessions.go): a file sent in numbered chunks of one fixed
-- size, each with its hash, joined and committed by a finish that may be
-- asked again at any time.
--
-- A session is one row. Its chunks' bytes are staged in the primary store
-- (out of sight, whole or absent: storage.Stager) and named by their rows
-- below; a chunk is part of the session only once its row commits, so a
-- cut connection or a crash leaves no partial chunk the session counts.
--
-- state:
--   open        accepting chunks;
--   finishing   a finish holds the lease (lease, lease_until) and is joining
--               the chunks out of sight;
--   committing  the join passed its gate: the write's intent is committed in
--               the same transaction that set this state, so the file is
--               made (or the operation undone) by that intent alone;
--   finished    the file is made: result holds its row as recorded, kept
--               for the session's time to live after finished_at.
-- A finishing or committing session whose lease_until has passed belongs to
-- a process that died: it is open again (after its intent, if any, is
-- finished: internal/files settleSession).
--
-- The target is a new file (parent_id, name) or a file's content
-- (file_id), named by entry id as the request named it: an id means the
-- entry where it is at the commit (R40). No foreign key: the entry may go,
-- and the finish then answers what that place answers.
CREATE TABLE sync_uploads (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    upload_id   text NOT NULL CHECK (upload_id ~ '^[A-Za-z0-9_-]{8,64}$'),
    parent_id   bigint,
    name        text,
    file_id     bigint,
    size        bigint NOT NULL CHECK (size >= 0),
    hash        bytea NOT NULL CHECK (length(hash) = 32),
    chunk_size  bigint NOT NULL CHECK (chunk_size > 0),
    mtime       timestamptz NOT NULL,
    exec        boolean,
    if_match    text,
    if_hash     bytea CHECK (if_hash IS NULL OR length(if_hash) = 32),
    state       text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'finishing', 'committing', 'finished')),
    lease       text,
    lease_until timestamptz,
    -- The whole hash of the chunks last joined, with the chunks it was
    -- taken from ("n:hash" joined by commas): a finish over the same
    -- chunks need not join them again to know a mismatch.
    joined_set  text,
    joined_hash bytea,
    active_at   timestamptz NOT NULL,
    finished_at timestamptz,
    created     boolean,
    result      jsonb,
    UNIQUE (user_id, upload_id),
    CHECK ((file_id IS NULL) = (parent_id IS NOT NULL AND name IS NOT NULL)),
    CHECK ((state IN ('finishing', 'committing')) = (lease IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK ((state = 'finished') = (result IS NOT NULL AND finished_at IS NOT NULL AND created IS NOT NULL))
);

-- The expiry sweep looks at sessions by their last activity.
CREATE INDEX sync_uploads_active ON sync_uploads (active_at);

-- A chunk stored whole, with its hash: staged names its bytes in the
-- primary store (the staged-bytes sweep spares every name a row here
-- holds).
CREATE TABLE sync_upload_chunks (
    upload_id bigint NOT NULL REFERENCES sync_uploads (id) ON DELETE CASCADE,
    n         integer NOT NULL CHECK (n >= 1),
    size      bigint NOT NULL CHECK (size >= 0),
    hash      bytea NOT NULL CHECK (length(hash) = 32),
    staged    text NOT NULL,
    PRIMARY KEY (upload_id, n)
);

-- +goose Down
DROP TABLE sync_upload_chunks;
DROP TABLE sync_uploads;
