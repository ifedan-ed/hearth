-- +goose Up
-- A meeting on the configured Jitsi Meet server (internal/jitsi). As for
-- BigBlueButton, the invitation stays in Hearth and each revision gets a
-- new unguessable room, tied to one configured server; Jitsi has no
-- session to open or close, so nothing more is kept. Existing invitations
-- and bookings have neither.
ALTER TABLE talk_meetings
    ADD COLUMN jitsi_connection_id text,
    ADD COLUMN jitsi_room_id text;
-- previous-release-safe: previous writers leave both new columns NULL, and existing rows need no scan
ALTER TABLE talk_meetings ADD CONSTRAINT talk_meetings_jitsi_binding CHECK (
    (jitsi_connection_id IS NULL AND jitsi_room_id IS NULL)
    OR (jitsi_connection_id IS NOT NULL AND jitsi_connection_id ~ '^[0-9a-f]{64}$'
        AND jitsi_room_id IS NOT NULL AND jitsi_room_id ~ '^[0-9a-f]{32}$'
        AND conference_provider IS NULL AND conference_connection_id IS NULL AND conference_revision IS NULL
        AND plugnmeet_connection_id IS NULL AND plugnmeet_room_id IS NULL
        AND bigbluebutton_connection_id IS NULL AND bigbluebutton_room_id IS NULL)
) NOT VALID;
CREATE UNIQUE INDEX talk_meetings_jitsi_room ON talk_meetings (jitsi_room_id)
    WHERE jitsi_room_id IS NOT NULL;

-- A booking keeps the server it was made on, as with BigBlueButton.
ALTER TABLE appt_bookings ADD COLUMN jitsi_connection_id text;
-- previous-release-safe: previous writers leave the new column NULL
ALTER TABLE appt_bookings ADD CONSTRAINT appt_bookings_jitsi_binding CHECK (
    jitsi_connection_id IS NULL
    OR (jitsi_connection_id ~ '^[0-9a-f]{64}$' AND meeting IS NOT NULL
        AND plugnmeet_connection_id IS NULL AND conference_provider IS NULL
        AND conference_connection_id IS NULL AND bigbluebutton_connection_id IS NULL)
) NOT VALID;

-- +goose Down
ALTER TABLE appt_bookings DROP CONSTRAINT appt_bookings_jitsi_binding, DROP COLUMN jitsi_connection_id;
DROP INDEX talk_meetings_jitsi_room;
ALTER TABLE talk_meetings DROP CONSTRAINT talk_meetings_jitsi_binding;
ALTER TABLE talk_meetings DROP COLUMN jitsi_room_id, DROP COLUMN jitsi_connection_id;
