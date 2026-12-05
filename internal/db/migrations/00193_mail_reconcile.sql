-- +goose Up
-- The comparison of Hearth's people with Hearth Mail's directory
-- (internal/mailprov reconcile.go; docs/mail-integration.md step 2).

-- reconcile: the admin's switch for bringing existing members and the
-- mailboxes already on the domain in (making the missing ones, linking
-- by address, keeping names and quotas in step). Off until an admin
-- turns it on, also where "a mailbox for every new member" (enabled)
-- was on before this migration: nothing on the mail server changes at
-- deploy. enabled keeps meaning what it meant: new members' mailboxes.
-- group_id: who gets a mailbox: everyone (NULL), or the members of one
-- group. Not a foreign key on purpose: a deleted group must never turn
-- the rule into "everyone" (ON DELETE SET NULL would), so the id stays
-- and matches nobody until an admin chooses again. Leaving the group
-- takes no mailbox away; only deleting the account does.
-- "Only beside enabled" is the settings' rule (mailprov Save) and the
-- reconcile runs only with both on (mailprov on()); no CHECK here: the
-- previous release, which does not know this column, must still be able
-- to switch enabled off on a row where reconcile is on
-- (docs/migrations.md).
ALTER TABLE mail_provisioning
    ADD COLUMN reconcile boolean NOT NULL DEFAULT false,
    ADD COLUMN group_id bigint;

ALTER TABLE mail_provisioned
    -- This person's own quota in MB, set by an admin (0: the server's
    -- own); NULL: the quota of the settings, which the reconcile keeps
    -- it at.
    ADD COLUMN quota_mb integer CHECK (quota_mb BETWEEN 0 AND 10485760),
    -- false for a row from before this migration: its mailbox's quota on
    -- the server was never compared, and may be one an admin set in the
    -- server's console. The first reconcile reads it and keeps it as the
    -- person's own when it is not the settings' (never resetting it).
    ADD COLUMN quota_read boolean NOT NULL DEFAULT false,
    -- The person's name when the address was made, linked or last
    -- renamed: a rename is offered to the admin only after the name
    -- changed, never because the pattern setting did. '' for a mailbox
    -- from before this migration (filled at the first reconcile).
    ADD COLUMN named_for text NOT NULL DEFAULT '' CHECK (length(named_for) <= 128);
-- Rows made from now on are made with their quota known.
ALTER TABLE mail_provisioned ALTER COLUMN quota_read SET DEFAULT true;

-- The mark on the mail server (externalId) is "hearth:<instance>:<user
-- id>", instance being hearth_instance.id (00041: random, made once with
-- the database, kept by a restore): two Hearths (or a test copy) on one
-- mail server never take, lock or delete each other's mailboxes. No
-- table here: that id already is this install's.

-- The last reconcile, for Administration, Mailboxes: when it ran and
-- what it changed or could not do (mailprov.Report as JSON). One row.
CREATE TABLE mail_reconcile (
    id     boolean PRIMARY KEY DEFAULT true CHECK (id),
    at     timestamptz NOT NULL,
    report jsonb NOT NULL
);

-- +goose Down
DROP TABLE mail_reconcile;
ALTER TABLE mail_provisioned DROP COLUMN quota_mb, DROP COLUMN quota_read, DROP COLUMN named_for;
ALTER TABLE mail_provisioning DROP COLUMN reconcile, DROP COLUMN group_id;
