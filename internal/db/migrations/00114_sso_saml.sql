-- +goose Up
-- SAML 2.0 sign-in as a service provider (docs/plans/organisations.md,
-- section 16): the organisation's provider may be a SAML identity
-- provider instead of an OpenID Connect one. It is the same one provider
-- (sso_settings.provider 'saml'), with the same accounts, links, group
-- mappings and policies; Hearth is never an identity provider itself.
--
-- For a SAML provider, issuer is the provider's entity ID (read from its
-- metadata), client_id and scopes are unused, and the claim_* columns
-- name the assertion's attributes.
ALTER TABLE sso_settings DROP CONSTRAINT sso_settings_provider_check;
ALTER TABLE sso_settings ADD CONSTRAINT sso_settings_provider_check CHECK (provider IN ('oidc', 'entra', 'saml'));
ALTER TABLE sso_settings DROP CONSTRAINT sso_settings_client_id_check;
ALTER TABLE sso_settings ADD CONSTRAINT sso_settings_client_id_check
    CHECK (length(client_id) <= 256 AND (provider = 'saml' OR length(client_id) >= 1));
ALTER TABLE sso_settings DROP CONSTRAINT sso_settings_scopes_check;
ALTER TABLE sso_settings ADD CONSTRAINT sso_settings_scopes_check
    CHECK (cardinality(scopes) <= 16 AND (provider = 'saml' OR cardinality(scopes) >= 1));
ALTER TABLE sso_settings
    -- Where the provider's metadata is fetched ('' when pasted), and the
    -- metadata itself as last read: its entity ID, sign-in and sign-out
    -- addresses and signing certificates.
    ADD COLUMN saml_metadata_url text NOT NULL DEFAULT '' CHECK (length(saml_metadata_url) <= 2048),
    ADD COLUMN saml_metadata text NOT NULL DEFAULT '' CHECK (length(saml_metadata) <= 1048576),
    ADD COLUMN saml_metadata_at timestamptz,
    -- The provider vouches for the addresses it sends (SAML has no
    -- email_verified): only then is an address kept, an invitation
    -- matched or an existing account offered for linking.
    ADD COLUMN saml_trust_email boolean NOT NULL DEFAULT false,
    -- Only encrypted assertions are accepted.
    ADD COLUMN saml_encrypted boolean NOT NULL DEFAULT false,
    -- Sign-ins started at the provider (an unsolicited response) are
    -- accepted.
    ADD COLUMN saml_idp_initiated boolean NOT NULL DEFAULT false;

-- Hearth's own key and certificate as a service provider: it signs
-- Hearth's requests and decrypts encrypted assertions. Made once, the
-- first time Administration, Sign-in shows the service provider's
-- metadata, so it can be given to the provider before anything is saved.
-- The key is sealed with the master key (internal/secretbox).
CREATE TABLE saml_sp_keys (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    key_enc    bytea NOT NULL,
    cert       bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE saml_sp_keys;
DELETE FROM sso_settings WHERE provider = 'saml';
ALTER TABLE sso_settings DROP COLUMN saml_metadata_url, DROP COLUMN saml_metadata, DROP COLUMN saml_metadata_at,
    DROP COLUMN saml_trust_email, DROP COLUMN saml_encrypted, DROP COLUMN saml_idp_initiated;
ALTER TABLE sso_settings DROP CONSTRAINT sso_settings_scopes_check;
ALTER TABLE sso_settings ADD CONSTRAINT sso_settings_scopes_check CHECK (cardinality(scopes) BETWEEN 1 AND 16);
ALTER TABLE sso_settings DROP CONSTRAINT sso_settings_client_id_check;
ALTER TABLE sso_settings ADD CONSTRAINT sso_settings_client_id_check CHECK (length(client_id) BETWEEN 1 AND 256);
ALTER TABLE sso_settings DROP CONSTRAINT sso_settings_provider_check;
ALTER TABLE sso_settings ADD CONSTRAINT sso_settings_provider_check CHECK (provider IN ('oidc', 'entra'));
