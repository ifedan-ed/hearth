-- +goose Up
-- Calls in chats between servers (internal/talk farcalls.go;
-- docs/talk-servers.md, "Calls"). The chat's host carries them.
--
-- Expand only: new columns, empty or with defaults.

-- A call another server carries has its number there (host_call), and here
-- a copy with the ids of this server; told_at is the host's time of what
-- was last heard of it.
ALTER TABLE talk_calls ADD COLUMN host_call bigint,
    ADD COLUMN told_at timestamptz;

-- Where the host of a chat of another server carries its calls: the address
-- of its LiveKit for browsers ('': it has none, or has not said).
ALTER TABLE talk_rooms ADD COLUMN calls_url text NOT NULL DEFAULT '';

-- +goose Down
DELETE FROM talk_calls WHERE host_call IS NOT NULL;
ALTER TABLE talk_rooms DROP COLUMN calls_url;
ALTER TABLE talk_calls DROP COLUMN told_at, DROP COLUMN host_call;
