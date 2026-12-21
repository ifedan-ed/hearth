-- Photos' live Immich connection (internal/immichlive, migration 00134).

-- name: ImmichDefaultURL :one
SELECT coalesce((SELECT default_url FROM immich_settings), '')::text;

-- name: SetImmichDefaultURL :exec
INSERT INTO immich_settings (default_url) VALUES ($1)
ON CONFLICT (one) DO UPDATE SET default_url = EXCLUDED.default_url, updated_at = now();

-- name: ImmichConnection :one
SELECT * FROM immich_connections WHERE user_id = $1;

-- name: SaveImmichConnection :exec
INSERT INTO immich_connections (user_id, url, key, immich_user, name, permissions) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id) DO UPDATE SET url = EXCLUDED.url, key = EXCLUDED.key, immich_user = EXCLUDED.immich_user,
    name = EXCLUDED.name, permissions = EXCLUDED.permissions, updated_at = now();

-- name: DeleteImmichConnection :execrows
DELETE FROM immich_connections WHERE user_id = $1;

-- The first screen needs only the capabilities, never the sealed key.
-- name: ImmichPermissions :one
SELECT permissions FROM immich_connections WHERE user_id = $1;
