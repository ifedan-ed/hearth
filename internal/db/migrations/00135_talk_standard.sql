-- +goose Up
-- Talk: Standard rooms (docs/plans/talk-standard.md; docs/talk-format.md,
-- "Standard rooms"). A room is Encrypted, as before, or Standard: the
-- server can read a Standard room, so it can search it, show its whole
-- history to anyone who joins later, let guests in by a link, have the
-- Copilot answer in it and let bots post. A room's kind is chosen when it
-- is made and never changes; existing rooms stay Encrypted.
ALTER TABLE talk_rooms ADD COLUMN standard boolean NOT NULL DEFAULT false;

-- A Standard room's message in words, for searching across chats: the
-- text, a file's name or a card's title. NULL for every sealed message,
-- and set back to NULL when its message is deleted.
ALTER TABLE talk_messages ADD COLUMN words text;
CREATE INDEX talk_messages_words ON talk_messages USING gin (to_tsvector('simple', words)) WHERE words IS NOT NULL;

-- Guests who came in by a Standard room's link with no account: a name
-- they typed and a token their browser keeps (only its SHA-256 here).
-- Their messages carry the guest's id negated as the sender. A guest
-- belongs to one room and goes with it, or when the link changes.
CREATE TABLE talk_guests (
    id         bigserial PRIMARY KEY,
    room_id    bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    token_hash bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    -- link: the room's link token they came by; a new link, or none,
    -- shuts them out (TalkSetAccess deletes them).
    link       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    seen_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_guests_room ON talk_guests (room_id);

-- +goose Down
DROP TABLE talk_guests;
DROP INDEX talk_messages_words;
ALTER TABLE talk_messages DROP COLUMN words;
ALTER TABLE talk_rooms DROP COLUMN standard;
