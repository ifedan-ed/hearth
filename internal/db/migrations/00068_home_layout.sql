-- +goose Up
-- Home (the page at /) is drawn in one of three layouts: 'files' (Upload,
-- the files one works on with who did what, the day beside them),
-- 'overview' (the account's figures and tables) or 'today' (the day:
-- what is next, what is due, mail, notes). The admins' choice is the
-- default (Theming); a person keeps 'instance' (follow the admins) or
-- picks one of the three (Appearance).
ALTER TABLE theming ADD COLUMN home_layout text NOT NULL DEFAULT 'files'
    CHECK (home_layout IN ('files', 'overview', 'today'));
ALTER TABLE user_theming ADD COLUMN home_layout text NOT NULL DEFAULT 'instance'
    CHECK (home_layout IN ('instance', 'files', 'overview', 'today'));

-- Customize kept only the widgets a person showed, in order, so anything
-- added later counted as hidden. It now keeps the order (the widgets
-- column, which names sections now) and, apart, what was hidden; a
-- section named in neither shows in its module's place. Rows made before
-- keep their meaning: of the seven cards the old dashboard had, the ones
-- a person left out are the ones they hid.
ALTER TABLE dashboard_layouts ADD COLUMN hidden text[] NOT NULL DEFAULT '{}';
UPDATE dashboard_layouts SET hidden = ARRAY(
    SELECT id FROM unnest(ARRAY['important-mail', 'upcoming-events', 'tasks', 'recent-files', 'deck', 'notes', 'teams']) AS id
    WHERE id <> ALL (widgets));

-- A person's own background picture or colour is gone (Maintainer,
-- 2026-11-25: "follow Google"): the signed-in pages stand on neutral
-- surfaces, and only the signed-out pages show the admins' background.
-- Nobody had set one when this was written.
ALTER TABLE user_theming DROP COLUMN background, DROP COLUMN background_mime,
    DROP COLUMN background_data, DROP COLUMN background_etag;

-- +goose Down
ALTER TABLE user_theming ADD COLUMN background text NOT NULL DEFAULT 'instance',
    ADD COLUMN background_mime text NOT NULL DEFAULT '', ADD COLUMN background_data bytea,
    ADD COLUMN background_etag text NOT NULL DEFAULT '';
ALTER TABLE dashboard_layouts DROP COLUMN hidden;
ALTER TABLE user_theming DROP COLUMN home_layout;
ALTER TABLE theming DROP COLUMN home_layout;
