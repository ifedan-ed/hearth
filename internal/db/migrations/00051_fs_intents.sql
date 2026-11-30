-- +goose Up
-- The folder-move hotfix's record of renames being recorded (migration 49,
-- internal/files moves.go) is replaced by the intents below:
-- every move, delete into the trash and restore now runs under a hold of
-- its places with an intent that recovery carries forward
-- (docs/sync-server.md section 4).
--
-- A row left in fs_moves is a rename a process died in the middle of,
-- which only the old code knows how to put back. Dropping it would lose
-- that: the migration refuses instead, as a whole (it is one transaction,
-- so the schema stays where it was and the previous Hearth can start on it), the
-- deploy stops, and the previous server, started again, puts the rename
-- back at its start.
--
-- The table is locked first, so a previous Hearth still running cannot
-- add a row between the look and the drop: its move either committed its
-- row before (then the look sees it and refuses) or finds the table gone
-- afterwards, before it renamed anything, and refuses that move.
-- A previous Hearth in the middle of a long rename (an S3 folder's) holds
-- the table: the migration waits at most a minute for it, then fails
-- whole, and the deploy rolls back and tries again later.
SET LOCAL lock_timeout = '60s';
LOCK TABLE fs_moves IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM fs_moves) THEN
        RAISE EXCEPTION 'fs_moves still has % unfinished rename(s): let the previous Hearth put them back (it does at start and every minute), then deploy again; one it logs as "could not be put back" needs a person (docs/sync-server.md section 12)',
            (SELECT count(*) FROM fs_moves);
    END IF;
END
$$;
-- +goose StatementEnd
DROP TABLE fs_moves;

-- An operation of internal/files that has begun changing the primary
-- store and has not yet recorded it (docs/sync-server.md section 4). A row
-- is committed before the first step on the backend and deleted by the
-- transaction that records the operation, so a row exists exactly while a
-- file may be between two steps; whoever next holds one of its places
-- finishes it first, as does the server when it starts.
--
-- kind names the operation; (key_a, path_a) and, for a move, (key_b,
-- path_b) are the places it holds exclusively; body is everything needed
-- to finish it without the request that began it (internal/files).
CREATE TABLE fs_intents (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind       text NOT NULL CHECK (kind IN ('write', 'meta', 'move', 'trash', 'untrash')),
    key_a      text NOT NULL,
    path_a     text NOT NULL,
    key_b      text,
    path_b     text,
    body       jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((key_b IS NULL) = (path_b IS NULL))
);

-- A version's content hash: what the file's row held when the version was
-- put aside (NULL when it was not known then). Lets the trash and the
-- versions answer "do you still hold these bytes" (docs/sync-api.md 20,
-- point 9) and lets a test check a version against its bytes.
ALTER TABLE file_versions
    ADD COLUMN content_hash bytea CHECK (content_hash IS NULL OR length(content_hash) = 32);

-- +goose Down
ALTER TABLE file_versions DROP COLUMN content_hash;
DROP TABLE fs_intents;
CREATE TABLE fs_moves (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    from_key   text NOT NULL,
    from_path  text NOT NULL,
    to_key     text NOT NULL,
    to_path    text NOT NULL,
    trash_item bigint,
    created_at timestamptz NOT NULL DEFAULT now()
);
