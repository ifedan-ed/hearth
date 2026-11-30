-- +goose Up
-- Talk (phase 9; docs/plans/talk.md, docs/talk-format.md): Hearth's own
-- encrypted chat. The server keeps sealed messages, wrapped keys and
-- public keys, and orders messages; it holds no key that opens a message
-- (but the sealed copy of a person's unlock key, on by default; decisions:
-- "Talk: the server, the keys and the threat model").

-- One counter for "what changed after n" on key material, so a device asks
-- for the room keys and identities it has not seen with one number.
CREATE SEQUENCE talk_change_seq;

-- Every generation (pgen) of each person's Talk identity: the public
-- bundle (HRTP) and the private bundle sealed under their unlock key
-- (HRTI). Old generations stay: rooms wrapped for them keep opening.
CREATE TABLE talk_identities (
    user_id         bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    pgen            integer NOT NULL CHECK (pgen >= 1),
    public_bundle   bytea NOT NULL CHECK (length(public_bundle) = 1253),
    -- the hex SHA-256 of public_bundle
    fingerprint     text NOT NULL CHECK (length(fingerprint) = 64),
    sealed_identity bytea NOT NULL CHECK (length(sealed_identity) = 106),
    n               bigint NOT NULL DEFAULT nextval('talk_change_seq'),
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, pgen)
);

-- A person's Talk account: their current key generation, the sealed copy
-- of their unlock key (Hearth's master key, internal/secretbox; NULL once
-- turned off) and their presence switches.
CREATE TABLE talk_accounts (
    user_id                 bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    pgen                    integer NOT NULL,
    unlock_sealed           bytea,
    unlock_needs_two_factor boolean NOT NULL DEFAULT false,
    show_online             boolean NOT NULL DEFAULT true,
    show_last_seen          boolean NOT NULL DEFAULT true,
    show_typing             boolean NOT NULL DEFAULT true,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (user_id, pgen) REFERENCES talk_identities (user_id, pgen)
);

-- One way in to a person's unlock key per passkey that gives the PRF
-- extension (HRTU kind 1): opened on the device by that passkey's touch,
-- so a sign-in with it never needs the sealed copy. Goes with its passkey.
CREATE TABLE talk_unlock_wraps (
    passkey_id bigint PRIMARY KEY REFERENCES passkeys (id) ON DELETE CASCADE,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    wrap       bytea NOT NULL CHECK (length(wrap) = 98),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_unlock_wraps_user ON talk_unlock_wraps (user_id);

-- Rooms. gen is the current room key generation (0 before the first);
-- rotate says the next sender must make a new one (a new room, a member
-- removed). last_seq is the last sequence number given, the one order of
-- the room's messages. direct_key ("<lower id>:<higher id>") keeps one
-- direct room per pair of people.
CREATE TABLE talk_rooms (
    id         bigserial PRIMARY KEY,
    kind       text NOT NULL CHECK (kind IN ('direct', 'group')),
    name       text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
    direct_key text UNIQUE,
    created_by bigint REFERENCES users (id) ON DELETE SET NULL,
    gen        integer NOT NULL DEFAULT 0,
    rotate     boolean NOT NULL DEFAULT true,
    last_seq   bigint NOT NULL DEFAULT 0,
    last_at    timestamptz NOT NULL DEFAULT now(),
    members    integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'direct') = (direct_key IS NOT NULL))
);
CREATE INDEX talk_rooms_created_by ON talk_rooms (created_by);

-- Members. read_seq: how far they have read (shared by all their
-- devices). role: the creator of a group is its owner.
CREATE TABLE talk_members (
    room_id   bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    user_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role      text NOT NULL DEFAULT 'member' CHECK (role IN ('owner', 'member')),
    read_seq  bigint NOT NULL DEFAULT 0,
    joined_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, user_id)
);
CREATE INDEX talk_members_user ON talk_members (user_id, room_id);

-- Room key generations: the commitment every wrap must open to and the
-- creator's signature over it (docs/talk-format.md).
CREATE TABLE talk_generations (
    room_id      bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    gen          integer NOT NULL CHECK (gen >= 1),
    creator_id   bigint NOT NULL,
    creator_pgen integer NOT NULL,
    commitment   bytea NOT NULL CHECK (length(commitment) = 32),
    signature    bytea NOT NULL CHECK (length(signature) = 64),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, gen)
);

-- Each member's wrap of each generation (HRTW, for their identity then
-- current). n: when it was added, for "room keys after n".
CREATE TABLE talk_room_keys (
    room_id bigint NOT NULL,
    gen     integer NOT NULL,
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    wrap    bytea NOT NULL CHECK (length(wrap) = 1205),
    n       bigint NOT NULL DEFAULT nextval('talk_change_seq'),
    PRIMARY KEY (room_id, gen, user_id),
    FOREIGN KEY (room_id, gen) REFERENCES talk_generations (room_id, gen) ON DELETE CASCADE
);
CREATE INDEX talk_room_keys_user ON talk_room_keys (user_id, n);

-- Members who have a Talk identity but lack a room's keys (they made
-- their identity after being added): the first member device online
-- wraps the generations for them.
CREATE TABLE talk_key_requests (
    room_id    bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, user_id)
);
CREATE INDEX talk_key_requests_user ON talk_key_requests (user_id);

-- Messages: the sealed bytes (HRTM) as the sender's device made them, and
-- in columns what the server reads of their header. seq is the room's
-- order; (sender, client_id) makes a resend land once. sender_id carries
-- no foreign key: a deleted account's messages stay in others' history.
CREATE TABLE talk_messages (
    room_id    bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    seq        bigint NOT NULL,
    sender_id  bigint NOT NULL,
    client_id  bytea NOT NULL CHECK (length(client_id) = 16),
    kind       smallint NOT NULL,
    ref        bigint NOT NULL DEFAULT 0,
    gen        integer NOT NULL,
    body       bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (room_id, seq),
    UNIQUE (room_id, sender_id, client_id)
);

-- +goose Down
DROP TABLE talk_messages;
DROP TABLE talk_key_requests;
DROP TABLE talk_room_keys;
DROP TABLE talk_generations;
DROP TABLE talk_members;
DROP TABLE talk_rooms;
DROP TABLE talk_unlock_wraps;
DROP TABLE talk_accounts;
DROP TABLE talk_identities;
DROP SEQUENCE talk_change_seq;
