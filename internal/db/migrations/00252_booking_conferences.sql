-- +goose Up
-- Keep the chosen host with a booking when the organiser changes the
-- public page or reconnects another account. No credentials or join URLs.
ALTER TABLE appt_bookings
    ADD COLUMN conference_provider text,
    ADD COLUMN conference_connection_id text,
    ADD COLUMN bigbluebutton_connection_id text;
-- previous-release-safe: all three fields are NULL for previous writers
ALTER TABLE appt_bookings ADD CONSTRAINT appt_bookings_conference_binding CHECK (
    (conference_provider IS NULL AND conference_connection_id IS NULL AND bigbluebutton_connection_id IS NULL)
    OR (meeting IS NOT NULL AND plugnmeet_connection_id IS NULL AND (
        (conference_provider IS NOT NULL AND conference_provider IN ('google_meet', 'zoom', 'teams')
            AND conference_connection_id IS NOT NULL AND octet_length(conference_connection_id) = 43
            AND bigbluebutton_connection_id IS NULL)
        OR (conference_provider IS NULL AND conference_connection_id IS NULL
            AND bigbluebutton_connection_id IS NOT NULL AND bigbluebutton_connection_id ~ '^[0-9a-f]{64}$')
    ))
) NOT VALID;

-- +goose Down
ALTER TABLE appt_bookings DROP CONSTRAINT appt_bookings_conference_binding,
    DROP COLUMN conference_provider, DROP COLUMN conference_connection_id,
    DROP COLUMN bigbluebutton_connection_id;
