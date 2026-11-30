-- +goose Up
-- The "App menu" choice is retired (2026-11-25): the header has one
-- arrangement, the launcher behind the nine dots, and no row of icons to
-- choose against. The admins' default and each person's choice are
-- dropped; nothing else read them. The apps' order and the hidden apps
-- (app_order, app_hidden, app_custom) stay as they are.
ALTER TABLE user_theming DROP COLUMN app_menu;
ALTER TABLE theming DROP COLUMN app_menu;

-- +goose Down
-- The columns come back with the defaults they had (migration 00018);
-- the choices people had made are not kept.
ALTER TABLE theming ADD COLUMN app_menu text NOT NULL DEFAULT 'icons' CHECK (app_menu IN ('icons', 'menu'));
ALTER TABLE user_theming ADD COLUMN app_menu text NOT NULL DEFAULT 'instance' CHECK (app_menu IN ('instance', 'icons', 'menu'));
