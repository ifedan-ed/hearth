-- +goose Up
-- Talk meetings (internal/talk meetings.go; docs/decisions.md, "Talk
-- meetings for events and bookings"). A meeting is a Standard Talk room of
-- kind "meeting" reached only by its link (/meet/<token>): an event's
-- "Add Talk meeting" switch or a booking page makes one, and the link goes
-- into the event and the booker's mail. Its room has no members, so it is
-- in nobody's room list; people come in by the link, Hearth people as
-- themselves and others as guests.
--
-- Expand only: the kind's CHECK is widened, a table and a column are new.

-- The kind's CHECK, widened by one kind (dropped and added again).
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_kind_check;
-- previous-release-safe: a widened CHECK (one more kind); every existing row still passes
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_kind_check CHECK (kind IN ('direct', 'group', 'file', 'self', 'meeting'));

-- One row per meeting, kept after its room is gone so that the link
-- says "This meeting has ended" rather than nothing; the ending job
-- deletes the row itself 30 days after the end (talk.MeetingsKept).
CREATE TABLE talk_meetings (
    id         bigserial PRIMARY KEY,
    -- token: the link's 22 random characters, the only way in.
    token      text NOT NULL UNIQUE CHECK (length(token) = 22),
    -- room_id: the meeting's room while it lasts; NULL once ended (the
    -- room and everything in it is deleted then).
    room_id    bigint REFERENCES talk_rooms (id) ON DELETE SET NULL,
    owner_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      text NOT NULL CHECK (length(title) <= 1000),
    -- The event's times: its first start and its last end. ends_at is
    -- NULL for a series without an end.
    starts_at  timestamptz NOT NULL,
    ends_at    timestamptz,
    -- until_at: a time the organiser chose for the link to stop; NULL
    -- for the default (the end and an hour).
    until_at   timestamptz,
    -- expires_at: when the ending job ends it: until_at, else ends_at
    -- and an hour; NULL never (a series without an end, no time set).
    expires_at timestamptz,
    ended_at   timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_meetings_owner ON talk_meetings (owner_id);
CREATE INDEX talk_meetings_room ON talk_meetings (room_id) WHERE room_id IS NOT NULL;
-- The ending job's two reads: meetings due to end, and ended ones to
-- forget.
CREATE INDEX talk_meetings_due ON talk_meetings (expires_at) WHERE ended_at IS NULL AND expires_at IS NOT NULL;
CREATE INDEX talk_meetings_ended ON talk_meetings (ended_at) WHERE ended_at IS NOT NULL;

-- A booking's meeting (its token), when its page makes one per booking.
ALTER TABLE appt_bookings ADD COLUMN meeting text;

-- +goose Down
ALTER TABLE appt_bookings DROP COLUMN meeting;
DROP TABLE talk_meetings;
DELETE FROM talk_rooms WHERE kind = 'meeting';
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_kind_check;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_kind_check CHECK (kind IN ('direct', 'group', 'file', 'self'));
