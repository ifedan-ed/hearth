-- Problem reports from the native apps (internal/appreports).

-- name: AddAppReport :one
INSERT INTO app_reports (user_id, platform, version, build, device, text)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id;

-- name: AppReports :many
-- Newest first, with who sent each (the created_at index, read
-- backwards).
SELECT r.id, r.platform, r.version, r.build, r.device, r.text, r.created_at,
       u.id AS user_id, u.username, u.display_name
FROM app_reports r
JOIN users u ON u.id = r.user_id
ORDER BY r.created_at DESC, r.id DESC
LIMIT $1;

-- name: DeleteAppReport :execrows
DELETE FROM app_reports WHERE id = $1;

-- name: PurgeAppReports :execrows
-- Reports sent before the cut-off.
DELETE FROM app_reports WHERE created_at < $1;
