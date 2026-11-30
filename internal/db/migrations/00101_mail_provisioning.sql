-- +goose Up
-- A Hearth Mail mailbox for every new member (docs/plans/organisations.md,
-- "Order after O3"; docs/mail-integration.md step 2), and the mail
-- policy. Both off until an admin sets them; a Hearth without them
-- behaves as before.

-- How new members' mailboxes are made: the domain they are on, the
-- address's pattern, the quota, and how long a deleted member's mail is
-- kept before it is deleted too. No row until an admin saves one.
CREATE TABLE mail_provisioning (
    id             boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled        boolean NOT NULL,
    domain         text NOT NULL CHECK (domain ~ '^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$' AND length(domain) <= 253),
    -- first.last, firstlast, flast (initial and last name), first, or
    -- username.
    pattern        text NOT NULL CHECK (pattern IN ('first.last', 'firstlast', 'flast', 'first', 'username')),
    quota_mb       integer NOT NULL CHECK (quota_mb BETWEEN 0 AND 10485760),
    retention_days integer NOT NULL CHECK (retention_days BETWEEN 0 AND 3650),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- Each mailbox Hearth made: its address and its id on the mail server.
-- When the member's account is deleted the row stays, without its
-- account, the mailbox locked (a new password nobody knows), until
-- delete_at; then the mailbox and the row go.
CREATE TABLE mail_provisioned (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint UNIQUE REFERENCES users (id) ON DELETE SET NULL,
    address    text NOT NULL UNIQUE CHECK (length(address) <= 254),
    remote_id  text NOT NULL CHECK (length(remote_id) <= 64),
    created_at timestamptz NOT NULL DEFAULT now(),
    delete_at  timestamptz,
    locked     boolean NOT NULL DEFAULT false
);
CREATE INDEX mail_provisioned_due ON mail_provisioned (delete_at) WHERE delete_at IS NOT NULL;

-- The mail policy, in the security policies (strictest wins): '' any
-- mailbox; 'domains' the native mailbox and mailboxes on mail_domains
-- only; 'organisation' the native mailbox only. Enforced by the server
-- when a mailbox is added and at every use (internal/mailapp).
ALTER TABLE security_policies
    ADD COLUMN mail_mode    text NOT NULL DEFAULT '' CHECK (mail_mode IN ('', 'domains', 'organisation')),
    ADD COLUMN mail_domains text[] NOT NULL DEFAULT '{}' CHECK (cardinality(mail_domains) <= 50);

-- +goose Down
ALTER TABLE security_policies DROP COLUMN mail_mode, DROP COLUMN mail_domains;
DROP TABLE mail_provisioned, mail_provisioning;
