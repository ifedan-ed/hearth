-- +goose Up
-- Office: the editor prepared in the background (docs/office-speed-capacity.md).
-- When Files lists office documents, the web app lets the engine's own
-- service worker fetch the editor while the page is idle, so a person's
-- first open is as fast as a later one (6 to 15 MB per person per engine
-- version; never on a data-saving, slow or mobile-data connection). On by
-- default; the admins' switch in Administration, Office.
ALTER TABLE office_settings ADD COLUMN prime_editor boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE office_settings DROP COLUMN prime_editor;
