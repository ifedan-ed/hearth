-- +goose Up
-- Interview days, led from call to call (internal/interviews): who has
-- arrived, and how an interview went against its time.

-- here_at: they pressed "I am here" on their page today.
ALTER TABLE interview_people ADD COLUMN here_at timestamptz;
-- finished_at: an interviewer ended the interview; extra: minutes they
-- added, out of the time between.
ALTER TABLE interview_places ADD COLUMN finished_at timestamptz,
    ADD COLUMN extra int NOT NULL DEFAULT 0 CHECK (extra BETWEEN 0 AND 120);

-- +goose Down
ALTER TABLE interview_places DROP COLUMN finished_at, DROP COLUMN extra;
ALTER TABLE interview_people DROP COLUMN here_at;
