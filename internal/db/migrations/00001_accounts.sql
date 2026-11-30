-- +goose Up
-- Accounts, as Nextcloud has them: people with a username (and optionally
-- an email) to sign in with, a password, two-factor methods and app
-- passwords. Guests are accounts of kind 'guest' that see only what is
-- shared with them; they can never be admins.

CREATE TABLE users (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Kept as typed; unique and looked up without regard to case, as people
    -- type their own name in whatever case.
    username            text NOT NULL CHECK (username ~ '^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$'),
    email               text CHECK (email IS NULL OR (email ~ '^[^@\s]+@[^@\s]+$' AND length(email) <= 254)),
    display_name        text NOT NULL DEFAULT '' CHECK (length(display_name) <= 128),
    -- argon2id PHC string, or an imported Nextcloud hash until the first
    -- sign-in replaces it (internal/auth/password).
    password_hash       text NOT NULL,
    kind                text NOT NULL DEFAULT 'user' CHECK (kind IN ('user', 'guest')),
    is_admin            boolean NOT NULL DEFAULT false,
    disabled_at         timestamptz,
    -- WebAuthn's user handle: random, never the id, so a passkey reveals
    -- nothing about the account.
    webauthn_handle     bytea NOT NULL UNIQUE CHECK (length(webauthn_handle) = 32),
    -- TOTP: the secret sealed with the master key (internal/secretbox);
    -- totp_pending_enc while it is being set up; the last time step used, so
    -- a code is accepted once.
    totp_secret_enc     bytea,
    totp_pending_enc    bytea,
    totp_enabled_at     timestamptz,
    totp_last_step      bigint NOT NULL DEFAULT 0,
    password_changed_at timestamptz NOT NULL DEFAULT now(),
    last_login_at       timestamptz,
    -- Who made the account: the admin, or for a guest whoever invited them.
    created_by          bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT (is_admin AND kind = 'guest')),
    CHECK ((totp_secret_enc IS NULL) = (totp_enabled_at IS NULL))
);
CREATE UNIQUE INDEX users_username_lower ON users (lower(username));
CREATE UNIQUE INDEX users_email_lower ON users (lower(email)) WHERE email IS NOT NULL;

-- Groups are made by admins (as Nextcloud's): for sharing and, later,
-- team folders and quotas.
CREATE TABLE groups (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 64 AND name = btrim(name)),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX groups_name_lower ON groups (lower(name));

CREATE TABLE group_members (
    group_id bigint NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    user_id  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    added_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (group_id, user_id)
);
CREATE INDEX group_members_user ON group_members (user_id);

-- Teams are made by anyone but guests (as Nextcloud's Teams, once
-- Circles): an owner, admins who manage members, and members.
CREATE TABLE teams (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 64 AND name = btrim(name)),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE team_members (
    team_id  bigint NOT NULL REFERENCES teams (id) ON DELETE CASCADE,
    user_id  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role     text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    added_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, user_id)
);
CREATE INDEX team_members_user ON team_members (user_id);

-- App passwords: one per device or client (WebDAV, CalDAV, CardDAV, the
-- sync apps), shown once and stored as a SHA-256 of a 128-bit random
-- secret, which is enough for a value nobody chose.
CREATE TABLE app_passwords (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    token_hash   bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    last_used_ip text NOT NULL DEFAULT ''
);
CREATE INDEX app_passwords_user ON app_passwords (user_id);

-- Backup codes: ten at a time, each usable once, stored as SHA-256 (they
-- are random, and sign-in throttling bounds guessing).
CREATE TABLE backup_codes (
    user_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash bytea NOT NULL CHECK (length(code_hash) = 32),
    used_at   timestamptz,
    PRIMARY KEY (user_id, code_hash)
);

-- WebAuthn passkeys. data is the library's whole credential record
-- (go-webauthn), so new fields it learns to keep need no migration;
-- credential_id is pulled out to find it at sign-in.
CREATE TABLE passkeys (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    credential_id bytea NOT NULL UNIQUE,
    name          text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    data          jsonb NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_used_at  timestamptz
);
CREATE INDEX passkeys_user ON passkeys (user_id);

-- Notifications shown under the bell, pushed live through the event stream.
CREATE TABLE notifications (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       text NOT NULL,
    subject    text NOT NULL,
    link       text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    read_at    timestamptz
);
CREATE INDEX notifications_user ON notifications (user_id, id DESC);

-- +goose Down
DROP TABLE notifications, passkeys, backup_codes, app_passwords, team_members, teams, group_members, groups, users;
