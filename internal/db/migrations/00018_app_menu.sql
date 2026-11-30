-- +goose Up
-- How the header shows the apps: 'icons' (every app as an icon in the
-- header, Hearth's way) or 'menu' (Nextcloud's nine-dot app menu with the
-- open app's name beside it). The admins' choice is the default; a person
-- keeps 'instance' (follow the admins) or picks one of the two.
ALTER TABLE theming ADD COLUMN app_menu text NOT NULL DEFAULT 'icons' CHECK (app_menu IN ('icons', 'menu'));
ALTER TABLE user_theming ADD COLUMN app_menu text NOT NULL DEFAULT 'instance' CHECK (app_menu IN ('instance', 'icons', 'menu'));

-- +goose Down
ALTER TABLE user_theming DROP COLUMN app_menu;
ALTER TABLE theming DROP COLUMN app_menu;
