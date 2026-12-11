-- +goose Up
-- Sticker packs an admin adds for everyone (docs/talk-stickers.md, "Packs
-- for everyone"; internal/talk stickersets.go). One flag on the pack: a
-- pack for everyone is in every person's picker, now and for people added
-- later, without a row per person. A person who does not want it hides it
-- from their own picker (talk_sticker_hidden) and can show it again.
-- Expand only: a column with a default and a new table, neither named by
-- the previous release.
ALTER TABLE talk_sticker_sets ADD COLUMN for_everyone boolean NOT NULL DEFAULT false;

CREATE TABLE talk_sticker_hidden (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    set_id  bigint NOT NULL REFERENCES talk_sticker_sets (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, set_id)
);
CREATE INDEX talk_sticker_hidden_set ON talk_sticker_hidden (set_id);

-- +goose Down
DROP TABLE talk_sticker_hidden;
ALTER TABLE talk_sticker_sets DROP COLUMN for_everyone;
