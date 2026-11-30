-- name: GetDictateSettings :one
SELECT * FROM dictate_settings WHERE id;

-- name: SetDictateModel :one
UPDATE dictate_settings SET model = $1, updated_at = now() WHERE id RETURNING *;

-- The one row, with the default the table declares, when it is missing
-- (a database emptied by tests or a restore of selected tables).
-- name: EnsureDictateSettings :exec
INSERT INTO dictate_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: GetUserDictate :one
SELECT * FROM user_dictate WHERE user_id = $1;

-- name: PutUserDictate :exec
INSERT INTO user_dictate (user_id, model, language) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET model = excluded.model, language = excluded.language, updated_at = now();
