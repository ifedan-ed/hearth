-- +goose Up
-- Things shared with a person are listed under Files' Shared and placed
-- in their files only when they choose Add to My files
-- (docs/plans/sharing-and-sites.md, step S6). Shares made before keep
-- the old way: placed in each recipient's top folder when first seen,
-- so nothing already there, or about to appear, moves.
ALTER TABLE shares ADD COLUMN auto_place boolean NOT NULL DEFAULT false;
UPDATE shares SET auto_place = true;

-- +goose Down
ALTER TABLE shares DROP COLUMN auto_place;
