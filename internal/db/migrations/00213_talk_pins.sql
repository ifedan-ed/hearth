-- +goose Up
-- Pinned messages in a Talk chat (internal/talk pins.go): any member pins
-- a written message so everyone in the chat sees it in the chat's pinned
-- bar. The server knows only which message (its seq), never what it says:
-- the message stays sealed (or plain, in a Standard chat) where it is.
--
-- Expand only: a new table. A pin goes with its room; a message deleted
-- for everyone takes its pin with it (talk.Service.delivered).
CREATE TABLE talk_pins (
    room_id   bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    seq       bigint NOT NULL CHECK (seq > 0),
    pinned_by bigint NOT NULL,
    pinned_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, seq)
);

-- +goose Down
DROP TABLE talk_pins;
