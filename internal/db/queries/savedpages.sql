-- Saved pages: people's own page archives (internal/savedpages, migration
-- 00267).

-- name: SavedPagesOffer :one
SELECT url, server_url FROM saved_pages_settings;

-- name: SaveSavedPagesOffer :exec
INSERT INTO saved_pages_settings (url, server_url) VALUES ($1, $2)
ON CONFLICT (one) DO UPDATE SET url = EXCLUDED.url, server_url = EXCLUDED.server_url, updated_at = now();

-- name: DeleteSavedPagesOffer :exec
DELETE FROM saved_pages_settings;

-- name: SavedPagesConnection :one
SELECT * FROM saved_pages_connections WHERE user_id = $1;

-- name: SaveSavedPagesConnection :exec
INSERT INTO saved_pages_connections (user_id, url, server_url, key, key_expires) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id) DO UPDATE SET url = EXCLUDED.url, server_url = EXCLUDED.server_url, key = EXCLUDED.key,
    key_expires = EXCLUDED.key_expires, updated_at = now();

-- name: SavedPagesKeyExpires :exec
-- The connection it was heard over must still be the one saved.
UPDATE saved_pages_connections SET key_expires = sqlc.narg(key_expires)::timestamptz
WHERE user_id = sqlc.arg(user_id) AND updated_at = sqlc.arg(updated_at);

-- name: DeleteSavedPagesConnection :exec
DELETE FROM saved_pages_connections WHERE user_id = $1;

-- The first screen needs only this, never the sealed key.
-- name: HasSavedPages :one
SELECT EXISTS (SELECT 1 FROM saved_pages_connections WHERE user_id = $1);
