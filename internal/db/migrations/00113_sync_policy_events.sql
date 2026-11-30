-- +goose Up
-- The sync feed's policy items (docs/sync-api.md 6.3, changelog (q)): when
-- a person's effective encryption policy changes (internal/orgpolicy
-- e2eefeed.go), their home storage takes its next number for an item
-- carrying the new value, in the transaction of the change, so a device
-- that holds folders refused `e2ee_required` learns when to send them
-- again. Kept beside fs_gone rather than in it: an item names no entry,
-- and every reader of markers (the feed's chains, the content index)
-- would otherwise have to step over it. Dropped as markers are, after
-- goneDays (PruneGone raises pruned_seq, so a cursor below a dropped item
-- is answered "expired, retention").
CREATE TABLE fs_policy_events (
    storage_key text NOT NULL,
    seq         bigint NOT NULL,
    e2ee        text NOT NULL CHECK (e2ee IN ('off', 'default', 'required')),
    at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (storage_key, seq)
);
CREATE INDEX fs_policy_events_at ON fs_policy_events (at);

-- +goose Down
DROP TABLE fs_policy_events;
