-- +goose Up
-- How long a person's meetings may last, in minutes (internal/quota
-- meetings.go): their own, else the largest of their groups', else the
-- site's, else no limit, as storage quotas are (migration 00201). NULL
-- everywhere at first, so nothing changes until an admin sets one.
-- bigint, as quota_bytes is, so both are read by the same rule.
--
-- Expand only: two columns that may be empty and a new table. The
-- previous release neither reads nor writes them.
SET LOCAL lock_timeout = '5s';
-- A person's own: NULL for none of their own, -1 for their own "No limit".
ALTER TABLE users ADD COLUMN meeting_minutes bigint CHECK (meeting_minutes = -1 OR meeting_minutes BETWEEN 1 AND 525600);
-- A group's: NULL for none.
ALTER TABLE groups ADD COLUMN meeting_minutes bigint CHECK (meeting_minutes BETWEEN 1 AND 525600);

-- The site's (Administration, Meetings): one row; NULL for none.
CREATE TABLE meeting_limit (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    minutes    bigint CHECK (minutes BETWEEN 1 AND 525600),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO meeting_limit DEFAULT VALUES;

-- +goose Down
DROP TABLE meeting_limit;
ALTER TABLE groups DROP COLUMN meeting_minutes;
ALTER TABLE users DROP COLUMN meeting_minutes;
