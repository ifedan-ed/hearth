-- Hearth's mirror of Typst Universe (internal/typstpkg).

-- name: TypstPackage :one
SELECT * FROM typst_packages WHERE namespace = $1 AND name = $2 AND version = $3;

-- name: TypstPackages :many
SELECT * FROM typst_packages ORDER BY name, version;

-- name: SaveTypstPackage :exec
INSERT INTO typst_packages (namespace, name, version, sha256, size, unpacked)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (namespace, name, version) DO UPDATE SET unpacked = EXCLUDED.unpacked, used_at = now();

-- name: TouchTypstPackage :exec
UPDATE typst_packages SET used_at = now()
WHERE namespace = $1 AND name = $2 AND version = $3 AND used_at < now() - interval '1 hour';

-- name: DeleteTypstPackage :exec
DELETE FROM typst_packages WHERE namespace = $1 AND name = $2 AND version = $3;
