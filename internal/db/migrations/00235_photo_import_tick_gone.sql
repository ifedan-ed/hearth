-- +goose Up
-- The Immich import was removed on 2026-12-07 (67462ba8a): Immich is
-- shown live in the pickers (internal/immichlive), nothing is copied. Its
-- hourly job's row stayed, and the next run found no handler: the weekly
-- summary has said "Scheduled job photoimport.tick is failing" since.
-- A recurring kind's row is the runner's (internal/jobs: re-made at every
-- start for each kind registered), so a retired kind's goes here, as
-- photos.rescan's did in 00146. The import's tables stay until their
-- contract step (docs/todo.md, "Database").
DELETE FROM jobs WHERE kind = 'photoimport.tick';

-- +goose Down
-- Nothing to put back: no release that registers the kind can run on
-- this schema (the import's code is gone), and one that did would make
-- the row again at its start.
SELECT 1;
