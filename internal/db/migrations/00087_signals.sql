-- +goose Up
-- Signals (docs/plans/one-index.md, step d): per person, a faded count
-- for each thing they opened, edited or shared and each person they
-- mail, meet or share with. One number a thing, never a log of what
-- somebody did; read only inside that person's own searches, to rank.
CREATE TABLE signals (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- An index kind ('file' for files and Notes pages, 'mail', ...) or
    -- 'person'.
    kind    text NOT NULL,
    -- The index's ref of the thing; for 'person' an address or a user
    -- name, lower case.
    ref     text NOT NULL,
    -- The count as of `at`: it halves every 30 days (internal/signals).
    weight  real NOT NULL,
    at      timestamptz NOT NULL,
    PRIMARY KEY (user_id, kind, ref)
);

-- "Personal ranking" (Administration, Search index): off, nothing is
-- recorded or used.
ALTER TABLE index_settings ADD COLUMN signals boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE index_settings DROP COLUMN signals;
DROP TABLE signals;
