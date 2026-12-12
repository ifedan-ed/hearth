-- +goose Up
-- Creating accounts from the sign-in page, completed (docs/decisions.md,
-- 2026-12-12, "Sign-ups: groups, passkeys, plans"): the groups a new
-- account joins, a passkey instead of a password, and the plan a
-- sign-up hook (internal/signup) may put on an account. Only new
-- columns with defaults: the previous release neither names nor needs
-- them, and its inserts leave them out.

-- The groups every account made from the sign-in page joins; empty: none.
-- A group deleted later is skipped when an account is made.
ALTER TABLE signin_settings ADD COLUMN signup_group_ids bigint[] NOT NULL DEFAULT '{}'
    CHECK (cardinality(signup_group_ids) <= 100);

-- A sign-up made with a passkey instead of a password has no password
-- (password_hash is internal/auth/password's None): its passkey is made
-- when the mailed link is opened, by whoever opened it, and kept here
-- (passkey, the credential as the passkeys table keeps it) until the
-- account is made. webauthn_handle is
-- the account's WebAuthn user handle, chosen when the sign-up is asked
-- for, so the passkey made before the account names the account it
-- becomes.
ALTER TABLE signups ADD COLUMN webauthn_handle bytea CHECK (webauthn_handle IS NULL OR length(webauthn_handle) = 32);
ALTER TABLE signups ADD COLUMN passkey jsonb;
-- The plan the sign-up hook chose when the account was asked for.
ALTER TABLE signups ADD COLUMN plan text NOT NULL DEFAULT '' CHECK (length(plan) <= 64);
CREATE INDEX signups_webauthn_handle ON signups (webauthn_handle) WHERE webauthn_handle IS NOT NULL;

-- An account's plan: free text a sign-up hook (internal/signup) or an
-- admin's own tooling writes, '' for none. Hearth itself gives it no
-- meaning: it is shown to admins and handed to the hook.
ALTER TABLE users ADD COLUMN plan text NOT NULL DEFAULT '' CHECK (length(plan) <= 64);

-- +goose Down
DROP INDEX signups_webauthn_handle;
ALTER TABLE users DROP COLUMN plan;
ALTER TABLE signups DROP COLUMN plan, DROP COLUMN passkey, DROP COLUMN webauthn_handle;
ALTER TABLE signin_settings DROP COLUMN signup_group_ids;
