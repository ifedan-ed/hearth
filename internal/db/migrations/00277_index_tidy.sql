-- +goose Up
-- The nightly tidying of search by meaning (internal/index tidy.go): how
-- far the walk over the collection is, so a restart goes on from there,
-- and what the last whole walk removed.
CREATE TABLE index_tidy (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- The collection walked and the point to go on from ('' and null: no
    -- walk under way).
    collection  text NOT NULL DEFAULT '',
    next_point  text,
    -- Documents whose points this walk has removed so far.
    removing    bigint NOT NULL DEFAULT 0,
    started_at  timestamptz,
    -- A delete failed (Qdrant was down): walk without waiting for a night.
    wanted_at   timestamptz,
    -- The last whole walk.
    finished_at timestamptz,
    removed     bigint NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE index_tidy;
