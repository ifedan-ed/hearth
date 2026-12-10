-- +goose Up
-- What an app password opens (docs/mail-integration.md, section 6;
-- internal/auth scope.go). Every app password so far was made for files,
-- calendars and contacts over DAV, the sync apps and the API: 'dav'. A
-- 'mail' one is for a mail program: Hearth Mail checks it with Hearth,
-- and it also opens the person's calendars and contacts (the phone's one
-- password), never their files.
--
-- Adding a column with a constant default rewrites nothing, but it takes
-- the table's lock, and every app-password check (WebDAV, the sync apps)
-- queues behind a waiting ALTER: behind a long transaction of a running
-- Hearth it waits five seconds at most, then fails whole, the deploy
-- stops and is tried again.
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_passwords ADD COLUMN scope text NOT NULL DEFAULT 'dav' CHECK (scope IN ('dav', 'mail'));

-- +goose Down
-- Code from before this migration does not know scopes: every app
-- password it sees opens files, WebDAV and the API. A Mail password
-- left behind would then open the person's files, so they go first. A
-- rollback of the binary alone, without this, holds them instead
-- (deploy/rollback/mail-app-passwords-hold.sql, which keeps them for the
-- way forward; README, "Deploying"; docs/manual/admin/upgrades.md).
SET LOCAL lock_timeout = '5s';
DELETE FROM app_passwords WHERE scope = 'mail';
ALTER TABLE app_passwords DROP COLUMN scope;
