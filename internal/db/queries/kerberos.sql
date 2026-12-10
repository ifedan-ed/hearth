-- Kerberos sign-in (internal/kerbsignin; migration 00206).

-- name: KerberosSettings :many
-- No row: never set up.
SELECT * FROM kerberos_settings;

-- name: SaveKerberosSettings :one
INSERT INTO kerberos_settings (id, enabled, realm, spn, keytab_enc, mapping, unknown, strong, silent, mail_domain, updated_at)
VALUES (true, $1, $2, $3, $4, $5, $6, $7, $8, $9, now())
ON CONFLICT (id) DO UPDATE SET enabled = excluded.enabled, realm = excluded.realm, spn = excluded.spn,
    keytab_enc = excluded.keytab_enc, mapping = excluded.mapping, unknown = excluded.unknown,
    strong = excluded.strong, silent = excluded.silent, mail_domain = excluded.mail_domain, updated_at = now()
RETURNING *;

-- name: UsersByWholeEmail :many
-- The members whose whole address is this one (any case): the email
-- mapping, at the realm's mail domain. Never a guest; a disabled account
-- is found, and the sign-in refuses it as disabled. Two would be an
-- ambiguity the caller refuses, so two are enough to read.
SELECT * FROM users
WHERE kind = 'user' AND email IS NOT NULL AND lower(email) = lower(sqlc.arg(email)::text)
ORDER BY id
LIMIT 2;

-- name: KerberosLinkByPrincipal :one
SELECT * FROM kerberos_links WHERE principal = $1;

-- name: KerberosLinkOf :many
-- An account's link, if it has one (at most one row).
SELECT * FROM kerberos_links WHERE user_id = $1;

-- name: PutKerberosLink :exec
-- An account's link, replacing the one it had. A principal linked to
-- another account is the caller's to refuse first (the unique index
-- refuses it in a race).
INSERT INTO kerberos_links (user_id, principal, linked_by) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET principal = excluded.principal, linked_by = excluded.linked_by, created_at = now();

-- name: DeleteKerberosLink :execrows
DELETE FROM kerberos_links WHERE user_id = $1;

-- name: KerberosLinks :many
-- Every link with its account, for Administration.
SELECT l.user_id, l.principal, l.linked_by, l.created_at, u.username
FROM kerberos_links l JOIN users u ON u.id = l.user_id
ORDER BY l.principal;
