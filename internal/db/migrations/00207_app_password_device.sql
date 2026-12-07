-- +goose Up
-- An app password made for a device's own accounts (a phone profile's
-- contacts, calendars and mail; Android's system account): made and
-- removed with the device's setup, never listed under App passwords to
-- revoke one by one (decisions.md, 2026-12-07: revoking one there broke
-- a phone). Settings lists each as the device's profile, with one Remove.
-- Expand only: the previous release neither reads nor writes it, and a
-- password it makes meanwhile is listed as before.
ALTER TABLE app_passwords ADD COLUMN device boolean NOT NULL DEFAULT false;
-- The ones made so far, by the name every such password has been given
-- (auth DavAccountName).
UPDATE app_passwords SET device = true
WHERE name LIKE 'Contacts and calendars (%' AND token_hash IS NOT NULL AND NOT own_use;

-- +goose Down
ALTER TABLE app_passwords DROP COLUMN device;
