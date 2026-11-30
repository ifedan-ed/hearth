-- +goose Up
-- The pictures on a presentation's slides (docs/plans/copilot-decks.md,
-- step P4): pictures from the person's files (read as them when they
-- asked, scaled to at most 1 920 pixels a side), pictures the image model
-- made, figures drawn in the presentation's theme (their SVG with a PNG
-- copy, as a .pptx carries them) and the organisation's logo. They are
-- the presentation's, as it is the chat's: nothing reaches Files before
-- Save, and they go with the presentation. A slide names a picture by
-- its key.
CREATE TABLE copilot_presentation_art (
    id              bigserial PRIMARY KEY,
    presentation_id bigint NOT NULL REFERENCES copilot_presentations (id) ON DELETE CASCADE,
    key             text NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('file', 'generated', 'figure', 'logo')),
    mime            text NOT NULL,
    width           integer NOT NULL,
    height          integer NOT NULL,
    -- data is the picture the .pptx carries; preview a copy at most 960
    -- pixels a side, what the slide's picture in the chat embeds; svg a
    -- figure's own drawing.
    data            bytea NOT NULL,
    preview         bytea NOT NULL,
    svg             bytea,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (presentation_id, key)
);

-- +goose Down
DROP TABLE copilot_presentation_art;
