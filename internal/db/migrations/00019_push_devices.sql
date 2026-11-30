-- +goose Up
-- Phones that receive push notifications from Hearth's phone app. Each is
-- bound to the app session that registered it (session_id: the session's
-- hashed ID, internal/auth/session), so a sign-out stops its pushes; a row
-- whose session has ended is dropped when a push finds it.
CREATE TABLE push_devices (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id          bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    session_id       text NOT NULL,
    platform         text NOT NULL CHECK (platform IN ('ios', 'android')),
    -- The APNs device token (hex) or the FCM registration token.
    token            text NOT NULL UNIQUE,
    -- iOS only: which APNs service the token belongs to (a development
    -- build's tokens work only on the sandbox).
    apns_environment text CHECK (apns_environment IN ('production', 'development')),
    created_at       timestamptz NOT NULL DEFAULT now(),
    last_used_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((platform = 'ios') = (apns_environment IS NOT NULL))
);
CREATE INDEX push_devices_user ON push_devices (user_id);
CREATE INDEX push_devices_session ON push_devices (session_id);

-- +goose Down
DROP TABLE push_devices;
