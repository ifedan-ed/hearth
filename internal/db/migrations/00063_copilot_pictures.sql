-- +goose Up
-- The Copilot and pictures (docs/copilot-v2.md, "S5b and S4e as built").
--
-- The image model: a LiteLLM model whose /model/info mode is
-- image_generation, chosen in Administration, Copilot. Empty, as it
-- starts, means generate_image and edit_image are not offered; there is
-- no default model and no second one.
ALTER TABLE ai_settings ADD COLUMN image_model text NOT NULL DEFAULT '';

-- Pictures a tool result showed the model (view_picture): the files' ids,
-- read again as the person through Files' previews whenever the branch
-- is sent, so the stored chat holds references, never picture data, and
-- the person's chat reads back as it was written.
ALTER TABLE copilot_messages ADD COLUMN pictures bigint[] NOT NULL DEFAULT '{}';

-- Pictures the Copilot made in a chat: figures (draw_figure, an SVG for
-- light pages and one for dark) and pictures from the image model
-- (generate_image, edit_image). They live with the chat, not in Files:
-- nothing reaches Files before the person confirms a save. The chat shows
-- them by key (a random, unguessable name), to its owner, or to anyone
-- signed in while the chat is shared by link.
CREATE TABLE copilot_pictures (
    id         bigserial PRIMARY KEY,
    chat_id    bigint NOT NULL REFERENCES copilot_chats (id) ON DELETE CASCADE,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key        text NOT NULL UNIQUE,
    kind       text NOT NULL CHECK (kind IN ('figure', 'generated')),
    mime       text NOT NULL,
    width      integer NOT NULL DEFAULT 0,
    height     integer NOT NULL DEFAULT 0,
    -- The picture; a figure's light version.
    data       bytea NOT NULL,
    -- A figure's dark version (NULL for a generated picture).
    data_dark  bytea,
    title      text NOT NULL DEFAULT '',
    -- A picture edited from a file (edit_image): the file and the version
    -- it was made from, so saving it as a new version is refused when the
    -- file changed meanwhile (If-Match). No foreign key: the file may go.
    file_id    bigint,
    file_etag  text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copilot_pictures_chat ON copilot_pictures (chat_id);
CREATE INDEX copilot_pictures_user ON copilot_pictures (user_id);

-- +goose Down
DROP TABLE copilot_pictures;
ALTER TABLE copilot_messages DROP COLUMN pictures;
ALTER TABLE ai_settings DROP COLUMN image_model;
