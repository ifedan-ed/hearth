-- +goose Up
-- Talk between servers (internal/talk servers.go; docs/decisions.md, "Talk
-- between Hearth servers"). The server a chat was started on numbers its
-- messages; the others keep a copy with the same numbers.
--
-- Expand only: new columns with defaults and new tables; the trigger's
-- function also takes away a chat nobody here is left in.

-- host: the server that numbers the chat's messages ('' for this one), and
-- host_room the chat's number there. far: people of other servers are in
-- it, whichever server numbers it.
ALTER TABLE talk_rooms ADD COLUMN host text NOT NULL DEFAULT '',
    ADD COLUMN host_room bigint NOT NULL DEFAULT 0,
    ADD COLUMN far boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX talk_rooms_host ON talk_rooms (host, host_room) WHERE host <> '';

-- The other servers of a chat numbered here, each with the last message it
-- has said it holds; after a failure it is tried again at next_at.
CREATE TABLE talk_followers (
    room_id  bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    server   text NOT NULL,
    sent_seq bigint NOT NULL DEFAULT 0,
    tries    integer NOT NULL DEFAULT 0,
    next_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, server)
);
CREATE INDEX talk_followers_next ON talk_followers (next_at);

-- What is known of a person of another server besides their row in users:
-- their server, and what it calls the account, so that somebody given the
-- address later is not taken for them.
CREATE TABLE talk_far_people (
    user_id bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    server  text NOT NULL,
    account text NOT NULL DEFAULT ''
);

-- Whether a person here and one of another server chat:
--   asked     the person here asked, and waits
--   refused   and was told no
--   waiting   the other asked, and waits
--   declined  and was told no: asking again changes nothing
--   accepted  they chat
-- room is the chat's number on the other server, when it asked. told is
-- false while the other server has not heard yet that it was accepted.
CREATE TABLE talk_contacts (
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    far_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    state      text NOT NULL CHECK (state IN ('asked', 'refused', 'waiting', 'declined', 'accepted')),
    room       bigint NOT NULL DEFAULT 0,
    told       boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, far_id)
);
CREATE INDEX talk_contacts_far ON talk_contacts (far_id);
CREATE INDEX talk_contacts_untold ON talk_contacts (user_id) WHERE NOT told;

-- As 00212 made it, but for the people of other servers: they are no
-- reason to keep a chat here, and inherit none.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION hearth_talk_forget_user() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE talk_members m SET role = 'owner'
    FROM (SELECT DISTINCT ON (o.room_id) o.room_id, o.user_id
          FROM talk_members me JOIN talk_members o ON o.room_id = me.room_id AND o.user_id <> OLD.id
          JOIN users ou ON ou.id = o.user_id AND ou.kind <> 'remote'
          WHERE me.user_id = OLD.id AND me.role = 'owner'
            AND NOT EXISTS (SELECT 1 FROM talk_members x WHERE x.room_id = me.room_id AND x.role = 'owner' AND x.user_id <> OLD.id)
          ORDER BY o.room_id, o.joined_at, o.user_id) heir
    WHERE m.room_id = heir.room_id AND m.user_id = heir.user_id;
    DELETE FROM talk_rooms r USING talk_members me
    WHERE me.user_id = OLD.id AND r.id = me.room_id AND r.kind <> 'meeting'
      AND NOT EXISTS (SELECT 1 FROM talk_members o JOIN users ou ON ou.id = o.user_id AND ou.kind <> 'remote'
                      WHERE o.room_id = r.id AND o.user_id <> OLD.id)
      AND NOT EXISTS (SELECT 1 FROM talk_messages tm JOIN legal_holds h ON h.user_id = tm.sender_id WHERE tm.room_id = r.id);
    UPDATE talk_rooms r SET members = greatest(r.members - 1, 0), rotate = (r.rotate OR NOT r.standard)
    FROM talk_members me WHERE me.user_id = OLD.id AND r.id = me.room_id;
    RETURN OLD;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION hearth_talk_forget_user() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE talk_members m SET role = 'owner'
    FROM (SELECT DISTINCT ON (o.room_id) o.room_id, o.user_id
          FROM talk_members me JOIN talk_members o ON o.room_id = me.room_id AND o.user_id <> OLD.id
          WHERE me.user_id = OLD.id AND me.role = 'owner'
            AND NOT EXISTS (SELECT 1 FROM talk_members x WHERE x.room_id = me.room_id AND x.role = 'owner' AND x.user_id <> OLD.id)
          ORDER BY o.room_id, o.joined_at, o.user_id) heir
    WHERE m.room_id = heir.room_id AND m.user_id = heir.user_id;
    DELETE FROM talk_rooms r USING talk_members me
    WHERE me.user_id = OLD.id AND r.id = me.room_id AND r.kind <> 'meeting'
      AND NOT EXISTS (SELECT 1 FROM talk_members o WHERE o.room_id = r.id AND o.user_id <> OLD.id)
      AND NOT EXISTS (SELECT 1 FROM talk_messages tm JOIN legal_holds h ON h.user_id = tm.sender_id WHERE tm.room_id = r.id);
    UPDATE talk_rooms r SET members = greatest(r.members - 1, 0), rotate = (r.rotate OR NOT r.standard)
    FROM talk_members me WHERE me.user_id = OLD.id AND r.id = me.room_id;
    RETURN OLD;
END
$$;
-- +goose StatementEnd
DROP TABLE talk_contacts;
DROP TABLE talk_far_people;
DROP TABLE talk_followers;
DELETE FROM talk_rooms WHERE far;
ALTER TABLE talk_rooms DROP COLUMN host, DROP COLUMN host_room, DROP COLUMN far;
