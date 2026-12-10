-- +goose Up
-- A lane's failed jobs, for the lanes' counts (LaneCounts: Admin, Jobs,
-- and the metrics read every 15 s). Waiting and running jobs already have
-- their partial indexes (jobs_lane_due, jobs_running); failed ones had
-- none, so the count read the whole table, finished jobs and all: 70,000
-- rows on live for the 23 that had failed, 39,000 times in eight days
-- (docs/performance.md, "The database, second pass"). A job's row enters
-- this index only when it fails for good, so the queue's everyday writes
-- (enqueue, claim, finish) do not touch it.
CREATE INDEX jobs_failed ON jobs (lane) WHERE state = 'failed';

-- +goose Down
DROP INDEX jobs_failed;
