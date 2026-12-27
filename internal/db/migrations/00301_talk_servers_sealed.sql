-- +goose Up
-- Encrypted chats between servers (internal/talk farkeys.go;
-- docs/talk-servers.md, "Encrypted chats").
--
-- Expand only: new columns with defaults, a new table, and one check that
-- lets in more than before.

-- The numbers a chat's host has for its people, which is how messages and
-- keys name them, on a server that has a copy of the chat (on the host they
-- are its own ids). As first seen: kept when somebody leaves, and never
-- another person's. user_id carries no foreign key: a number stays taken
-- when the account is gone.
CREATE TABLE talk_numbers (
    room_id bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    number  bigint NOT NULL CHECK (number > 0),
    user_id bigint NOT NULL,
    PRIMARY KEY (room_id, number),
    UNIQUE (room_id, user_id)
);

-- How far a server has the keys of a chat numbered here: the last
-- generation, and the last of its people's wraps (talk_room_keys.n).
ALTER TABLE talk_followers ADD COLUMN sent_gen integer NOT NULL DEFAULT 0,
    ADD COLUMN sent_keys bigint NOT NULL DEFAULT 0;

-- The chat asked for (room) is an Encrypted one.
ALTER TABLE talk_contacts ADD COLUMN sealed boolean NOT NULL DEFAULT false;

-- People of other servers have a public identity here and no sealed one.
ALTER TABLE talk_identities DROP CONSTRAINT talk_identities_sealed_identity_check;
-- previous-release-safe: allows more than before
ALTER TABLE talk_identities ADD CONSTRAINT talk_identities_sealed_identity_check CHECK (length(sealed_identity) IN (0, 106));

-- The app on this phone can read Encrypted chats between servers.
ALTER TABLE push_devices ADD COLUMN talk_servers boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE push_devices DROP COLUMN talk_servers;
DELETE FROM talk_rooms WHERE far AND NOT standard;
DELETE FROM talk_accounts a USING users u WHERE u.id = a.user_id AND u.kind = 'remote';
DELETE FROM talk_identities WHERE length(sealed_identity) = 0;
ALTER TABLE talk_identities DROP CONSTRAINT talk_identities_sealed_identity_check;
ALTER TABLE talk_identities ADD CONSTRAINT talk_identities_sealed_identity_check CHECK (length(sealed_identity) = 106);
ALTER TABLE talk_contacts DROP COLUMN sealed;
ALTER TABLE talk_followers DROP COLUMN sent_gen, DROP COLUMN sent_keys;
DROP TABLE talk_numbers;
