-- +goose Up
-- Sticker packs brought in from Telegram (docs/decisions.md, "Talk:
-- sticker packs from Telegram"; internal/talk stickersets.go). A pack is
-- fetched once for the whole server and kept here, each sticker already
-- converted to a WebP every browser and phone shows as a plain picture;
-- a person adds a pack to their own picker (talk_sticker_installs).
-- Expand only: three new tables the previous release never names.
CREATE TABLE talk_sticker_sets (
    id         bigserial PRIMARY KEY,
    -- Telegram's own name of the set (the end of t.me/addstickers/<name>),
    -- lower case: Telegram's names do not tell case apart.
    name       text NOT NULL UNIQUE CHECK (name ~ '^[a-z0-9_]{1,64}$'),
    title      text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    -- fetching: the import job is at work (or waits); ready; failed: the
    -- reason is in error, and adding the pack again tries again.
    state      text NOT NULL DEFAULT 'fetching' CHECK (state IN ('fetching', 'ready', 'failed')),
    error      text NOT NULL DEFAULT '' CHECK (length(error) <= 300),
    -- How many stickers Telegram says the set has (0 until it answered).
    total      integer NOT NULL DEFAULT 0 CHECK (total >= 0),
    added_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_sticker_sets_added_by ON talk_sticker_sets (added_by) WHERE added_by IS NOT NULL;

-- One sticker of a set: its picture as converted (a still or animated
-- WebP), and a small still of it for the picker.
CREATE TABLE talk_set_stickers (
    id       bigserial PRIMARY KEY,
    set_id   bigint NOT NULL REFERENCES talk_sticker_sets (id) ON DELETE CASCADE,
    -- Its place in the set, as Telegram orders it.
    pos      integer NOT NULL CHECK (pos >= 0),
    -- The emoji Telegram files it under: what the picker searches.
    emoji    text NOT NULL DEFAULT '' CHECK (length(emoji) <= 64),
    width    integer NOT NULL CHECK (width BETWEEN 1 AND 512),
    height   integer NOT NULL CHECK (height BETWEEN 1 AND 512),
    animated boolean NOT NULL DEFAULT false,
    data     bytea NOT NULL CHECK (length(data) BETWEEN 1 AND 524288),
    thumb    bytea NOT NULL CHECK (length(thumb) BETWEEN 1 AND 65536),
    UNIQUE (set_id, pos)
);

-- A person's packs, in their order.
CREATE TABLE talk_sticker_installs (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    set_id  bigint NOT NULL REFERENCES talk_sticker_sets (id) ON DELETE CASCADE,
    pos     integer NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, set_id)
);
CREATE INDEX talk_sticker_installs_set ON talk_sticker_installs (set_id);

-- +goose Down
DROP TABLE talk_sticker_installs;
DROP TABLE talk_set_stickers;
DROP TABLE talk_sticker_sets;
