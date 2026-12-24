-- +goose Up
-- Interview days, on the day (internal/interviews overview.go): whose page
-- is open now, and words between the organiser and the people.

ALTER TABLE interview_people ADD COLUMN seen_at timestamptz;

-- One row for each reader. from_person: written by this person to the
-- organiser; otherwise by the organiser to them.
CREATE TABLE interview_messages (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    person_id   bigint NOT NULL REFERENCES interview_people (id) ON DELETE CASCADE,
    from_person boolean NOT NULL,
    text        text NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    at          timestamptz NOT NULL
);
CREATE INDEX interview_messages_person ON interview_messages (person_id, id);

-- +goose Down
DROP TABLE interview_messages;
ALTER TABLE interview_people DROP COLUMN seen_at;
