-- Kerberos sign-in (internal/kerbsignin; migration 00206).

-- name: KerberosSettings :many
-- No row: never set up.
SELECT * FROM kerberos_settings;

-- name: SaveKerberosSettings :one
INSERT INTO kerberos_settings (id, enabled, realm, spn, keytab_enc, mapping, unknown, strong, silent, updated_at)
VALUES (true, $1, $2, $3, $4, $5, $6, $7, $8, now())
ON CONFLICT (id) DO UPDATE SET enabled = excluded.enabled, realm = excluded.realm, spn = excluded.spn,
    keytab_enc = excluded.keytab_enc, mapping = excluded.mapping, unknown = excluded.unknown,
    strong = excluded.strong, silent = excluded.silent, updated_at = now()
RETURNING *;

-- name: UsersByEmailLocal :many
-- The accounts whose address's local part is the principal's name (any
-- case): members only. Two are an ambiguity the caller refuses, so two
-- are enough to read.
SELECT * FROM users
WHERE kind = 'user' AND email IS NOT NULL AND lower(split_part(email, '@', 1)) = lower(sqlc.arg(local)::text)
ORDER BY id
LIMIT 2;
