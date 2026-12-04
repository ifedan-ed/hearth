-- +goose Up
-- Comments under Spaces' pages, news posts and wiki pages, with optional
-- moderation by a model (docs/spaces.md, "Comments").
--
-- The comments table of phase 8a (00072) holds them (kind 'page'). held:
-- the moderation put the comment aside for review; only its author and
-- the page's managers see it until one approves it (held false) or
-- rejects it (the row is deleted). scores: the categories' scores, 0 to
-- 1, kept on a held comment for the reviewer and cleared on approval;
-- nothing else of a check is stored.
ALTER TABLE comments
    ADD COLUMN held   boolean NOT NULL DEFAULT false,
    ADD COLUMN scores jsonb;
CREATE INDEX comments_held ON comments (kind, target_id) WHERE held;

-- A page's comments go with the page, whichever way it goes (purged from
-- the trash, its space deleted, its team deleted): the table names its
-- target by kind and id, so no foreign key can.
-- +goose StatementBegin
CREATE FUNCTION space_page_comments_gone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM comments WHERE kind = 'page' AND target_id = OLD.id;
    RETURN OLD;
END $$;
-- +goose StatementEnd
CREATE TRIGGER space_pages_comments AFTER DELETE ON space_pages
    FOR EACH ROW EXECUTE FUNCTION space_page_comments_gone();

-- One person's reactions on a comment, one row per kind of reaction.
CREATE TABLE comment_reactions (
    comment_id bigint NOT NULL REFERENCES comments (id) ON DELETE CASCADE,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    reaction   text   NOT NULL CHECK (reaction IN ('like', 'love', 'celebrate', 'laugh', 'wow', 'sad')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (comment_id, user_id, reaction)
);
CREATE INDEX comment_reactions_user ON comment_reactions (user_id);

-- A space's comments: off, members (Can edit and up) or readers (anyone
-- who can view a page); moderation: the admins' setting (default), or
-- on or off for this space.
ALTER TABLE spaces
    ADD COLUMN comments   text NOT NULL DEFAULT 'readers' CHECK (comments IN ('off', 'members', 'readers')),
    ADD COLUMN moderation text NOT NULL DEFAULT 'default' CHECK (moderation IN ('default', 'on', 'off'));

-- The admins' moderation settings, one row. model '' is the instance's
-- default chat model (ai_settings.model). thresholds: per category,
-- {"allow": a, "block": b}; a category left out takes the built-in
-- figures (internal/moderation). if_down: what a new comment does while
-- the model cannot be asked.
CREATE TABLE comment_moderation (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled    boolean NOT NULL DEFAULT false,
    model      text    NOT NULL DEFAULT '' CHECK (length(model) <= 200),
    thresholds jsonb   NOT NULL DEFAULT '{}',
    if_down    text    NOT NULL DEFAULT 'hold' CHECK (if_down IN ('post', 'hold')),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO comment_moderation DEFAULT VALUES;

-- What a person is told by mail besides the bell and their phones: a
-- mention (on until they switch it off).
CREATE TABLE notification_prefs (
    user_id       bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    mail_mentions boolean NOT NULL DEFAULT true
);

-- +goose Down
DROP TABLE notification_prefs, comment_moderation, comment_reactions;
ALTER TABLE spaces DROP COLUMN comments, DROP COLUMN moderation;
DROP TRIGGER space_pages_comments ON space_pages;
DROP FUNCTION space_page_comments_gone();
DROP INDEX comments_held;
ALTER TABLE comments DROP COLUMN held, DROP COLUMN scores;
