-- +goose Up
-- The apps' order and which of them are hidden (Appearance, "Apps"; the
-- admins' default in Theming), as Nextcloud's app order. The header's row
-- and the app menu follow it. The instance's order is one explicit list,
-- written here as Hearth's default; an app the list does not name (one
-- added later) takes its place beside its neighbour in the web app's
-- registry, so a list never has to be rewritten when an app arrives. A
-- person follows the instance (app_custom false) until they change the
-- list themselves.
ALTER TABLE theming
    ADD COLUMN app_order  text[] NOT NULL DEFAULT ARRAY['home', 'mail', 'calendar', 'contacts', 'tasks', 'files', 'notes', 'teams', 'sites', 'pdf', 'passwords'],
    ADD COLUMN app_hidden text[] NOT NULL DEFAULT '{}';
ALTER TABLE user_theming
    ADD COLUMN app_custom boolean NOT NULL DEFAULT false,
    ADD COLUMN app_order  text[] NOT NULL DEFAULT '{}',
    ADD COLUMN app_hidden text[] NOT NULL DEFAULT '{}';

-- Signing moved inside PDF: its notifications' links follow, so a link
-- already in someone's list opens the same request without a redirect.
UPDATE notifications SET link = '/pdf' || link WHERE link LIKE '/signing/%';

-- +goose Down
UPDATE notifications SET link = substr(link, 5) WHERE link LIKE '/pdf/signing/%';
ALTER TABLE user_theming DROP COLUMN app_hidden, DROP COLUMN app_order, DROP COLUMN app_custom;
ALTER TABLE theming DROP COLUMN app_hidden, DROP COLUMN app_order;
