-- +goose Up
-- The server's half of the sync rulings of 2026-11-25 (docs/sync.md 3.17).

-- The sync feed's restore guard (docs/sync-api.md 6.8, ruling R29). The
-- server keeps a random lineage value in two places: this row, and a file
-- outside the database and the primary store (SYNC_LINEAGE_DIR), which no
-- backup holds and no restore writes. It renews both every minute or less;
-- a database put back from a backup brings back an older value, which the
-- next comparison finds, and every storage gets a new epoch
-- (internal/changes, lineage.go). It replaces the restore mark of every
-- 1000 numbers that was kept in the primary store (sync/restore-mark.json),
-- which a restore of fewer numbers, or of database and files together,
-- passed unseen.
CREATE TABLE sync_lineage (
    -- One row only.
    one     boolean PRIMARY KEY DEFAULT true CHECK (one),
    value   text NOT NULL,
    renewed timestamptz NOT NULL DEFAULT now()
);

-- Every time new epochs were made, by the command or by the guard, and
-- why: the record an operator reads (`hearth sync status`).
CREATE TABLE sync_new_epochs (
    id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at     timestamptz NOT NULL DEFAULT now(),
    reason text NOT NULL
);

-- The sync token's rotation (docs/sync-api.md 3.4, ruling R28): the
-- replaced token works for 60 seconds after the new one's first use, for
-- requests already on their way; when it was replaced is kept for that.
-- NULL on tokens replaced before this ruling: their window is over.
ALTER TABLE sync_device_tokens ADD COLUMN retired_at timestamptz;

-- +goose Down
ALTER TABLE sync_device_tokens DROP COLUMN retired_at;
DROP TABLE sync_new_epochs;
DROP TABLE sync_lineage;
