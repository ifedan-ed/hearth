-- +goose Up
-- A Talk meeting's lobby (internal/talk lobby.go; docs/decisions.md,
-- "Talk meetings: the lobby and the chat"). Whoever has the link and is
-- not the organiser or a Hearth member of the event waits until the
-- organiser or a member lets them in, unless the organiser chose "Let
-- people in directly".
--
-- Expand only: two columns with defaults and a new table.

-- open_door: "Let people in directly" (nobody waits).
ALTER TABLE talk_meetings ADD COLUMN open_door boolean NOT NULL DEFAULT false;
-- invitees: the Hearth people among the event's attendees (the calendar
-- hook keeps it); they come in without waiting and may let others in.
ALTER TABLE talk_meetings ADD COLUMN invitees bigint[] NOT NULL DEFAULT '{}';

-- Who asked to come in, by the identity the call knows them by (a
-- person's id, a guest's id negated), and what was decided. Part of the
-- meeting's room: deleted with it when the meeting ends.
CREATE TABLE talk_meeting_waits (
    room_id  bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    who      bigint NOT NULL CHECK (who <> 0),
    name     text NOT NULL CHECK (length(name) <= 400),
    state    text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'admitted', 'refused')),
    asked_at timestamptz NOT NULL DEFAULT now(),
    -- seen_at: the waiting page's last knock; one gone quiet for a while
    -- is no longer listed as waiting.
    seen_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, who)
);

-- +goose Down
DROP TABLE talk_meeting_waits;
ALTER TABLE talk_meetings DROP COLUMN invitees;
ALTER TABLE talk_meetings DROP COLUMN open_door;
