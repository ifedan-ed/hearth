-- +goose Up
-- Lanes and priorities for background work (internal/jobs, lanes.go).
--
-- Timed jobs (a snoozed mail, a share's expiry) keep lane '' and run as
-- before: claimed as soon as they are due, in time order. A lane is a
-- named queue of background work (Photos' metadata reading, thumbnails;
-- later the Copilot's indexer) with a fixed width across every instance:
-- at most that many of its jobs run at once, however many hearth
-- processes there are. Inside a lane the highest priority goes first
-- (someone waiting on a picture before a new upload before the bulk
-- backlog), then the earliest.
ALTER TABLE jobs ADD COLUMN lane text NOT NULL DEFAULT '' CHECK (lane ~ '^[a-z0-9-]{0,32}$'),
                 ADD COLUMN priority int NOT NULL DEFAULT 0;

-- The timed jobs' index stays as small as it was: laned work, which can be
-- a backlog of a hundred thousand, never enters it, so the snooze path
-- reads the same few rows.
DROP INDEX jobs_due;
CREATE INDEX jobs_due ON jobs (run_at) WHERE state = 'pending' AND lane = '';
CREATE INDEX jobs_lane_due ON jobs (lane, priority DESC, run_at, id) WHERE state = 'pending' AND lane <> '';

-- A lane's bulk rate: how many bulk jobs it started in the current
-- minute. One row per lane, updated in the claim's transaction (under the
-- lane's advisory lock), so the cap holds across instances.
CREATE TABLE job_lane_rates (
    lane   text PRIMARY KEY,
    minute timestamptz NOT NULL,
    used   int NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE job_lane_rates;
DROP INDEX jobs_lane_due;
DROP INDEX jobs_due;
CREATE INDEX jobs_due ON jobs (run_at) WHERE state = 'pending';
ALTER TABLE jobs DROP COLUMN priority, DROP COLUMN lane;
