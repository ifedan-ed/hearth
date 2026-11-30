-- +goose Up
-- SCIM 2.0 provisioning (docs/plans/organisations.md, O10): the
-- organisation's directory (Entra, Okta, Keycloak, ...) pushes accounts
-- and groups to Hearth with its own token. Off until an admin switches it
-- on and makes a token; only the token's SHA-256 is kept.
CREATE TABLE scim_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled    boolean NOT NULL DEFAULT false,
    token_hash bytea,
    token_at   timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- The accounts and groups the directory manages, with the names it knows
-- them by: its userName (an address, often) and externalId, which it
-- filters on.
CREATE TABLE scim_users (
    user_id     bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    user_name   text NOT NULL CHECK (length(user_name) BETWEEN 1 AND 256),
    external_id text NOT NULL DEFAULT '' CHECK (length(external_id) <= 256)
);
CREATE UNIQUE INDEX scim_users_name ON scim_users (lower(user_name));
CREATE INDEX scim_users_external ON scim_users (external_id) WHERE external_id <> '';

CREATE TABLE scim_groups (
    group_id    bigint PRIMARY KEY REFERENCES groups (id) ON DELETE CASCADE,
    external_id text NOT NULL DEFAULT '' CHECK (length(external_id) <= 256)
);

-- +goose Down
DROP TABLE scim_groups, scim_users, scim_settings;
