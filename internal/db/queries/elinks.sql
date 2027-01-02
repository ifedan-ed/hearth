-- End-to-end public links (internal/elinks; docs/encryption.md, "Public
-- links (end to end)"). The manifest may have 16 MiB, so only E2EELinkManifest
-- reads it, for a visitor whose proof was right.

-- name: CreateE2EELink :one
INSERT INTO e2ee_links (token, folder_id, entry_id, gen, is_dir, salt, verifier, manifest, keep, download, expires_at, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING id, token, folder_id, entry_id, gen, is_dir, salt, verifier, download, expires_at, created_by, created_at;

-- name: E2EELinkByToken :one
SELECT id, token, folder_id, entry_id, gen, is_dir, salt, verifier, download, expires_at, created_by, created_at
FROM e2ee_links WHERE token = $1;

-- name: E2EELinkManifest :one
SELECT manifest FROM e2ee_links WHERE id = $1;

-- name: E2EELink :one
SELECT id, token, folder_id, entry_id, gen, is_dir, salt, verifier, download, expires_at, created_by, created_at
FROM e2ee_links WHERE id = $1;

-- name: E2EELinksOfFolder :many
SELECT id, token, folder_id, entry_id, gen, is_dir, salt, verifier, download, expires_at, created_by, created_at
FROM e2ee_links WHERE folder_id = $1 ORDER BY id;

-- name: SetE2EELinkManifest :execrows
-- A member's device sealed the manifest again (the folder changed); only
-- for a link of this generation, so a stale device cannot write over a
-- link with an older folder state after a rotation made it go.
UPDATE e2ee_links SET manifest = sqlc.arg(manifest) WHERE id = sqlc.arg(id) AND folder_id = sqlc.arg(folder_id) AND gen = sqlc.arg(gen);

-- name: SetE2EELinkOptions :one
UPDATE e2ee_links SET download = sqlc.arg(download), expires_at = sqlc.narg(expires_at) WHERE id = sqlc.arg(id)
RETURNING id, token, folder_id, entry_id, gen, is_dir, salt, verifier, download, expires_at, created_by, created_at;

-- name: DeleteE2EELink :execrows
DELETE FROM e2ee_links WHERE id = $1;
