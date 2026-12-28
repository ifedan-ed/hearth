-- +goose Up
-- Messages that expire, and people banned from a group (internal/talk
-- expiry.go, bans.go). Expand only: new columns with defaults, new indexes
-- and a new table.

-- expire_secs: messages sent from now on go so many seconds after they were
-- sent; 0: never. expired: how many of the chat's messages have gone, so a
-- device that was away knows it missed some (the list's "removed").
ALTER TABLE talk_rooms
    ADD COLUMN expire_secs integer NOT NULL DEFAULT 0 CHECK (expire_secs BETWEEN 0 AND 2419200),
    ADD COLUMN expired bigint NOT NULL DEFAULT 0;

-- When a written message goes. It leaves its place behind (kind 0, no body),
-- which numbers and unread counts are kept against.
ALTER TABLE talk_messages ADD COLUMN expires_at timestamptz;
CREATE INDEX talk_messages_expire ON talk_messages (expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX talk_messages_expired ON talk_messages (room_id, seq) WHERE kind = 0;

-- When a file uploaded into the chat goes: with the message it is in.
ALTER TABLE talk_attachments ADD COLUMN expires_at timestamptz;
CREATE INDEX talk_attachments_expire ON talk_attachments (expires_at) WHERE expires_at IS NOT NULL;

-- Who may not come back into a group, until its owner says otherwise.
CREATE TABLE talk_bans (
    room_id   bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    user_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    banned_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, user_id)
);
CREATE INDEX talk_bans_user ON talk_bans (user_id);

-- +goose Down
DROP TABLE talk_bans;
DROP INDEX talk_attachments_expire;
ALTER TABLE talk_attachments DROP COLUMN expires_at;
DROP INDEX talk_messages_expired;
DROP INDEX talk_messages_expire;
ALTER TABLE talk_messages DROP COLUMN expires_at;
ALTER TABLE talk_rooms DROP COLUMN expire_secs, DROP COLUMN expired;
