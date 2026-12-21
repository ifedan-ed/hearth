-- +goose Up
-- A scheduler gives each occurrence revision its own opaque room ID. The
-- active provider session (sid) can change while its invitation is valid.
-- Only a successful provider lookup binds a sid. A callback never can.
CREATE TABLE plugnmeet_rooms (
    room_id text PRIMARY KEY CHECK (octet_length(room_id) BETWEEN 1 AND 128),
    connection_id text NOT NULL,
    owner_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    policy text NOT NULL,
    expires_at timestamptz NOT NULL,
    sid text NOT NULL CHECK (octet_length(sid) BETWEEN 1 AND 256)
);
CREATE INDEX plugnmeet_rooms_owner ON plugnmeet_rooms (owner_id);
CREATE INDEX plugnmeet_rooms_expiry ON plugnmeet_rooms (expires_at);

-- The provider retries a notification with its original event id. A
-- session also ends just once if the notification gets a second id.
-- No raw callback, participant details, room title or link is kept.
CREATE TABLE plugnmeet_ends (
    connection_id text NOT NULL,
    event_id text NOT NULL CHECK (octet_length(event_id) BETWEEN 1 AND 256),
    room_id text NOT NULL REFERENCES plugnmeet_rooms (room_id) ON DELETE CASCADE,
    sid text NOT NULL CHECK (octet_length(sid) BETWEEN 1 AND 256),
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (connection_id, event_id),
    UNIQUE (room_id, sid)
);

-- +goose Down
DROP TABLE plugnmeet_ends;
DROP TABLE plugnmeet_rooms;
