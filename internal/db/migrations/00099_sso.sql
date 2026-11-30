-- +goose Up
-- Sign-in through the organisation's own identity provider
-- (docs/plans/organisations.md, O10a): Hearth as an OpenID Connect
-- client only. Off until an admin saves the provider and switches it on;
-- a Hearth without it signs in as before.

-- The one provider, as Administration, Sign-in sets it. No row until an
-- admin saves one. The client secret is sealed with the master key
-- (internal/secretbox), never kept readable.
CREATE TABLE sso_settings (
    id                boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled           boolean NOT NULL,
    -- The button's words: "Sign in with <name>".
    name              text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    issuer            text NOT NULL CHECK (length(issuer) BETWEEN 1 AND 512),
    client_id         text NOT NULL CHECK (length(client_id) BETWEEN 1 AND 256),
    client_secret_enc bytea,
    scopes            text[] NOT NULL CHECK (cardinality(scopes) BETWEEN 1 AND 16),
    -- Which claims carry the username, the address, the name and the
    -- groups ('' for groups: none mapped).
    claim_username    text NOT NULL CHECK (length(claim_username) BETWEEN 1 AND 128),
    claim_email       text NOT NULL CHECK (length(claim_email) BETWEEN 1 AND 128),
    claim_name        text NOT NULL CHECK (length(claim_name) BETWEEN 1 AND 128),
    claim_groups      text NOT NULL CHECK (length(claim_groups) <= 128),
    -- create: an account is made at the first sign-in; invite: only
    -- people with an open invitation (or an account linked already).
    accounts          text NOT NULL CHECK (accounts IN ('create', 'invite')),
    -- The provider's own second step counts for two-factor (its amr
    -- claim says mfa).
    trust_mfa         boolean NOT NULL,
    -- Hearth's sign-out signs out at the provider too.
    signout_provider  boolean NOT NULL,
    updated_at        timestamptz NOT NULL DEFAULT now()
);

-- Groups from the provider's claim: a value in the claim makes the
-- person a member of the Hearth group, synced at every sign-in. Only the
-- groups named here are ever changed by a sign-in.
CREATE TABLE sso_group_map (
    claim_value text NOT NULL CHECK (length(claim_value) BETWEEN 1 AND 256),
    group_id    bigint NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    PRIMARY KEY (claim_value, group_id)
);
CREATE INDEX sso_group_map_group ON sso_group_map (group_id);

-- A Hearth account's identity at a provider: the issuer and its subject
-- (sub, stable and never reused, never an address). The refresh token
-- (sealed) is how Hearth asks, every few minutes, whether the provider
-- still knows the person: refused means disabled or deleted there.
CREATE TABLE identity_links (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issuer      text NOT NULL CHECK (length(issuer) <= 512),
    subject     text NOT NULL CHECK (length(subject) BETWEEN 1 AND 255),
    -- How the link was made: an account made at the first sign-in, an
    -- invitation accepted, or an existing account confirmed with its
    -- password.
    linked_by   text NOT NULL CHECK (linked_by IN ('created', 'invite', 'email')),
    linked_at   timestamptz NOT NULL DEFAULT now(),
    seen_at     timestamptz NOT NULL DEFAULT now(),
    refresh_enc bytea,
    checked_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (issuer, subject),
    UNIQUE (issuer, user_id)
);
CREATE INDEX identity_links_user ON identity_links (user_id);
CREATE INDEX identity_links_due ON identity_links (checked_at) WHERE refresh_enc IS NOT NULL;

-- Why an account is disabled, when it was not an admin: 'provider' (the
-- organisation's provider no longer knows the person). The provider's
-- word undoes only its own disabling, never an admin's.
ALTER TABLE users ADD COLUMN disabled_by text CHECK (disabled_by IN ('provider'));

-- A policy may make the provider the only way in (strictest wins:
-- anyone covered by such a policy signs in only through it). Hearth's
-- admins keep their own sign-in, the way in when the provider is down.
ALTER TABLE security_policies ADD COLUMN sso_only boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE security_policies DROP COLUMN sso_only;
ALTER TABLE users DROP COLUMN disabled_by;
DROP TABLE identity_links, sso_group_map, sso_settings;
