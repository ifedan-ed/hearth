-- +goose Up
-- A person's own Copilot settings within what the admins allow
-- (Maintainer, 2026-11-27: the image model, speech and so on, beside the
-- admins' settings).
--
-- The admins' lists of what people may choose besides the defaults: chat
-- models (the default chat model is always allowed) and image models
-- (the default image model, when one is set, always is). Choices people
-- made before the lists existed stay allowed, so nobody loses theirs.
ALTER TABLE ai_settings
    ADD COLUMN people_models       text[] NOT NULL DEFAULT '{}',
    ADD COLUMN people_image_models text[] NOT NULL DEFAULT '{}';
UPDATE ai_settings SET people_models = coalesce((SELECT array_agg(DISTINCT model ORDER BY model) FROM user_copilot
    WHERE model <> 'instance' AND model <> ai_settings.model), '{}')
WHERE id;

-- A person's choices. make_pictures: the image model makes pictures in
-- their chats (Maintainer, 2026-11-28: off by default, as the Copilot's SVG
-- figures are more accurate; a chat's composer turns it on for that
-- chat). image_model: the one it makes them with, 'instance' (the
-- admins' default) or an allowed image model. web_search: the web tools offered
-- (when the admins set a search tool). voice_model and voice: how
-- answers are read aloud, 'reader' for the person's Reader voice, else a
-- speech model and one of its voices. use_*: whether the Copilot may
-- reach the person's mail, files, calendar (with contacts and tasks) and
-- notes.
ALTER TABLE user_copilot
    ADD COLUMN make_pictures boolean NOT NULL DEFAULT false,
    ADD COLUMN image_model  text    NOT NULL DEFAULT 'instance',
    ADD COLUMN web_search   boolean NOT NULL DEFAULT true,
    ADD COLUMN voice_model  text    NOT NULL DEFAULT 'reader',
    ADD COLUMN voice        text    NOT NULL DEFAULT '',
    ADD COLUMN use_mail     boolean NOT NULL DEFAULT true,
    ADD COLUMN use_files    boolean NOT NULL DEFAULT true,
    ADD COLUMN use_calendar boolean NOT NULL DEFAULT true,
    ADD COLUMN use_notes    boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE user_copilot DROP COLUMN make_pictures, DROP COLUMN image_model, DROP COLUMN web_search, DROP COLUMN voice_model, DROP COLUMN voice,
    DROP COLUMN use_mail, DROP COLUMN use_files, DROP COLUMN use_calendar, DROP COLUMN use_notes;
ALTER TABLE ai_settings DROP COLUMN people_models, DROP COLUMN people_image_models;
