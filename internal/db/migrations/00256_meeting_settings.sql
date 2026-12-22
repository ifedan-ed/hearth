-- +goose Up
-- What an admin saved in Administration, Meetings for a meeting service
-- the deployment's settings leave off (internal/meetingsettings). Plain
-- settings (an address, a client id) as text; the secrets as one sealed
-- object (the master key, internal/secretbox), never readable here.
-- A new table: the previous release neither reads nor writes it.
CREATE TABLE meeting_settings (
    service text PRIMARY KEY
        CHECK (service IN ('plugnmeet', 'bigbluebutton', 'jitsi', 'zoom', 'google_meet', 'teams', 'webex')),
    plain jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(plain) = 'object'),
    secrets_sealed bytea,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE meeting_settings;
