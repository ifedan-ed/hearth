-- +goose Up
-- Talk: GIFs and stickers, sticker packs, attachments and xkcd
-- (decisions.md, "Talk: GIFs, stickers and xkcd").

-- Talk's instance settings, one row: GIPHY's GIFs and stickers in the
-- picker (needs GIPHY_API_KEY).
CREATE TABLE talk_settings (
    one        boolean PRIMARY KEY DEFAULT true CHECK (one),
    gifs       boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO talk_settings DEFAULT VALUES;

-- Sticker packs an admin uploads, offered to everyone in the picker. A
-- sticker sent goes into the chat as a sealed attachment like any
-- picture; these are the server's own copies to pick from.
CREATE TABLE talk_sticker_packs (
    id         bigserial PRIMARY KEY,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    created_by bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_sticker_packs_created_by ON talk_sticker_packs (created_by);

CREATE TABLE talk_stickers (
    id         bigserial PRIMARY KEY,
    pack_id    bigint NOT NULL REFERENCES talk_sticker_packs (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    mime       text NOT NULL CHECK (mime IN ('image/png', 'image/webp', 'image/gif', 'image/jpeg')),
    width      integer NOT NULL CHECK (width > 0),
    height     integer NOT NULL CHECK (height > 0),
    data       bytea NOT NULL CHECK (length(data) <= 1048576),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_stickers_pack ON talk_stickers (pack_id, id);

-- Sealed attachments: the bytes a member's device sealed (Hearth's sealed
-- stream, docs/encryption.md) under a key that travels only inside the
-- sealed message. The server keeps them for the room and never opens
-- them. Small pictures (stickers, comics) for now: 8 MiB at most.
CREATE TABLE talk_attachments (
    id          bigserial PRIMARY KEY,
    room_id     bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    uploader_id bigint REFERENCES users (id) ON DELETE SET NULL,
    data        bytea NOT NULL CHECK (length(data) <= 8388608),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_attachments_room ON talk_attachments (room_id);
CREATE INDEX talk_attachments_uploader ON talk_attachments (uploader_id);

-- xkcd's comics as xkcd.com publishes them (info.0.json per comic),
-- refreshed daily: what /xkcd searches by number or words.
CREATE TABLE xkcd_comics (
    num        integer PRIMARY KEY,
    title      text NOT NULL,
    alt        text NOT NULL DEFAULT '',
    transcript text NOT NULL DEFAULT '',
    img        text NOT NULL,
    published  date,
    words      tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('english', title), 'A') || setweight(to_tsvector('english', alt), 'B') ||
        setweight(to_tsvector('english', transcript), 'C')) STORED
);
CREATE INDEX xkcd_comics_words ON xkcd_comics USING gin (words);

-- +goose Down
DROP TABLE xkcd_comics;
DROP TABLE talk_attachments;
DROP TABLE talk_stickers;
DROP TABLE talk_sticker_packs;
DROP TABLE talk_settings;
