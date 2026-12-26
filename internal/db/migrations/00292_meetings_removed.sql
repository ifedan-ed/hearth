-- +goose Up
-- What a person took off their own Meetings page (internal/meetings,
-- Remove): a meeting they were invited to with all its times, one time of
-- a series, or an event of their own calendar. Only their lists change:
-- the meeting, its other people and the event stay. A row goes with the
-- person and with what it names. Expand only: a new table, which the
-- previous release never reads or writes.
CREATE TABLE meetings_removed (
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    meeting_id bigint REFERENCES talk_meetings (id) ON DELETE CASCADE,
    time_id    bigint REFERENCES talk_meeting_times (id) ON DELETE CASCADE,
    object_id  bigint REFERENCES pim_objects (id) ON DELETE CASCADE,
    CHECK (num_nonnulls(meeting_id, time_id, object_id) = 1),
    -- Once each, and what the lists read a person's removals by.
    UNIQUE NULLS NOT DISTINCT (user_id, object_id, meeting_id, time_id)
);
-- The foreign keys' own.
CREATE INDEX meetings_removed_meeting ON meetings_removed (meeting_id) WHERE meeting_id IS NOT NULL;
CREATE INDEX meetings_removed_time ON meetings_removed (time_id) WHERE time_id IS NOT NULL;
CREATE INDEX meetings_removed_object ON meetings_removed (object_id) WHERE object_id IS NOT NULL;

-- +goose Down
DROP TABLE meetings_removed;
