-- +goose Up
-- People of other servers, for Talk between servers (docs/decisions.md,
-- "Talk between Hearth servers"). Such a person has a row here so that
-- Talk's members and senders name them as anyone else, and nothing more:
-- kind 'remote', always disabled, no address, never an admin. Being
-- disabled is what keeps them out of the rest of Hearth: every search,
-- count and mail that leaves out disabled accounts leaves them out too.
--
-- Their username is their address with an @ before it
-- (@ana@cloud.example.org), which no account's can be: it is never taken
-- for a name or an address somebody signs in with.
--
-- Expand only: both checks are widened by the new kind.
ALTER TABLE users DROP CONSTRAINT users_kind_check;
-- previous-release-safe: a widened CHECK (one more kind); every existing row still passes
ALTER TABLE users ADD CONSTRAINT users_kind_check CHECK (kind IN ('user', 'guest', 'remote'));
ALTER TABLE users DROP CONSTRAINT users_username_check;
-- previous-release-safe: a widened CHECK (the new kind's names); every existing row still passes
ALTER TABLE users ADD CONSTRAINT users_username_check CHECK (CASE WHEN kind = 'remote'
    THEN username ~ '^@[^@\s][^\s]*@[^@\s]+$' AND length(username) <= 401
    ELSE username ~ '^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$' END);
-- previous-release-safe: speaks only of the new kind; every existing row passes
ALTER TABLE users ADD CONSTRAINT users_remote_check
    CHECK (kind <> 'remote' OR (disabled_at IS NOT NULL AND email IS NULL AND NOT is_admin));

-- +goose Down
DELETE FROM users WHERE kind = 'remote';
ALTER TABLE users DROP CONSTRAINT users_remote_check;
ALTER TABLE users DROP CONSTRAINT users_username_check;
ALTER TABLE users ADD CONSTRAINT users_username_check CHECK (username ~ '^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$');
ALTER TABLE users DROP CONSTRAINT users_kind_check;
ALTER TABLE users ADD CONSTRAINT users_kind_check CHECK (kind IN ('user', 'guest'));
