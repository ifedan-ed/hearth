-- +goose Up
-- Who a sign-in may land in (docs/decisions.md, 2026-12-07, "A realm user
-- lands only in an account bound to it"). A new column, a new table and
-- the removal of guests' passkeys and app passwords: the previous
-- release never reads the first two, and it treats a removed passkey or
-- app password as revoked, as it always has.

-- The mail domain of the realm's people, for the email mapping: a
-- principal alice is the account whose whole address is alice@<domain>.
-- '' until an admin sets it (the email mapping cannot be saved without
-- it).
ALTER TABLE kerberos_settings ADD COLUMN mail_domain text NOT NULL DEFAULT '' CHECK (length(mail_domain) <= 253);

-- A Kerberos principal bound to one account: made by Kerberos itself
-- when it made the account, by an admin, or by the person signed in some
-- other way presenting the ticket. Under the username mapping an account
-- Kerberos did not make is reached only through its link. principal is
-- "<name lower case>@<REALM>", as kerbsignin writes it.
CREATE TABLE kerberos_links (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    principal  text NOT NULL UNIQUE CHECK (length(principal) BETWEEN 3 AND 512),
    linked_by  text NOT NULL CHECK (linked_by IN ('kerberos', 'admin', 'self')),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Guests sign in with mailed codes only: passkeys and app passwords they
-- made before this was enforced go.
DELETE FROM passkeys WHERE user_id IN (SELECT id FROM users WHERE kind = 'guest');
DELETE FROM app_passwords WHERE user_id IN (SELECT id FROM users WHERE kind = 'guest');

-- +goose Down
DROP TABLE kerberos_links;
ALTER TABLE kerberos_settings DROP COLUMN mail_domain;
