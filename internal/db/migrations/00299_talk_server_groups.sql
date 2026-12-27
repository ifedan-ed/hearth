-- +goose Up
-- Groups and files between servers (internal/talk servers.go, groups.go;
-- docs/talk-servers.md).
--
-- Expand only: new columns with defaults, a new table and trigger; the
-- function of 00298 also counts a member who is gone.

-- rev counts the changes of a group's name, picture and members, on the
-- server that numbers it; on the others it is the last one they have.
-- sent_rev is the one a server has said it has.
ALTER TABLE talk_rooms ADD COLUMN rev bigint NOT NULL DEFAULT 0;
ALTER TABLE talk_followers ADD COLUMN sent_rev bigint NOT NULL DEFAULT 0;

-- An attachment kept on the server that numbers the chat: its number there.
-- Its bytes are fetched when it is first opened; until then data is empty.
ALTER TABLE talk_attachments ADD COLUMN host_id bigint NOT NULL DEFAULT 0;
-- previous-release-safe: the index holds only rows with a host_id, which the previous release never writes
CREATE UNIQUE INDEX talk_attachments_host ON talk_attachments (room_id, host_id) WHERE host_id <> 0;

-- Chats deleted here that another server has not heard are gone.
CREATE TABLE talk_gone (
    server  text NOT NULL,
    room    bigint NOT NULL,
    tries   integer NOT NULL DEFAULT 0,
    next_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (server, room)
);
CREATE INDEX talk_gone_next ON talk_gone (next_at);

-- +goose StatementBegin
CREATE FUNCTION hearth_talk_gone() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO talk_gone (server, room) SELECT f.server, f.room_id FROM talk_followers f WHERE f.room_id = OLD.id ON CONFLICT DO NOTHING;
    RETURN OLD;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER talk_rooms_gone BEFORE DELETE ON talk_rooms FOR EACH ROW WHEN (OLD.far AND OLD.host = '') EXECUTE FUNCTION hearth_talk_gone();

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
    UPDATE talk_rooms r SET members = greatest(r.members - 1, 0), rotate = (r.rotate OR NOT r.standard),
        rev = r.rev + (r.host = '')::int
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
DROP TRIGGER talk_rooms_gone ON talk_rooms;
DROP FUNCTION hearth_talk_gone();
DROP TABLE talk_gone;
DELETE FROM talk_attachments WHERE host_id <> 0;
DROP INDEX talk_attachments_host;
ALTER TABLE talk_attachments DROP COLUMN host_id;
ALTER TABLE talk_followers DROP COLUMN sent_rev;
ALTER TABLE talk_rooms DROP COLUMN rev;
