-- +goose Up
-- The invitation stays in Hearth. A revision gets a new opaque room,
-- tied to one configured server. Existing invitations have neither.
ALTER TABLE talk_meetings
    ADD COLUMN bigbluebutton_connection_id text,
    ADD COLUMN bigbluebutton_room_id text;
-- previous-release-safe: previous writers leave both new columns NULL, and existing rows need no scan
ALTER TABLE talk_meetings ADD CONSTRAINT talk_meetings_bigbluebutton_binding CHECK (
    (bigbluebutton_connection_id IS NULL AND bigbluebutton_room_id IS NULL)
    OR (bigbluebutton_connection_id IS NOT NULL AND bigbluebutton_connection_id ~ '^[0-9a-f]{64}$'
        AND bigbluebutton_room_id IS NOT NULL AND bigbluebutton_room_id ~ '^[0-9a-f]{32}$'
        AND conference_provider IS NULL AND conference_connection_id IS NULL AND conference_revision IS NULL
        AND plugnmeet_connection_id IS NULL AND plugnmeet_room_id IS NULL)
) NOT VALID;
CREATE UNIQUE INDEX talk_meetings_bigbluebutton_room ON talk_meetings (bigbluebutton_room_id)
    WHERE bigbluebutton_room_id IS NOT NULL;

-- A single receipt per room covers opening, admission and teardown.
-- It outlives the invitation and organiser. Only the provider's session
-- identity is kept here, never a password, participant or browser token.
CREATE TABLE bigbluebutton_cleanup (
    room_id text PRIMARY KEY CHECK (room_id ~ '^[0-9a-f]{32}$'),
    connection_id text NOT NULL CHECK (connection_id ~ '^[0-9a-f]{64}$'),
    participant_limit integer NOT NULL CHECK (participant_limit > 0),
    session_id text NOT NULL DEFAULT '',
    create_time bigint NOT NULL DEFAULT 0,
    issued boolean NOT NULL DEFAULT false,
    generation bigint NOT NULL DEFAULT 0,
    retired boolean NOT NULL DEFAULT false,
    closing boolean NOT NULL DEFAULT false,
    due_at timestamptz,
    verify_after timestamptz NOT NULL,
    completed_at timestamptz,
    CHECK ((session_id = '' AND create_time = 0 AND NOT issued)
       OR (session_id <> '' AND create_time > 0)),
    CHECK (completed_at IS NULL OR (due_at IS NULL AND NOT closing AND NOT issued))
);
CREATE INDEX bigbluebutton_cleanup_due ON bigbluebutton_cleanup (connection_id, due_at, room_id)
    WHERE due_at IS NOT NULL;
CREATE INDEX bigbluebutton_cleanup_completed ON bigbluebutton_cleanup (completed_at)
    WHERE completed_at IS NOT NULL;

-- Reserve holds a share lock on the invitation until its single write
-- commits. A cancellation either sees the reservation here or prevents
-- the reservation itself. An invitation never opened needs no teardown.
-- +goose StatementBegin
CREATE FUNCTION retire_bigbluebutton_room() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.bigbluebutton_room_id IS NOT DISTINCT FROM OLD.bigbluebutton_room_id
           AND NEW.bigbluebutton_connection_id IS NOT DISTINCT FROM OLD.bigbluebutton_connection_id
           AND NEW.room_id IS NOT DISTINCT FROM OLD.room_id AND NEW.ended_at IS NULL
           AND NEW.owner_id = OLD.owner_id THEN
            RETURN NULL;
        END IF;
    END IF;
    UPDATE bigbluebutton_cleanup SET retired = true, generation = generation + 1,
        closing = false, due_at = CASE WHEN due_at IS NOT NULL THEN now() END
    WHERE room_id = OLD.bigbluebutton_room_id AND connection_id = OLD.bigbluebutton_connection_id
      AND NOT retired;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER retire_bigbluebutton_room AFTER DELETE OR UPDATE OF
    bigbluebutton_room_id, bigbluebutton_connection_id, owner_id, ended_at, room_id ON talk_meetings
    FOR EACH ROW WHEN (OLD.bigbluebutton_room_id IS NOT NULL AND OLD.bigbluebutton_connection_id IS NOT NULL)
    EXECUTE FUNCTION retire_bigbluebutton_room();

-- +goose Down
DROP TRIGGER retire_bigbluebutton_room ON talk_meetings;
DROP FUNCTION retire_bigbluebutton_room();
DROP TABLE bigbluebutton_cleanup;
DROP INDEX talk_meetings_bigbluebutton_room;
ALTER TABLE talk_meetings DROP CONSTRAINT talk_meetings_bigbluebutton_binding;
ALTER TABLE talk_meetings DROP COLUMN bigbluebutton_room_id, DROP COLUMN bigbluebutton_connection_id;
