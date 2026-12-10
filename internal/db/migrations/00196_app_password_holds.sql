-- +goose Up
-- Mail app passwords held while a Hearth from before migration 00171 runs
-- on this database (deploy/rollback/mail-app-passwords-hold.sql and
-- -release.sql, run by ops-ansible's rollback and by hand; README,
-- "Deploying"). That Hearth finds an app password by its hash alone and
-- would let a Mail one open files, so the hold keeps each Mail password's
-- real hash here and puts a random one in its place; the release puts it
-- back. Hearth's own code never reads it: it is a table of Hearth's schema
-- so that Hearth's own backup (internal/backup/dbcopy, every table of the
-- public schema) carries a hold, and a backup taken during one loses no
-- Mail password. Removed with its app password.
CREATE TABLE app_password_holds (
    id         bigint PRIMARY KEY REFERENCES app_passwords (id) ON DELETE CASCADE,
    token_hash bytea NOT NULL CHECK (length(token_hash) = 32),        -- the real hash, put back on release
    held_hash  bytea NOT NULL UNIQUE CHECK (length(held_hash) = 32),  -- what the row holds meanwhile
    held_at    timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
-- Held passwords get their hash back before the table goes.
UPDATE app_passwords a SET token_hash = h.token_hash FROM app_password_holds h WHERE a.id = h.id AND a.token_hash = h.held_hash;
DROP TABLE app_password_holds;
