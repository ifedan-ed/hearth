-- name: SCIMSettings :many
SELECT * FROM scim_settings;

-- name: SaveSCIMEnabled :exec
INSERT INTO scim_settings (id, enabled, updated_at) VALUES (true, $1, now())
ON CONFLICT (id) DO UPDATE SET enabled = excluded.enabled, updated_at = now();

-- name: SaveSCIMToken :exec
INSERT INTO scim_settings (id, token_hash, token_at, updated_at) VALUES (true, $1, now(), now())
ON CONFLICT (id) DO UPDATE SET token_hash = excluded.token_hash, token_at = now(), updated_at = now();

-- name: SCIMUser :one
SELECT * FROM scim_users WHERE user_id = $1;

-- name: SCIMUserByName :one
SELECT * FROM scim_users WHERE lower(user_name) = lower($1);

-- name: SCIMUsers :many
-- The directory's accounts, a page by user id, optionally only one
-- userName or externalId (its filters).
SELECT s.* FROM scim_users s
WHERE (sqlc.arg(user_name)::text = '' OR lower(s.user_name) = lower(sqlc.arg(user_name)::text))
  AND (sqlc.arg(external_id)::text = '' OR s.external_id = sqlc.arg(external_id)::text)
ORDER BY s.user_id OFFSET sqlc.arg(skip) LIMIT sqlc.arg(lim);

-- name: CountSCIMUsers :one
SELECT count(*) FROM scim_users s
WHERE (sqlc.arg(user_name)::text = '' OR lower(s.user_name) = lower(sqlc.arg(user_name)::text))
  AND (sqlc.arg(external_id)::text = '' OR s.external_id = sqlc.arg(external_id)::text);

-- name: PutSCIMUser :exec
INSERT INTO scim_users (user_id, user_name, external_id) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET user_name = excluded.user_name, external_id = excluded.external_id;

-- name: DeleteSCIMUser :execrows
DELETE FROM scim_users WHERE user_id = $1;

-- name: SCIMGroup :one
SELECT s.group_id, s.external_id, g.name FROM scim_groups s JOIN groups g ON g.id = s.group_id WHERE s.group_id = $1;

-- name: SCIMGroups :many
SELECT s.group_id, s.external_id, g.name FROM scim_groups s JOIN groups g ON g.id = s.group_id
WHERE (sqlc.arg(display_name)::text = '' OR lower(g.name) = lower(sqlc.arg(display_name)::text))
  AND (sqlc.arg(external_id)::text = '' OR s.external_id = sqlc.arg(external_id)::text)
ORDER BY s.group_id OFFSET sqlc.arg(skip) LIMIT sqlc.arg(lim);

-- name: CountSCIMGroups :one
SELECT count(*) FROM scim_groups s JOIN groups g ON g.id = s.group_id
WHERE (sqlc.arg(display_name)::text = '' OR lower(g.name) = lower(sqlc.arg(display_name)::text))
  AND (sqlc.arg(external_id)::text = '' OR s.external_id = sqlc.arg(external_id)::text);

-- name: PutSCIMGroup :exec
INSERT INTO scim_groups (group_id, external_id) VALUES ($1, $2)
ON CONFLICT (group_id) DO UPDATE SET external_id = excluded.external_id;

-- name: GroupByName :one
SELECT * FROM groups WHERE lower(name) = lower($1);
