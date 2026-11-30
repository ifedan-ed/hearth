-- +goose Up
-- Scheduled jobs: each runs once, at its time to within a second or two,
-- on whichever instance claims it first (FOR UPDATE SKIP LOCKED), retried
-- with backoff when it fails. Recurring work (expiry, scans) is a job that
-- schedules its next run when it finishes.
CREATE TABLE jobs (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind         text NOT NULL,
    -- With a key, at most one job of this kind and key waits at a time
    -- (enqueueing it again moves it): "recurring", a mail's id, a share's.
    key          text,
    payload      jsonb NOT NULL DEFAULT '{}',
    run_at       timestamptz NOT NULL,
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed')),
    attempts     int NOT NULL DEFAULT 0,
    max_attempts int NOT NULL DEFAULT 5,
    locked_by    text NOT NULL DEFAULT '',
    locked_until timestamptz,
    last_error   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz
);
CREATE UNIQUE INDEX jobs_key_waiting ON jobs (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL;
CREATE INDEX jobs_due ON jobs (run_at) WHERE state = 'pending';
CREATE INDEX jobs_running ON jobs (locked_until) WHERE state = 'running';
CREATE INDEX jobs_finished ON jobs (finished_at) WHERE state IN ('done', 'failed');

-- +goose Down
DROP TABLE jobs;
