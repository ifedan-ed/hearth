-- +goose Up
-- Archives in Files (internal/archives; docs/decisions.md, "Archives in
-- Files"): compressing to zip and extracting zip, tar and RAR, run as
-- jobs in the "archives" lane.

-- How much one extraction may make, against zip bombs: one row, the
-- admins' (Administration, Archives). max_bytes: all the files together
-- (10 GB); max_files: files and folders (100,000); max_ratio: how much an
-- entry or the whole archive may grow (200 times; judged past 10 MB).
CREATE TABLE archive_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    max_bytes  bigint NOT NULL DEFAULT 10737418240 CHECK (max_bytes BETWEEN 1048576 AND 1099511627776),
    max_files  int NOT NULL DEFAULT 100000 CHECK (max_files BETWEEN 1 AND 10000000),
    max_ratio  int NOT NULL DEFAULT 200 CHECK (max_ratio BETWEEN 10 AND 100000),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO archive_settings DEFAULT VALUES;

-- One compress or extract a person started, for its progress and its
-- Cancel. done and total are bytes: read from the files compressed, or
-- read of the archive extracted. made lists the top items an extraction
-- has made so far, so a cancelled, failed or restarted run takes them
-- away again; result is the zip or folder made, once done. Rows go a day
-- after they end (the hourly sweep). The password never comes here: it
-- rides sealed in the job's payload.
CREATE TABLE archive_jobs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('compress', 'extract')),
    state       text NOT NULL DEFAULT 'queued'
                CHECK (state IN ('queued', 'running', 'cancelling', 'cancelled', 'done', 'failed')),
    name        text NOT NULL CHECK (length(name) <= 255),
    done        bigint NOT NULL DEFAULT 0,
    total       bigint NOT NULL DEFAULT 0,
    files       int NOT NULL DEFAULT 0,
    made        text[] NOT NULL DEFAULT '{}',
    result      text NOT NULL DEFAULT '',
    code        text NOT NULL DEFAULT '',
    error       text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX archive_jobs_user ON archive_jobs (user_id, id DESC);
CREATE INDEX archive_jobs_finished ON archive_jobs (finished_at) WHERE finished_at IS NOT NULL;

-- +goose Down
DROP TABLE archive_jobs;
DROP TABLE archive_settings;
