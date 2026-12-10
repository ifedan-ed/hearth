-- +goose Up
-- A person may own several mailboxes of the organisation's mail server
-- (internal/mailprov assign.go; docs/mail-integration.md, "Several
-- mailboxes for one person"). Until now mail_provisioned held one row per
-- person, so every further mailbox of one human needed a Hearth person of
-- its own. From here a row is one mailbox and its owner: an admin assigns
-- a mailbox to a person, moves it to another, or leaves it unassigned (no
-- row), and Hearth knows a mailbox's owner from the row itself, at the
-- sign-in too.
SET LOCAL lock_timeout = '5s';

-- One row per mailbox, any number per person. The lookup by person keeps
-- an index (the foreign key's, and every "this person's mailboxes").
ALTER TABLE mail_provisioned DROP CONSTRAINT mail_provisioned_user_id_key;
CREATE INDEX mail_provisioned_user ON mail_provisioned (user_id);

ALTER TABLE mail_provisioned
    -- false: the person's own mailbox, the one Hearth made for them or
    -- linked by their address: it carries their name, follows the
    -- settings' quota and is offered a rename when their name changes.
    -- true: a further mailbox an admin assigned to them: its name and
    -- quota are left as they are.
    ADD COLUMN assigned boolean NOT NULL DEFAULT false,
    -- The mailbox's own password from before Hearth checked it, kept as a
    -- Mail app password (internal/mailprov passwordimport.go): '' nothing
    -- to import (Hearth made the mailbox, with its own random password),
    -- 'waiting' to ask the mail server, 'imported' done and never asked
    -- again, 'unsupported' not importable (password_format says why),
    -- asked again at each run. Per mailbox now: it was per person
    -- (mail_password_imports) while a person had one mailbox.
    ADD COLUMN password_import text NOT NULL DEFAULT ''
        CHECK (password_import IN ('', 'waiting', 'imported', 'unsupported')),
    ADD COLUMN password_format text NOT NULL DEFAULT '' CHECK (length(password_format) <= 32);
-- A person still has at most one mailbox of their own; further ones are
-- assigned.
-- previous-release-safe: narrower than the constraint dropped above (one row per person whatever its kind), which is all the previous release ever writes
CREATE UNIQUE INDEX mail_provisioned_own ON mail_provisioned (user_id) WHERE NOT assigned;
-- The import's work list.
CREATE INDEX mail_provisioned_import ON mail_provisioned (id) WHERE password_import IN ('waiting', 'unsupported');

UPDATE mail_provisioned p SET password_import = i.outcome, password_format = i.format
FROM mail_password_imports i
WHERE i.user_id = p.user_id AND p.delete_at IS NULL;

-- An app password bound to one mailbox opens that mailbox only (NULL: an
-- ordinary app password of the person; with the Mail scope it opens every
-- mailbox they own):
--   - an imported mail password (password_hash): the password people
--     typed into their mail programs for that very mailbox; it follows
--     the mailbox when an admin moves it to another person;
--   - a Mail app password the person made for one of their mailboxes
--     (Settings, App passwords);
--   - Hearth's own sign-in to an owned mailbox for web Mail (own_use:
--     never shown, listed or revoked by the person; internal/mailprov
--     webaccess.go).
-- Gone with the mailbox's row.
ALTER TABLE app_passwords
    -- previous-release-safe: a new column the previous release never writes; its deletes of mail_provisioned rows take the bound passwords with them, which is the rule
    ADD COLUMN mailbox_id bigint REFERENCES mail_provisioned (id) ON DELETE CASCADE,
    ADD COLUMN own_use boolean NOT NULL DEFAULT false;
CREATE INDEX app_passwords_mailbox ON app_passwords (mailbox_id) WHERE mailbox_id IS NOT NULL;

-- Each imported password belongs to the one mailbox its person had.
UPDATE app_passwords a SET mailbox_id = p.id
FROM mail_provisioned p
WHERE a.password_hash IS NOT NULL AND p.user_id = a.user_id AND p.delete_at IS NULL;

ALTER TABLE mail_accounts
    -- owned: connected by Hearth for a mailbox assigned to the person
    -- (the native one included): they cannot remove it from Mail, only
    -- hide it; it goes when the mailbox is moved away or unassigned.
    ADD COLUMN owned boolean NOT NULL DEFAULT false,
    -- hidden: the person took it out of their Mail's lists (it stays
    -- connected, and shows again when they say so).
    ADD COLUMN hidden boolean NOT NULL DEFAULT false;
UPDATE mail_accounts SET owned = true WHERE native;

-- +goose Down
-- Code from before this migration knows one mailbox per person: further
-- ones are unassigned (their rows go; the mailboxes stay on the mail
-- server), bound passwords with them.
SET LOCAL lock_timeout = '5s';
DELETE FROM mail_accounts m WHERE m.owned AND NOT m.native;
ALTER TABLE mail_accounts DROP COLUMN owned, DROP COLUMN hidden;
DELETE FROM app_passwords WHERE mailbox_id IS NOT NULL AND token_hash IS NOT NULL;
DROP INDEX app_passwords_mailbox;
ALTER TABLE app_passwords DROP COLUMN mailbox_id, DROP COLUMN own_use;
DELETE FROM mail_provisioned WHERE assigned;
DROP INDEX mail_provisioned_import;
DROP INDEX mail_provisioned_own;
DROP INDEX mail_provisioned_user;
ALTER TABLE mail_provisioned DROP COLUMN assigned, DROP COLUMN password_import, DROP COLUMN password_format;
ALTER TABLE mail_provisioned ADD CONSTRAINT mail_provisioned_user_id_key UNIQUE (user_id);
