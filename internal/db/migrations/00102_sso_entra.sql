-- +goose Up
-- Microsoft Entra ID as a provider of its own kind (docs/plans/
-- organisations.md, section 6, "Microsoft Entra ID"): 'oidc' is any
-- standard OpenID Connect provider; 'entra' also reads Entra's own
-- address claims (it sends no email_verified), notes its groups overage,
-- tells a person removed from a refusal that is only a session's, and
-- offers front-channel logout (Entra has no back-channel logout).
ALTER TABLE sso_settings
    ADD COLUMN provider text NOT NULL DEFAULT 'oidc' CHECK (provider IN ('oidc', 'entra'));

-- +goose Down
ALTER TABLE sso_settings DROP COLUMN provider;
