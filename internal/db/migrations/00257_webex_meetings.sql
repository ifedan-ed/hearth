-- +goose Up
-- Webex joins Google Meet, Zoom and Teams as a provider people connect
-- their own account to (internal/conferenceapi). Each CHECK naming the
-- providers is widened to allow it. The previous release writes none of
-- these rows and, for one it reads, already answers "unavailable" (no
-- registration) or refuses the provider's operation as unsupported.

-- previous-release-safe: a widened CHECK; the previous release writes no 'webex' rows
ALTER TABLE conference_connection_versions DROP CONSTRAINT conference_connection_versions_provider_check,
    ADD CONSTRAINT conference_connection_versions_provider_check
        CHECK (provider IN ('google_meet', 'zoom', 'teams', 'webex'));

-- previous-release-safe: a widened CHECK; the previous release writes no 'webex' rows
ALTER TABLE conference_connections DROP CONSTRAINT conference_connections_provider_check,
    ADD CONSTRAINT conference_connections_provider_check
        CHECK (provider IN ('google_meet', 'zoom', 'teams', 'webex'));

-- previous-release-safe: a widened CHECK; the previous release writes no 'webex' rows
ALTER TABLE conference_occurrences DROP CONSTRAINT conference_occurrences_provider_check,
    ADD CONSTRAINT conference_occurrences_provider_check
        CHECK (provider IN ('google_meet', 'zoom', 'teams', 'webex'));

-- previous-release-safe: a widened CHECK; the previous release writes no 'webex' bookings
ALTER TABLE appt_bookings DROP CONSTRAINT appt_bookings_conference_binding,
    ADD CONSTRAINT appt_bookings_conference_binding CHECK (
    (conference_provider IS NULL AND conference_connection_id IS NULL AND bigbluebutton_connection_id IS NULL)
    OR (meeting IS NOT NULL AND plugnmeet_connection_id IS NULL AND (
        (conference_provider IS NOT NULL AND conference_provider IN ('google_meet', 'zoom', 'teams', 'webex')
            AND conference_connection_id IS NOT NULL AND octet_length(conference_connection_id) = 43
            AND bigbluebutton_connection_id IS NULL)
        OR (conference_provider IS NULL AND conference_connection_id IS NULL
            AND bigbluebutton_connection_id IS NOT NULL AND bigbluebutton_connection_id ~ '^[0-9a-f]{64}$')
    ))
) NOT VALID;

-- +goose Down
ALTER TABLE appt_bookings DROP CONSTRAINT appt_bookings_conference_binding,
    ADD CONSTRAINT appt_bookings_conference_binding CHECK (
    (conference_provider IS NULL AND conference_connection_id IS NULL AND bigbluebutton_connection_id IS NULL)
    OR (meeting IS NOT NULL AND plugnmeet_connection_id IS NULL AND (
        (conference_provider IS NOT NULL AND conference_provider IN ('google_meet', 'zoom', 'teams')
            AND conference_connection_id IS NOT NULL AND octet_length(conference_connection_id) = 43
            AND bigbluebutton_connection_id IS NULL)
        OR (conference_provider IS NULL AND conference_connection_id IS NULL
            AND bigbluebutton_connection_id IS NOT NULL AND bigbluebutton_connection_id ~ '^[0-9a-f]{64}$')
    ))
) NOT VALID;
ALTER TABLE conference_occurrences DROP CONSTRAINT conference_occurrences_provider_check,
    ADD CONSTRAINT conference_occurrences_provider_check CHECK (provider IN ('google_meet', 'zoom', 'teams'));
ALTER TABLE conference_connections DROP CONSTRAINT conference_connections_provider_check,
    ADD CONSTRAINT conference_connections_provider_check CHECK (provider IN ('google_meet', 'zoom', 'teams'));
ALTER TABLE conference_connection_versions DROP CONSTRAINT conference_connection_versions_provider_check,
    ADD CONSTRAINT conference_connection_versions_provider_check CHECK (provider IN ('google_meet', 'zoom', 'teams'));
