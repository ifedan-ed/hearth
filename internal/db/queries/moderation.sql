-- The admins' settings for moderating comments (internal/moderation).
-- The one row may be missing (a database emptied by tests): reads then
-- use the defaults and the write puts it back.

-- name: GetCommentModeration :one
SELECT * FROM comment_moderation WHERE id;

-- name: SetCommentModeration :one
INSERT INTO comment_moderation (enabled, model, thresholds, if_down) VALUES ($1, $2, $3, $4)
ON CONFLICT (id) DO UPDATE SET enabled = EXCLUDED.enabled, model = EXCLUDED.model,
    thresholds = EXCLUDED.thresholds, if_down = EXCLUDED.if_down, updated_at = now()
RETURNING *;
