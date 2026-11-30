-- +goose Up
-- Devices of Hearth's own sync engine (docs/sync-api.md section 3) and the
-- instance's identity (section 2).

-- One row, made when the database is made: the instance's id. A restored
-- backup keeps it (it is the same server); a rebuilt instance has a new
-- one, and every sync client stops and asks before trusting it
-- (docs/sync.md 3.11).
CREATE TABLE hearth_instance (
    one boolean PRIMARY KEY DEFAULT true CHECK (one),
    id  uuid NOT NULL DEFAULT gen_random_uuid()
);
INSERT INTO hearth_instance DEFAULT VALUES;

-- A device that syncs: a row of the person's device list (Settings,
-- Devices). auth says how it signs in: 'token' (its own sync token, from
-- the browser grant), 'app' (the phone app's session, session_id) or
-- 'password' (an app password, app_password_id). A device ends with the
-- credential that made it: the app password's row cascades here, the
-- session is checked on every request.
CREATE TABLE sync_devices (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id         bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    platform        text NOT NULL CHECK (platform IN ('linux', 'macos', 'windows', 'ios', 'android')),
    client          text NOT NULL CHECK (length(client) BETWEEN 1 AND 100),
    auth            text NOT NULL CHECK (auth IN ('token', 'app', 'password')),
    app_password_id bigint REFERENCES app_passwords (id) ON DELETE CASCADE,
    session_id      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    -- NULL until the device's first request: a grant whose token was never
    -- collected (its answer lost) leaves such a row, removed after a day.
    last_seen_at    timestamptz,
    last_address    text NOT NULL DEFAULT '',
    CHECK ((auth = 'password') = (app_password_id IS NOT NULL)),
    CHECK ((auth = 'app') = (session_id IS NOT NULL))
);
CREATE INDEX sync_devices_user ON sync_devices (user_id);

-- The tokens of 'token' devices, kept as SHA-256. state: 'current' (the
-- one in use), 'next' (handed out by a rotation, not used yet; the
-- current one keeps working until it is), 'old' (replaced: presenting it
-- again means two holders, and the device is removed). At most one
-- current and one next per device.
CREATE TABLE sync_device_tokens (
    token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
    device_id  bigint NOT NULL REFERENCES sync_devices (id) ON DELETE CASCADE,
    state      text NOT NULL CHECK (state IN ('current', 'next', 'old')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX sync_device_tokens_live ON sync_device_tokens (device_id, state) WHERE state IN ('current', 'next');

-- Acknowledgements (POST /sync/ack) belong to a device and go with it.
-- Nothing wrote them before devices existed, so the table is made anew
-- with the device as a key rather than a free text.
DROP TABLE sync_acks;
CREATE TABLE sync_acks (
    device_id   bigint NOT NULL REFERENCES sync_devices (id) ON DELETE CASCADE,
    mount       text NOT NULL,
    storage_key text NOT NULL,
    epoch       text NOT NULL,
    seq         bigint NOT NULL,
    at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, mount)
);
CREATE INDEX sync_acks_storage ON sync_acks (storage_key);

-- +goose Down
DROP TABLE sync_acks;
CREATE TABLE sync_acks (
    device_id   text NOT NULL,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    mount       text NOT NULL,
    storage_key text NOT NULL,
    epoch       text NOT NULL,
    seq         bigint NOT NULL,
    at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, mount)
);
CREATE INDEX sync_acks_storage ON sync_acks (storage_key);
DROP TABLE sync_device_tokens, sync_devices, hearth_instance;
