-- Sign-in through the organisation's identity provider (internal/sso;
-- docs/plans/organisations.md, O10a).

-- name: SSOSettings :many
-- No row: never set up.
SELECT * FROM sso_settings;

-- name: SaveSSOSettings :one
INSERT INTO sso_settings (id, enabled, name, issuer, client_id, client_secret_enc, scopes, claim_username, claim_email, claim_name,
    claim_groups, accounts, trust_mfa, signout_provider, provider, saml_metadata_url, saml_metadata, saml_metadata_at,
    saml_trust_email, saml_encrypted, saml_idp_initiated, updated_at)
VALUES (true, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, now())
ON CONFLICT (id) DO UPDATE SET enabled = excluded.enabled, name = excluded.name, issuer = excluded.issuer,
    client_id = excluded.client_id, client_secret_enc = excluded.client_secret_enc, scopes = excluded.scopes,
    claim_username = excluded.claim_username, claim_email = excluded.claim_email, claim_name = excluded.claim_name,
    claim_groups = excluded.claim_groups, accounts = excluded.accounts, trust_mfa = excluded.trust_mfa,
    signout_provider = excluded.signout_provider, provider = excluded.provider,
    saml_metadata_url = excluded.saml_metadata_url, saml_metadata = excluded.saml_metadata,
    saml_metadata_at = excluded.saml_metadata_at, saml_trust_email = excluded.saml_trust_email,
    saml_encrypted = excluded.saml_encrypted, saml_idp_initiated = excluded.saml_idp_initiated, updated_at = now()
RETURNING *;

-- name: SetSAMLMetadata :exec
-- The provider's metadata read again from its address (the daily
-- refresh): kept only while the settings are the ones it was read for.
-- updated_at moves so every process opens the new certificates.
UPDATE sso_settings SET saml_metadata = $1, saml_metadata_at = now(), updated_at = now()
WHERE provider = 'saml' AND saml_metadata_url = $2 AND updated_at = $3;

-- name: SAMLSPKey :many
-- Hearth's own service provider key (none until first needed).
SELECT * FROM saml_sp_keys;

-- name: AddSAMLSPKey :one
-- The first key made wins when two processes make one at once.
INSERT INTO saml_sp_keys (id, key_enc, cert) VALUES (true, $1, $2)
ON CONFLICT (id) DO UPDATE SET id = saml_sp_keys.id
RETURNING *;

-- name: SSOGroupMap :many
SELECT m.claim_value, m.group_id, g.name AS group_name
FROM sso_group_map m JOIN groups g ON g.id = m.group_id
ORDER BY m.claim_value, lower(g.name);

-- name: ClearSSOGroupMap :exec
DELETE FROM sso_group_map;

-- name: AddSSOGroupMap :exec
INSERT INTO sso_group_map (claim_value, group_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: LinkBySubject :one
-- The account a provider's subject is linked to.
SELECT l.*, u.disabled_at, u.disabled_by
FROM identity_links l JOIN users u ON u.id = l.user_id
WHERE l.issuer = $1 AND l.subject = $2;

-- name: LinkOfUser :one
SELECT * FROM identity_links WHERE issuer = $1 AND user_id = $2;

-- name: CreateLink :one
INSERT INTO identity_links (user_id, issuer, subject, linked_by, refresh_enc)
VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- name: TouchLink :exec
-- A sign-in through the link: seen now, and its newest refresh token
-- (NULL when the provider gave none: no checks for it then).
UPDATE identity_links SET seen_at = now(), checked_at = now(), refresh_enc = $2 WHERE id = $1;

-- name: SetLinkRefresh :exec
UPDATE identity_links SET refresh_enc = $2, checked_at = now() WHERE id = $1;

-- name: DueLinks :many
-- Links whose provider is due to be asked again, oldest first: those of
-- the current issuer with a refresh token, not checked since before.
SELECT l.id, l.user_id, l.refresh_enc, (u.disabled_by IS NOT NULL)::boolean AS provider_disabled
FROM identity_links l JOIN users u ON u.id = l.user_id
WHERE l.refresh_enc IS NOT NULL AND l.issuer = $1 AND l.checked_at < $2
ORDER BY l.checked_at LIMIT $3;

-- name: CountLinks :one
SELECT count(*)::bigint AS links, count(refresh_enc)::bigint AS checked,
    (SELECT count(*) FROM users WHERE disabled_by = 'provider')::bigint AS disabled
FROM identity_links WHERE issuer = $1;

-- name: OpenInviteByEmail :one
-- The open invitation for an address (one at most, by its index).
SELECT * FROM invites WHERE email = lower(sqlc.arg(email)::text) AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now();

-- name: ClaimInviteByID :one
UPDATE invites SET accepted_at = now()
WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()
RETURNING *;

-- name: AccountByEmail :one
-- The account whose own address this is (addresses are unique without
-- regard to case), never a username that happens to look like one.
SELECT * FROM users WHERE lower(email) = lower(sqlc.arg(email)::text);
