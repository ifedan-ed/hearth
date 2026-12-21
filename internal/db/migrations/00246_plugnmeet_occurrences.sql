-- +goose Up
-- The provider and its opaque room belong to one revision of a meeting.
-- A NULL choice keeps existing bookings and Talk links unchanged.
ALTER TABLE talk_meetings ADD COLUMN plugnmeet_connection_id text,
    ADD COLUMN plugnmeet_room_id text;
CREATE UNIQUE INDEX talk_meetings_plugnmeet_room ON talk_meetings (plugnmeet_room_id)
    WHERE plugnmeet_room_id IS NOT NULL;
ALTER TABLE appt_bookings ADD COLUMN plugnmeet_connection_id text;

-- Only the original calendar item controls its meeting. A CalDAV move
-- preserves the object's id. The link survives item removal long enough
-- for the delete hook to retire the meeting, so object_id has no FK.
CREATE TABLE talk_meeting_events (
    meeting_id bigint PRIMARY KEY REFERENCES talk_meetings(id) ON DELETE CASCADE,
    object_id bigint NOT NULL
);

-- Write before asking the provider to create a room. This record must
-- survive deletion of the invitation, its organiser and the session
-- receipt. No provider credentials or invitation tokens are stored here.
CREATE TABLE plugnmeet_cleanup (
    room_id text PRIMARY KEY,
    connection_id text NOT NULL,
    issued_sid text,
    generation bigint NOT NULL DEFAULT 0,
    retired boolean NOT NULL DEFAULT false,
    closing boolean NOT NULL DEFAULT false,
    due_at timestamptz,
    verify_after timestamptz,
    completed_at timestamptz
);
CREATE INDEX plugnmeet_cleanup_due ON plugnmeet_cleanup (connection_id, due_at, room_id)
    WHERE due_at IS NOT NULL;
CREATE INDEX plugnmeet_cleanup_completed ON plugnmeet_cleanup (completed_at)
    WHERE completed_at IS NOT NULL;

-- An installation already using the connector may have active sessions.
INSERT INTO plugnmeet_cleanup (room_id, connection_id, issued_sid, due_at)
SELECT room_id, connection_id, sid, expires_at FROM plugnmeet_rooms;

-- Retire only the previous revision. A reservation racing its removal
-- either commits first and is queued here or encounters the retired row
-- and cannot start. A room nobody tried to open needs no provider call.
-- +goose StatementBegin
CREATE FUNCTION retire_plugnmeet_room() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.plugnmeet_room_id IS NOT DISTINCT FROM OLD.plugnmeet_room_id
           AND NEW.plugnmeet_connection_id IS NOT DISTINCT FROM OLD.plugnmeet_connection_id
           AND NEW.ended_at IS NULL
           AND (OLD.room_id IS NULL OR NEW.room_id IS NOT NULL) THEN
            RETURN NULL;
        END IF;
    END IF;
    INSERT INTO plugnmeet_cleanup AS c (room_id, connection_id, retired, completed_at)
    VALUES (OLD.plugnmeet_room_id, OLD.plugnmeet_connection_id, true, now())
    ON CONFLICT (room_id) DO UPDATE
        SET retired = true, generation = c.generation + 1, closing = false,
            due_at = CASE WHEN c.due_at IS NOT NULL THEN now() END
        WHERE c.connection_id = EXCLUDED.connection_id AND NOT c.retired;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER retire_plugnmeet_room AFTER DELETE OR UPDATE OF
    plugnmeet_room_id, plugnmeet_connection_id, ended_at, room_id ON talk_meetings
    FOR EACH ROW WHEN (OLD.plugnmeet_room_id IS NOT NULL AND OLD.plugnmeet_connection_id IS NOT NULL)
    EXECUTE FUNCTION retire_plugnmeet_room();

-- +goose Down
DROP TABLE talk_meeting_events;
DROP TRIGGER retire_plugnmeet_room ON talk_meetings;
DROP FUNCTION retire_plugnmeet_room();
DROP TABLE plugnmeet_cleanup;
ALTER TABLE appt_bookings DROP COLUMN plugnmeet_connection_id;
DROP INDEX talk_meetings_plugnmeet_room;
ALTER TABLE talk_meetings DROP COLUMN plugnmeet_room_id, DROP COLUMN plugnmeet_connection_id;
