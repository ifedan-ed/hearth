-- +goose Up
-- Sign-in people can help themselves with (docs/decisions.md,
-- 2026-12-06, "Self-service sign-in"): a forgotten password reset by a
-- mailed link, accounts people create themselves when the admins allow
-- it, and the settings for both. Only new tables: the previous release
-- never reads them.

-- Administration, Sign-in: who may get in by themselves. No row until an
-- admin saves; the defaults are internal/signinways' (emailed codes on,
-- creating accounts off).
CREATE TABLE signin_settings (
    id             boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- Members may sign in with a code mailed to their address.
    email_codes    boolean NOT NULL,
    -- Creating an account from the sign-in page: off, open (the account
    -- works once its address is confirmed), or approval (an admin lets
    -- each one in after that).
    signup         text NOT NULL CHECK (signup IN ('off', 'open', 'approval')),
    -- Only addresses in these domains may create an account; empty: any.
    signup_domains text[] NOT NULL CHECK (cardinality(signup_domains) <= 50),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- A reset link's token (internal/auth reset.go): SHA-256 of its 256
-- random bits, as an invitation's. The row goes when the link is used;
-- a new link for the account replaces the ones before.
CREATE TABLE password_resets (
    token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX password_resets_user ON password_resets (user_id);
CREATE INDEX password_resets_expires ON password_resets (expires_at);

-- An account somebody asked for on the sign-in page (internal/users
-- signup.go), which is no account yet: it waits here for its address to
-- be confirmed by the mailed link and, when the admins approve each one,
-- for an admin (confirmed_at set). One per address; asking again
-- replaces one not yet confirmed.
CREATE TABLE signups (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- SHA-256 of the link's token, and of the token kept by the browser
    -- that asked (it confirms without the password being typed again).
    token_hash    bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    browser_hash  bytea NOT NULL CHECK (length(browser_hash) = 32),
    username      text NOT NULL CHECK (username ~ '^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$'),
    email         text NOT NULL CHECK (email ~ '^[^@\s]+@[^@\s]+$' AND length(email) <= 254 AND email = lower(email)),
    display_name  text NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    confirmed_at  timestamptz
);
CREATE UNIQUE INDEX signups_email ON signups (email);
CREATE INDEX signups_expires ON signups (expires_at);

-- +goose Down
DROP TABLE signups, password_resets, signin_settings;
