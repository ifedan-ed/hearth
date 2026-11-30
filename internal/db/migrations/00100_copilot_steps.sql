-- +goose Up
-- How a person's chats show the activity above an answer (Maintainer,
-- 2026-11-29: the thoughts and tool steps filled the screen): collapsed
-- to one line that opens into the list (the default), expanded, or
-- hidden, the answer alone with the steps behind its menu.
ALTER TABLE user_copilot
    ADD COLUMN steps text NOT NULL DEFAULT 'collapsed' CHECK (steps IN ('collapsed', 'expanded', 'hidden'));

-- +goose Down
ALTER TABLE user_copilot DROP COLUMN steps;
