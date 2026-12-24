-- +goose Up
-- Interview days (internal/interviews): a common session that people come
-- into with their camera and microphone off, as listeners to whoever speaks.
ALTER TABLE interview_events ADD COLUMN quiet boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE interview_events DROP COLUMN quiet;
