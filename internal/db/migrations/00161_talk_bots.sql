-- +goose Up
-- Talk's bots (internal/talkbots; docs/plans/talk-standard.md, section 4).
-- Bots post only into Standard rooms, as the server (sender 0).
--
-- A webhook is a secret address that posts into one room: made by an
-- admin or the room's owner; only its token's SHA-256 is kept, so the
-- address is shown once. An outgoing bot is an address Hearth sends a
-- room's messages to, signed with its secret (sealed with the master key,
-- since signing needs it back), in the rooms it is let into; whatever it
-- answers is posted into the room.
CREATE TABLE talk_bots (
    id            bigserial PRIMARY KEY,
    kind          text NOT NULL CHECK (kind IN ('webhook', 'outgoing')),
    name          text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    -- enabled: off, a webhook answers as if it were not there and an
    -- outgoing bot is sent nothing.
    enabled       boolean NOT NULL DEFAULT true,
    -- A webhook's room and its token's hash.
    room_id       bigint REFERENCES talk_rooms (id) ON DELETE CASCADE,
    token_hash    bytea UNIQUE CHECK (length(token_hash) = 32),
    -- An outgoing bot's address and sealed secret.
    url           text CHECK (length(url) <= 2048),
    secret_sealed bytea,
    -- allow_private: the admin lets the bot's address be on a private
    -- network (a bot on the same machine or LAN); otherwise only the open
    -- internet is reached (internal/linkfetch).
    allow_private boolean NOT NULL DEFAULT false,
    -- any_room: a Standard room's owner may add the bot themselves;
    -- otherwise only the rooms the admin chose (talk_bot_rooms).
    any_room      boolean NOT NULL DEFAULT false,
    -- per_minute: the most messages the bot may post in a minute.
    per_minute    integer NOT NULL DEFAULT 20 CHECK (per_minute BETWEEN 1 AND 600),
    created_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'webhook' AND room_id IS NOT NULL AND token_hash IS NOT NULL)
        OR (kind = 'outgoing' AND url IS NOT NULL AND secret_sealed IS NOT NULL))
);
CREATE INDEX talk_bots_room ON talk_bots (room_id) WHERE room_id IS NOT NULL;
CREATE INDEX talk_bots_created_by ON talk_bots (created_by);

-- The rooms an outgoing bot is in: chosen by an admin, or added by the
-- room's owner when the bot may go in any room.
CREATE TABLE talk_bot_rooms (
    bot_id   bigint NOT NULL REFERENCES talk_bots (id) ON DELETE CASCADE,
    room_id  bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    added_by bigint REFERENCES users (id) ON DELETE SET NULL,
    added_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (bot_id, room_id)
);
CREATE INDEX talk_bot_rooms_room ON talk_bot_rooms (room_id);
CREATE INDEX talk_bot_rooms_added_by ON talk_bot_rooms (added_by);

-- +goose Down
DROP TABLE talk_bot_rooms;
DROP TABLE talk_bots;
