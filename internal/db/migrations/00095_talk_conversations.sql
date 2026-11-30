-- +goose Up
-- Talk: conversations as Nextcloud Talk has them (docs/plans/talk.md,
-- section 4a; decisions.md, "Talk: conversations without people").
--
-- 'self' is a person's Note to self: one per person (direct_key
-- 'self:<id>'), nobody else in it. A group may now have its maker alone,
-- a description and a picture, and may be open to everyone in the
-- organisation (open_org) or to one team's members (open_team), and have
-- a link (link_token) any signed-in member may join by. Those settings are
-- for groups only.
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_kind_check;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_kind_check CHECK (kind IN ('direct', 'group', 'file', 'self'));
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_check;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_direct_key_check CHECK ((kind IN ('direct', 'self')) = (direct_key IS NOT NULL));
ALTER TABLE talk_rooms
    ADD COLUMN description text NOT NULL DEFAULT '' CHECK (length(description) <= 2000),
    ADD COLUMN open_org boolean NOT NULL DEFAULT false,
    ADD COLUMN open_team bigint REFERENCES teams (id) ON DELETE SET NULL,
    ADD COLUMN link_token text UNIQUE CHECK (link_token IS NULL OR length(link_token) = 22),
    ADD COLUMN picture_at timestamptz,
    ADD CONSTRAINT talk_rooms_open_check CHECK (NOT (open_org AND open_team IS NOT NULL)),
    ADD CONSTRAINT talk_rooms_group_only_check CHECK (kind = 'group' OR (NOT open_org AND open_team IS NULL AND link_token IS NULL));
-- Browsing: the rooms open to everyone, newest first, and those of the
-- person's teams.
CREATE INDEX talk_rooms_open_org ON talk_rooms (last_at DESC) WHERE open_org;
CREATE INDEX talk_rooms_open_team ON talk_rooms (open_team) WHERE open_team IS NOT NULL;

-- A conversation's picture, made small by the picture engine.
CREATE TABLE talk_room_pictures (
    room_id bigint PRIMARY KEY REFERENCES talk_rooms (id) ON DELETE CASCADE,
    mime    text NOT NULL,
    data    bytea NOT NULL CHECK (length(data) <= 262144)
);

-- A joinable room's sealed copy: each generation's key sealed with the
-- master key (context talk:room:<room>:gen:<n>), released to someone who
-- joins by themselves. Made only by a member who keeps their own sealed
-- copy; deleted when the room stops being joinable.
CREATE TABLE talk_room_copies (
    room_id    bigint NOT NULL,
    gen        integer NOT NULL,
    sealed     bytea NOT NULL,
    created_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, gen),
    FOREIGN KEY (room_id, gen) REFERENCES talk_generations (room_id, gen) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE talk_room_copies;
DROP TABLE talk_room_pictures;
DELETE FROM talk_rooms WHERE kind = 'self';
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_group_only_check;
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_open_check;
ALTER TABLE talk_rooms DROP COLUMN picture_at, DROP COLUMN link_token, DROP COLUMN open_team, DROP COLUMN open_org, DROP COLUMN description;
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_direct_key_check;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_check CHECK ((kind = 'direct') = (direct_key IS NOT NULL));
ALTER TABLE talk_rooms DROP CONSTRAINT talk_rooms_kind_check;
ALTER TABLE talk_rooms ADD CONSTRAINT talk_rooms_kind_check CHECK (kind IN ('direct', 'group', 'file'));
