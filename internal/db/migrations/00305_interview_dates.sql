-- +goose Up
-- Applicants of an interview season choose their date (internal/interviews
-- dates.go), and the order of the season's score list. Expand only.

-- notice: a day can be chosen, changed or cancelled until so many days
-- before it.
ALTER TABLE interview_seasons ADD COLUMN notice int NOT NULL DEFAULT 7 CHECK (notice BETWEEN 1 AND 90);

-- How many applicants a day takes when they choose; none: it is not open.
ALTER TABLE interview_days ADD COLUMN open_places int CHECK (open_places BETWEEN 1 AND 100);

-- Their link holds a secret made from this row and link_no; only its SHA-256
-- is kept. rev counts the changes of their date: a mail about an older one is
-- not sent, and a calendar takes the newer. wait_day: the full day they wait
-- for, since wait_since.
-- place: where the organiser put them in the season's score list; while names
-- are hidden there, they have a number given at random (blind_no) and a place
-- of its own (blind_place).
ALTER TABLE interview_applicants
    ADD COLUMN link_no int NOT NULL DEFAULT 0,
    ADD COLUMN token_hash bytea,
    ADD COLUMN invited_at timestamptz,
    ADD COLUMN undelivered boolean NOT NULL DEFAULT false,
    ADD COLUMN rev int NOT NULL DEFAULT 0,
    ADD COLUMN wait_day bigint REFERENCES interview_days (id) ON DELETE SET NULL,
    ADD COLUMN wait_since timestamptz,
    ADD COLUMN place int,
    ADD COLUMN blind_no int,
    ADD COLUMN blind_place int;
CREATE INDEX interview_applicants_wait ON interview_applicants (wait_day) WHERE wait_day IS NOT NULL;
CREATE UNIQUE INDEX interview_applicants_token ON interview_applicants (token_hash) WHERE token_hash IS NOT NULL;

-- Who came to a day or left it by their own choice after its timetable was
-- worked out, until the organiser has seen it.
CREATE TABLE interview_changes (
    id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    day_id bigint NOT NULL REFERENCES interview_days (id) ON DELETE CASCADE,
    name   text NOT NULL,
    came   boolean NOT NULL,
    at     timestamptz NOT NULL
);
CREATE INDEX interview_changes_day ON interview_changes (day_id);

-- +goose Down
DROP TABLE interview_changes;
ALTER TABLE interview_applicants DROP COLUMN link_no, DROP COLUMN token_hash, DROP COLUMN invited_at, DROP COLUMN undelivered, DROP COLUMN rev,
    DROP COLUMN wait_day, DROP COLUMN wait_since, DROP COLUMN place, DROP COLUMN blind_no, DROP COLUMN blind_place;
ALTER TABLE interview_days DROP COLUMN open_places;
ALTER TABLE interview_seasons DROP COLUMN notice;
